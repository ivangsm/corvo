// Package evidence validates evidence references shared by lesson proposals
// and task handoffs. It rejects non-durable local references (absolute/user
// paths and temporary directories) and verifies that explicit memory:<key>
// references point to an existing memory entry in the caller's tenant scope.
package evidence

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// DurableReferenceMessage is the validation error message returned when an
// evidence reference uses a local or temporary path.
const DurableReferenceMessage = "evidence must use durable references (e.g. memory:<key>, artifact:<ref>, file:<relative-path>, git:<sha>, test:<name>)"

const memoryPrefix = "memory:"

var windowsAbsolutePathRE = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// Querier is the subset of store.Store and store.Tx needed to look up memory
// entries. Both satisfy it directly.
type Querier interface {
	Query(ctx context.Context, query string, vars map[string]any) (*[]surrealdb.QueryResult[any], error)
}

// Scope identifies the tenant scope used to resolve explicit memory evidence.
// When ProjectID is non-empty, memory keys must exist in that project;
// otherwise they may exist in any project of OrgID.
type Scope struct {
	OrgID     string
	ProjectID string
}

// ValidateDurability rejects references that are local absolute or user paths
// (/..., ~/..., file://..., file:/..., drive-qualified paths) or point at
// temporary directories. Relative file:<path> references and opaque legacy
// references such as git:<sha>, test:<name>, capture:<id>, or bare tokens are
// preserved.
func ValidateDurability(items []string) error {
	for _, item := range items {
		if !isDurableReference(item) {
			return apperr.Invalid(DurableReferenceMessage)
		}
	}
	return nil
}

// MemoryReferenceKey reports whether item is an explicit memory reference
// ("memory:<key>", matching the prefix case-insensitively) and returns the
// referenced key with surrounding whitespace removed.
func MemoryReferenceKey(item string) (string, bool) {
	value := strings.TrimSpace(item)
	if len(value) < len(memoryPrefix) || !strings.EqualFold(value[:len(memoryPrefix)], memoryPrefix) {
		return "", false
	}
	return strings.TrimSpace(value[len(memoryPrefix):]), true
}

// VerifyMemoryReferences checks every explicit memory:<key> reference in items.
// Missing keys return apperr.NotFound; an empty key after memory: returns
// apperr.Invalid. Non-prefixed references are accepted without a lookup for
// backward compatibility, which also means a literal existing memory key is
// accepted. Callers should invoke ValidateDurability before this function.
func VerifyMemoryReferences(ctx context.Context, q Querier, items []string, scope Scope) error {
	if q == nil {
		return errors.New("evidence: querier is not configured")
	}
	checked := make(map[string]struct{})
	for _, item := range items {
		key, ok := MemoryReferenceKey(item)
		if !ok {
			continue
		}
		if key == "" {
			return apperr.Invalid("evidence memory reference must include a key")
		}
		if _, seen := checked[key]; seen {
			continue
		}
		exists, err := memoryKeyExists(ctx, q, scope, key)
		if err != nil {
			return fmt.Errorf("evidence: check memory reference: %w", err)
		}
		if !exists {
			return apperr.NotFound(fmt.Sprintf("evidence memory key %q not found", key))
		}
		checked[key] = struct{}{}
	}
	return nil
}

func memoryKeyExists(ctx context.Context, q Querier, scope Scope, key string) (bool, error) {
	query := `SELECT record::id(id) AS id FROM memory_entry
		WHERE org_id = $org_id AND key = $key`
	vars := map[string]any{"org_id": scope.OrgID, "key": key}
	if strings.TrimSpace(scope.ProjectID) != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = scope.ProjectID
	}
	query += ` LIMIT 1;`
	res, err := q.Query(ctx, query, vars)
	return resultHasRows(res, err)
}

func resultHasRows(res *[]surrealdb.QueryResult[any], err error) (bool, error) {
	if err != nil {
		return false, err
	}
	if res == nil || len(*res) == 0 {
		return false, errors.New("query returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		return false, last.Error
	}
	switch value := last.Result.(type) {
	case nil:
		return false, nil
	case []any:
		return len(value) > 0, nil
	case []map[string]any:
		return len(value) > 0, nil
	default:
		return false, fmt.Errorf("unexpected result type %T", last.Result)
	}
}

func isDurableReference(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		// Blank items are rejected by each caller's required-field validation.
		return true
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`) {
		return false
	}
	if isUserPath(value) || windowsAbsolutePathRE.MatchString(value) {
		return false
	}
	if hasFileScheme(value) {
		rest := strings.TrimSpace(value[len("file:"):])
		if rest == "" || strings.HasPrefix(rest, "//") {
			return false
		}
		if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`) ||
			isUserPath(rest) || windowsAbsolutePathRE.MatchString(rest) {
			return false
		}
		return !isTempPath(rest)
	}
	return !isTempPath(value)
}

func hasFileScheme(value string) bool {
	return len(value) >= len("file:") && strings.EqualFold(value[:len("file:")], "file:")
}

func isUserPath(value string) bool {
	if value == "~" {
		return true
	}
	return strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`)
}

func isTempPath(value string) bool {
	normalized := strings.ReplaceAll(strings.TrimSpace(value), `\`, "/")
	if normalized == "" {
		return false
	}
	lower := strings.ToLower(normalized)
	for _, prefix := range []string{"%temp%", "%tmp%", "$tmpdir", "${tmpdir}"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	cleaned := path.Clean(lower)
	for strings.HasPrefix(cleaned, "./") {
		cleaned = strings.TrimPrefix(cleaned, "./")
	}
	for strings.HasPrefix(cleaned, "../") {
		cleaned = strings.TrimPrefix(cleaned, "../")
	}
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return false
	}
	parts := strings.Split(cleaned, "/")
	switch parts[0] {
	case "tmp", "temp":
		return true
	case "var":
		return len(parts) >= 2 && (parts[1] == "tmp" || parts[1] == "folders")
	case "private":
		if len(parts) >= 2 && parts[1] == "tmp" {
			return true
		}
		return len(parts) >= 3 && parts[1] == "var" && (parts[2] == "tmp" || parts[2] == "folders")
	case "usr":
		return len(parts) >= 2 && parts[1] == "tmp"
	case "dev":
		return len(parts) >= 2 && parts[1] == "shm"
	default:
		return false
	}
}
