package retrieval

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestRemoveMemoryIntegration(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	otherProject := addProject(t, s, f.OrgID, f.WorkspaceID, "Other")
	otherTenant := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})

	memID := mustID(t, id.PrefixMemory)
	otherMemID := mustID(t, id.PrefixMemory)
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("remove_main"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "docs/remove", 1, "hash_remove", "removetopic webhook retry uniquecontent"); err != nil {
		t.Fatalf("index main: %v", err)
	}
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("remove_other"), f.OrgID, f.WorkspaceID, otherProject,
		otherMemID, "docs/remove", 1, "hash_other", "removetopic webhook retry othercontent"); err != nil {
		t.Fatalf("index other project: %v", err)
	}

	// Actor organization scope mismatch is forbidden.
	if err := svc.RemoveMemory(ctx, otherTenant.Actor, f.OrgID, f.ProjectID, memID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org RemoveMemory error = %v, want forbidden", err)
	}
	// Missing project is not found.
	if err := svc.RemoveMemory(ctx, f.Actor, f.OrgID, "prj_missing", memID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing project RemoveMemory error = %v, want not found", err)
	}
	// Invalid identifiers fail validation.
	if err := svc.RemoveMemory(ctx, f.Actor, f.OrgID, f.ProjectID, " "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank memory id RemoveMemory error = %v, want invalid", err)
	}

	// Remove the main project's memory and verify search stops returning it
	// while the sibling project's memory remains indexed.
	if err := svc.RemoveMemory(ctx, f.Actor, f.OrgID, f.ProjectID, memID); err != nil {
		t.Fatalf("RemoveMemory: %v", err)
	}
	if got := requireRows(t, s, `SELECT id FROM memory_chunk WHERE memory_id = $id;`, map[string]any{"id": memID}); len(got) != 0 {
		t.Fatalf("chunks remain after remove: %#v", got)
	}
	if got := requireRows(t, s, `SELECT id FROM memory_chunk_vector WHERE memory_id = $id;`, map[string]any{"id": memID}); len(got) != 0 {
		t.Fatalf("vectors remain after remove: %#v", got)
	}
	for _, mode := range []SearchMode{ModeLexical, ModeVector, ModeHybrid} {
		req := SearchRequest{OrgID: f.OrgID, WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, Query: "removetopic", Mode: mode}
		if mode != ModeLexical {
			req.QueryEmbedding = explicitVector(VectorDimensions, map[int]float64{0: 1})
		}
		res, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, req)
		if err != nil {
			t.Fatalf("%s search after remove: %v", mode, err)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("%s search after remove hit %+v", mode, res.Hits)
		}
	}
	otherRes, err := svc.Search(ctx, f.Actor, f.OrgID, otherProject, SearchRequest{Query: "removetopic", Mode: ModeLexical})
	if err != nil || len(otherRes.Hits) != 1 || otherRes.Hits[0].MemoryID != otherMemID {
		t.Fatalf("other project search after remove = %+v err=%v", otherRes, err)
	}

	// Removing again is idempotent and writes no audit or outbox rows.
	auditBefore := countRows(t, s, "audit_event")
	outboxBefore := countRows(t, s, "outbox_event")
	if err := svc.RemoveMemory(ctx, f.Actor, f.OrgID, f.ProjectID, memID); err != nil {
		t.Fatalf("second RemoveMemory: %v", err)
	}
	if countRows(t, s, "audit_event") != auditBefore || countRows(t, s, "outbox_event") != outboxBefore {
		t.Fatal("RemoveMemory wrote audit/outbox rows")
	}
}
