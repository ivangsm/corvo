package evidence

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

func TestValidateDurability(t *testing.T) {
	valid := []string{
		"memory:docs/key",
		"artifact:ADR-1",
		"file:docs/design.md",
		"file:./README.md",
		"git:abc123",
		"test:ok",
		"tests:pass",
		"log",
		"x",
		"capture:cap_1",
		"evidence",
		"notes",
		"note:progress",
		"docs/key",
		"tmp:note",
	}
	for _, item := range valid {
		if err := ValidateDurability([]string{item}); err != nil {
			t.Fatalf("ValidateDurability(%q) = %v, want nil", item, err)
		}
	}

	invalid := []string{
		"/tmp/evidence.txt",
		"/Users/ivan/evidence.txt",
		"~/evidence.txt",
		`~\evidence.txt`,
		"~",
		"file:///tmp/evidence.txt",
		"file://localhost/tmp/evidence.txt",
		"file:/tmp/evidence.txt",
		"file:~/evidence.txt",
		"file://var/folders/ab/evidence.txt",
		"file:../tmp/evidence.txt",
		"file:./var/tmp/evidence.txt",
		"file:tmp/evidence.txt",
		"file:private/var/folders/ab/evidence.txt",
		`file:C:\Users\ivan\evidence.txt`,
		`C:\Users\ivan\evidence.txt`,
		"tmp/evidence.txt",
		"var/tmp/evidence.txt",
		"private/tmp/evidence.txt",
		"$TMPDIR/evidence.txt",
		"%TEMP%\\evidence.txt",
		"file://",
		"file:",
	}
	for _, item := range invalid {
		err := ValidateDurability([]string{item})
		if err == nil {
			t.Fatalf("ValidateDurability(%q) = nil, want invalid_argument", item)
		}
		requireEvidenceCode(t, err, apperr.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "durable references") {
			t.Fatalf("ValidateDurability(%q) error %q does not mention durable references", item, err.Error())
		}
	}
}

func TestMemoryReferenceKey(t *testing.T) {
	cases := []struct {
		item  string
		key   string
		isRef bool
	}{
		{"memory:docs/key", "docs/key", true},
		{"MEMORY:docs/key", "docs/key", true},
		{"  memory:docs/key  ", "docs/key", true},
		{"memory:", "", true},
		{"memory", "", false},
		{"docs/key", "", false},
		{"git:memory:key", "", false},
	}
	for _, tc := range cases {
		key, ok := MemoryReferenceKey(tc.item)
		if key != tc.key || ok != tc.isRef {
			t.Fatalf("MemoryReferenceKey(%q) = (%q, %v), want (%q, %v)", tc.item, key, ok, tc.key, tc.isRef)
		}
	}
}

type fakeQuerier struct {
	queries []string
	vars    []map[string]any
	result  *[]surrealdb.QueryResult[any]
	err     error
}

func (f *fakeQuerier) Query(_ context.Context, query string, vars map[string]any) (*[]surrealdb.QueryResult[any], error) {
	f.queries = append(f.queries, query)
	f.vars = append(f.vars, vars)
	return f.result, f.err
}

func TestVerifyMemoryReferences(t *testing.T) {
	ctx := context.Background()

	// Non-prefixed references, including literal memory keys, are accepted
	// without issuing queries.
	q := &fakeQuerier{}
	if err := VerifyMemoryReferences(ctx, q, []string{"git:abc123", "docs/key", "file:docs/design.md"}, Scope{OrgID: "org_1", ProjectID: "prj_1"}); err != nil {
		t.Fatalf("VerifyMemoryReferences legacy refs: %v", err)
	}
	if len(q.queries) != 0 {
		t.Fatalf("legacy refs issued %d queries, want 0", len(q.queries))
	}

	// Empty key after memory: is invalid and does not query.
	q = &fakeQuerier{}
	err := VerifyMemoryReferences(ctx, q, []string{"memory:"}, Scope{OrgID: "org_1", ProjectID: "prj_1"})
	requireEvidenceCode(t, err, apperr.CodeInvalidArgument)
	if len(q.queries) != 0 {
		t.Fatalf("empty memory key issued %d queries, want 0", len(q.queries))
	}

	// Missing key returns not_found and restricts project-scoped lookups.
	q = &fakeQuerier{result: queryResultRows(nil)}
	err = VerifyMemoryReferences(ctx, q, []string{"memory:missing"}, Scope{OrgID: "org_1", ProjectID: "prj_1"})
	requireEvidenceCode(t, err, apperr.CodeNotFound)
	if len(q.queries) != 1 || !strings.Contains(q.queries[0], "project_id = $project_id") {
		t.Fatalf("queries = %#v, want project lookup", q.queries)
	}
	if q.vars[0]["org_id"] != "org_1" || q.vars[0]["project_id"] != "prj_1" || q.vars[0]["key"] != "missing" {
		t.Fatalf("vars = %#v", q.vars[0])
	}

	// Org-scoped lookups omit project_id; existing keys pass; duplicates query once.
	q = &fakeQuerier{result: queryResultRows([]any{map[string]any{"id": "mem_1"}})}
	if err := VerifyMemoryReferences(ctx, q, []string{"memory:docs/key", "MEMORY:docs/key"}, Scope{OrgID: "org_1"}); err != nil {
		t.Fatalf("VerifyMemoryReferences existing key: %v", err)
	}
	if len(q.queries) != 1 {
		t.Fatalf("duplicate memory refs issued %d queries, want 1", len(q.queries))
	}
	if strings.Contains(q.queries[0], "project_id") {
		t.Fatalf("org lookup unexpectedly restricted project: %s", q.queries[0])
	}

	// Query errors are surfaced rather than treated as success.
	q = &fakeQuerier{err: errors.New("boom")}
	if err := VerifyMemoryReferences(ctx, q, []string{"memory:docs/key"}, Scope{OrgID: "org_1"}); err == nil {
		t.Fatalf("VerifyMemoryReferences query error = nil, want error")
	}
}

func queryResultRows(rows any) *[]surrealdb.QueryResult[any] {
	return &[]surrealdb.QueryResult[any]{{Result: rows}}
}

func requireEvidenceCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s error, got nil", code)
	}
	if !apperr.IsCode(err, code) {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}
