package identity

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	maxTxAttempts = 8

	maxNameLength        = 200
	maxEmailLength       = 256
	maxLabelLength       = 256
	maxRoleLength        = 100
	maxDescriptionLength = 2000
)

// Service implements Corvo's identity and tenancy operations. Every mutation
// writes its domain row, audit event, and outbox event in one transaction.
type Service struct {
	s *store.Store
	w *events.Writer
}

// New returns a Service backed by s. A nil writer uses events.NewWriter().
func New(s *store.Store, w *events.Writer) *Service {
	if w == nil {
		w = events.NewWriter()
	}
	return &Service{s: s, w: w}
}

func (s *Service) withTx(ctx context.Context, orgID string, fn func(tx *store.Tx) error) error {
	if s == nil || s.s == nil {
		return errors.New("identity: store is not configured")
	}
	var lastErr error
	for attempt := 1; attempt <= maxTxAttempts; attempt++ {
		lastErr = s.s.OrgTx(ctx, orgID, fn)
		if lastErr == nil {
			return nil
		}
		if !store.IsConflict(lastErr) {
			return lastErr
		}
		if attempt == maxTxAttempts {
			break
		}
		if err := sleepContext(ctx, retryDelay(attempt)); err != nil {
			return fmt.Errorf("identity: wait to retry transaction: %w", err)
		}
	}
	return apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
}

func retryDelay(attempt int) time.Duration {
	base := 10 * time.Millisecond
	for i := 1; i < attempt && base < 100*time.Millisecond; i++ {
		base *= 2
	}
	if base > 100*time.Millisecond {
		base = 100 * time.Millisecond
	}
	jitter := time.Duration(rand.Int64N(int64(base/2) + 1))
	return base + jitter
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func requireActorOrg(actor events.Actor, orgID string) error {
	if strings.TrimSpace(orgID) == "" {
		return apperr.Invalid("org_id is required")
	}
	if actor.OrgID == "" || actor.OrgID != orgID {
		return apperr.Forbidden("actor is not allowed to access this organization")
	}
	return nil
}

func requireAdminActor(actor events.Actor, orgID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if !events.IsAdminActor(actor) {
		return apperr.Forbidden("administrative human role (owner or admin) is required")
	}
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func cleanRequired(field, raw string, maxLen int) (string, error) {
	if hasControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", apperr.Invalid(fmt.Sprintf("%s is required", field))
	}
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

func cleanOptional(field, raw string, maxLen int) (string, error) {
	if hasControl(raw) {
		return "", apperr.Invalid(fmt.Sprintf("%s must not contain control characters", field))
	}
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > maxLen {
		return "", apperr.Invalid(fmt.Sprintf("%s must be at most %d characters", field, maxLen))
	}
	return value, nil
}

func cleanRole(raw, defaultRole string) (string, error) {
	if hasControl(raw) {
		return "", apperr.Invalid("role must not contain control characters")
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return defaultRole, nil
	}
	if utf8.RuneCountInString(value) > maxRoleLength {
		return "", apperr.Invalid(fmt.Sprintf("role must be at most %d characters", maxRoleLength))
	}
	return value, nil
}

func newID(prefix string) (string, error) {
	value, err := id.New(prefix)
	if err != nil {
		return "", fmt.Errorf("identity: generate %s id: %w", prefix, err)
	}
	return value, nil
}

func decodeRows(res *[]surrealdb.QueryResult[any], err error) ([]map[string]any, error) {
	if err != nil {
		return nil, err
	}
	if res == nil || len(*res) == 0 {
		return nil, errors.New("query returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		return nil, last.Error
	}
	switch value := last.Result.(type) {
	case nil:
		return nil, nil
	case []any:
		rows := make([]map[string]any, 0, len(value))
		for _, item := range value {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("unexpected row type %T", item)
			}
			rows = append(rows, row)
		}
		return rows, nil
	case []map[string]any:
		return value, nil
	default:
		return nil, fmt.Errorf("unexpected result type %T", last.Result)
	}
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		if float32(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float64:
		if float64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func optionalString(row map[string]any, key string) *string {
	v, ok := row[key]
	if !ok || v == nil {
		return nil
	}
	s := stringValue(v)
	return &s
}

func boolValue(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func orgExistsTx(ctx context.Context, tx *store.Tx, orgID string) (bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT record::id(id) AS id FROM organization WHERE id = type::record('organization', $org_id) LIMIT 1;`,
		map[string]any{"org_id": orgID})
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

func queryRowsTx(ctx context.Context, tx *store.Tx, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := tx.Query(ctx, query, vars)
	return decodeRows(res, err)
}

func queryRows(ctx context.Context, s *store.Store, query string, vars map[string]any) ([]map[string]any, error) {
	res, err := s.Query(ctx, query, vars)
	return decodeRows(res, err)
}

func queryAllRows(ctx context.Context, s *store.Store, query string, vars map[string]any) ([][]map[string]any, error) {
	res, err := s.Query(ctx, query, vars)
	if err != nil {
		return nil, err
	}
	if res == nil || len(*res) == 0 {
		return nil, errors.New("query returned no result")
	}
	out := make([][]map[string]any, len(*res))
	for i := range *res {
		part := (*res)[i : i+1]
		rows, err := decodeRows(&part, nil)
		if err != nil {
			return nil, err
		}
		out[i] = rows
	}
	return out, nil
}
