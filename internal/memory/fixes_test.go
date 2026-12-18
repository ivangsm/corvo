package memory

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestStoreRejectsArchivedUntilRestore(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	created, err := svc.Store(ctx, f.Actor, metaFor("archived_store_create"), baseStoreInput(f, "archived/key", "v1", "sha256:v1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("archived_store_archive"), f.OrgID, f.ProjectID, "archived/key", "obsolete"); err != nil {
		t.Fatalf("archive: %v", err)
	}
	update := baseStoreInput(f, "archived/key", "v2", "sha256:v2")
	update.ExpectedParentHash = strPtr(created.Memory.HeadHash)
	if _, err := svc.Store(ctx, f.Actor, metaFor("archived_store_update"), update); !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("update archived error = %v, want conflict", err)
	}
	forced := baseStoreInput(f, "archived/key", "v2", "sha256:v2")
	forced.Forced = true
	if _, err := svc.Store(ctx, f.Actor, metaFor("archived_store_forced"), forced); !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("forced update archived error = %v, want conflict", err)
	}
	if _, err := svc.Restore(ctx, f.Actor, metaFor("archived_store_restore"), f.OrgID, f.ProjectID, "archived/key"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	okUpdate := baseStoreInput(f, "archived/key", "v2", "sha256:v2")
	okUpdate.ExpectedParentHash = strPtr(created.Memory.HeadHash)
	if _, err := svc.Store(ctx, f.Actor, metaFor("archived_store_after_restore"), okUpdate); err != nil {
		t.Fatalf("update after restore: %v", err)
	}
}

func TestLCSDiffBoundedFallbackDeterministic(t *testing.T) {
	a := make([]string, 1500)
	b := make([]string, 1500)
	for i := range a {
		a[i] = "same-line"
		b[i] = "same-line"
	}
	b[750] = "changed-line"
	first := lcsDiffOps(a, b)
	second := lcsDiffOps(a, b)
	if len(first) != len(second) {
		t.Fatalf("fallback diff length differs: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("fallback diff nondeterministic at %d", i)
		}
	}
	sawRemove, sawAdd := false, false
	for _, op := range first {
		if op.kind == '-' && op.line == "same-line" {
			sawRemove = true
		}
		if op.kind == '+' && op.line == "changed-line" {
			sawAdd = true
		}
	}
	if !sawRemove || !sawAdd {
		t.Fatalf("fallback diff missing changed lines")
	}
	// The full stale revision path still works with huge inputs.
	current := strings.Join(a, "\n")
	proposed := strings.Join(b, "\n")
	diff := lineDiff(current, proposed)
	if diff == "" || !strings.Contains(diff, "--- current") || !strings.Contains(diff, "+changed-line") {
		t.Fatalf("large lineDiff output unexpected: %q", diff[:min(len(diff), 200)])
	}
}
