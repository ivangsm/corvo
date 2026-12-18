package memory

import (
	"context"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestArchiveRestoreManifest(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	for _, key := range []string{"zeta", "alpha", "middle"} {
		if _, err := svc.Store(ctx, f.Actor, metaFor("seed_"+key), baseStoreInput(f, key, "content "+key, "sha256:"+key)); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}
	manifest, err := svc.ListManifest(ctx, f.Actor, f.OrgID, f.ProjectID)
	if err != nil {
		t.Fatalf("ListManifest: %v", err)
	}
	if len(manifest) != 3 || manifest[0].Key != "alpha" || manifest[1].Key != "middle" || manifest[2].Key != "zeta" {
		t.Fatalf("manifest ordering = %+v", manifest)
	}
	for _, entry := range manifest {
		if entry.ID == "" || entry.Digest == "" || entry.Revision != 1 || len(entry.HeadHash) != 64 {
			t.Fatalf("manifest entry = %+v", entry)
		}
		requireTimestamp(t, entry.UpdatedAt, "manifest.updated_at")
	}

	// Archive requires a non-empty reason and rejects blank reasons before writing.
	if _, err := svc.Archive(ctx, f.Actor, metaFor("archive_bad"), f.OrgID, f.ProjectID, "alpha", "  "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Archive blank reason error = %v, want invalid_argument", err)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("archive_missing"), f.OrgID, f.ProjectID, "missing", "cleanup"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("Archive missing error = %v, want not_found", err)
	}

	beforeArchiveAudit := countRows(t, s, "audit_event")
	archived, err := svc.Archive(ctx, f.Actor, metaFor("archive_alpha"), f.OrgID, f.ProjectID, "alpha", "superseded by policy")
	if err != nil {
		t.Fatalf("Archive alpha: %v", err)
	}
	if !archived.Archived || archived.Key != "alpha" || archived.UpdatedBy != f.PrincipalID {
		t.Fatalf("archived memory = %+v", archived)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("archive_again"), f.OrgID, f.ProjectID, "alpha", "again"); !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("second Archive error = %v, want conflict", err)
	}
	if countRows(t, s, "audit_event") != beforeArchiveAudit+1 {
		t.Fatalf("archive audit count changed unexpectedly")
	}
	got, err := svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, "alpha")
	if err != nil || !got.Archived {
		t.Fatalf("Get archived = %+v, %v", got, err)
	}
	hist, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "alpha")
	if err != nil || len(hist) != 1 {
		t.Fatalf("History archived = %d, %v", len(hist), err)
	}
	manifest, err = svc.ListManifest(ctx, f.Actor, f.OrgID, f.ProjectID)
	if err != nil {
		t.Fatalf("ListManifest after archive: %v", err)
	}
	if len(manifest) != 2 || manifest[0].Key != "middle" || manifest[1].Key != "zeta" {
		t.Fatalf("manifest after archive = %+v", manifest)
	}

	if _, err := svc.Restore(ctx, f.Actor, metaFor("restore_missing"), f.OrgID, f.ProjectID, "missing"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("Restore missing error = %v, want not_found", err)
	}
	if _, err := svc.Restore(ctx, f.Actor, metaFor("restore_not_archived"), f.OrgID, f.ProjectID, "zeta"); !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("Restore non-archived error = %v, want conflict", err)
	}
	restored, err := svc.Restore(ctx, f.Actor, metaFor("restore_alpha"), f.OrgID, f.ProjectID, "alpha")
	if err != nil {
		t.Fatalf("Restore alpha: %v", err)
	}
	if restored.Archived || restored.UpdatedBy != f.PrincipalID {
		t.Fatalf("restored memory = %+v", restored)
	}
	if _, err := svc.Restore(ctx, f.Actor, metaFor("restore_again"), f.OrgID, f.ProjectID, "alpha"); !apperr.IsCode(err, apperr.CodeConflict) {
		t.Fatalf("second Restore error = %v, want conflict", err)
	}
	manifest, err = svc.ListManifest(ctx, f.Actor, f.OrgID, f.ProjectID)
	if err != nil {
		t.Fatalf("ListManifest after restore: %v", err)
	}
	if len(manifest) != 3 || manifest[0].Key != "alpha" || manifest[1].Key != "middle" || manifest[2].Key != "zeta" {
		t.Fatalf("manifest after restore = %+v", manifest)
	}

	// Archive and restore do not add revisions.
	if countRows(t, s, "memory_revision") != 3 {
		t.Fatalf("revision count after archive/restore = %d, want 3", countRows(t, s, "memory_revision"))
	}
	auditRows := requireRows(t, s,
		`SELECT action, resource_id, actor_principal_id, actor_kind, request_id, trace_id, metadata_json
		FROM audit_event ORDER BY chain_seq ASC;`, nil)
	seenActions := map[string]int{}
	for _, row := range auditRows {
		seenActions[stringValue(row["action"])]++
		if row["actor_principal_id"] != f.PrincipalID || row["actor_kind"] != "human" {
			t.Fatalf("audit actor mismatch: %#v", row)
		}
		if !strings.HasPrefix(stringValue(row["request_id"]), "req_") || !strings.HasPrefix(stringValue(row["trace_id"]), "trace_") {
			t.Fatalf("audit correlation mismatch: %#v", row)
		}
	}
	if seenActions["memory.store"] != 3 || seenActions["memory.archive"] != 1 || seenActions["memory.restore"] != 1 {
		t.Fatalf("audit action counts = %#v", seenActions)
	}
	outboxRows := requireRows(t, s, `SELECT sequence, event_type FROM outbox_event ORDER BY sequence ASC;`, nil)
	if len(outboxRows) != 5 {
		t.Fatalf("outbox rows = %d, want 5", len(outboxRows))
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox sequence[%d] = %d, want %d", i, seq, i+1)
		}
	}
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestTenantAndProjectIsolation(t *testing.T) {
	svc, s := newTestService(t, 6)
	ctx := testContext(t)
	tenantA := seedTenant(t, s)
	tenantB := seedTenant(t, s)

	if _, err := svc.Store(ctx, tenantA.Actor, metaFor("a_store"), baseStoreInput(tenantA, "shared/key", "tenant A content", "sha256:a")); err != nil {
		t.Fatalf("store tenant A: %v", err)
	}
	edgeA, err := svc.LinkEdge(ctx, tenantA.Actor, metaFor("a_link"), tenantA.OrgID, tenantA.ProjectID,
		AnchorRef{Kind: "task", Ref: "A"}, AnchorRef{Kind: "task", Ref: "B"}, "supports", "ev", "manual")
	if err != nil {
		t.Fatalf("link tenant A: %v", err)
	}

	// Cross-org actor/org mismatch is always forbidden.
	crossActor := tenantB.Actor
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"Store", func() error {
			_, err := svc.Store(ctx, crossActor, metaFor("cross_store"), baseStoreInput(tenantA, "k", "v", "d"))
			return err
		}},
		{"Get", func() error {
			_, err := svc.Get(ctx, crossActor, tenantA.OrgID, tenantA.ProjectID, "shared/key")
			return err
		}},
		{"History", func() error {
			_, err := svc.History(ctx, crossActor, tenantA.OrgID, tenantA.ProjectID, "shared/key")
			return err
		}},
		{"Archive", func() error {
			_, err := svc.Archive(ctx, crossActor, metaFor("cross_archive"), tenantA.OrgID, tenantA.ProjectID, "shared/key", "reason")
			return err
		}},
		{"Restore", func() error {
			_, err := svc.Restore(ctx, crossActor, metaFor("cross_restore"), tenantA.OrgID, tenantA.ProjectID, "shared/key")
			return err
		}},
		{"ListManifest", func() error {
			_, err := svc.ListManifest(ctx, crossActor, tenantA.OrgID, tenantA.ProjectID)
			return err
		}},
		{"LinkEdge", func() error {
			_, err := svc.LinkEdge(ctx, crossActor, metaFor("cross_link"), tenantA.OrgID, tenantA.ProjectID,
				AnchorRef{Kind: "task", Ref: "A"}, AnchorRef{Kind: "task", Ref: "C"}, "supports", "ev", "manual")
			return err
		}},
		{"RetireEdge", func() error {
			return svc.RetireEdge(ctx, crossActor, metaFor("cross_retire"), tenantA.OrgID, tenantA.ProjectID, edgeA.ID)
		}},
		{"Traverse", func() error {
			_, err := svc.Traverse(ctx, crossActor, tenantA.OrgID, tenantA.ProjectID,
				AnchorRef{Kind: "task", Ref: "A"}, 1, "out", nil)
			return err
		}},
	} {
		t.Run("forbidden_"+tc.name, func(t *testing.T) {
			if err := tc.call(); !apperr.IsCode(err, apperr.CodeForbidden) {
				t.Fatalf("%s error = %v, want forbidden", tc.name, err)
			}
		})
	}

	// Using tenant B's org with tenant A's project IDs must not leak rows.
	bStoreB := baseStoreInput(tenantB, "shared/key", "tenant B content", "sha256:b")
	bStoreAProject := bStoreB
	bStoreAProject.ProjectID = tenantA.ProjectID
	if _, err := svc.Store(ctx, tenantB.Actor, metaFor("b_wrong_project"), bStoreAProject); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("Store cross-org project error = %v, want not_found", err)
	}
	if _, err := svc.Get(ctx, tenantB.Actor, tenantB.OrgID, tenantA.ProjectID, "shared/key"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("Get cross-org project error = %v, want not_found", err)
	}
	if _, err := svc.History(ctx, tenantB.Actor, tenantB.OrgID, tenantA.ProjectID, "shared/key"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("History cross-org project error = %v, want not_found", err)
	}
	if _, err := svc.ListManifest(ctx, tenantB.Actor, tenantB.OrgID, tenantA.ProjectID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("ListManifest cross-org project error = %v, want not_found", err)
	}
	if _, err := svc.LinkEdge(ctx, tenantB.Actor, metaFor("b_cross_link"), tenantB.OrgID, tenantA.ProjectID,
		AnchorRef{Kind: "task", Ref: "A"}, AnchorRef{Kind: "task", Ref: "B"}, "supports", "ev", "manual"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("LinkEdge cross-org project error = %v, want not_found", err)
	}
	if err := svc.RetireEdge(ctx, tenantB.Actor, metaFor("b_cross_retire"), tenantB.OrgID, tenantA.ProjectID, edgeA.ID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("RetireEdge cross-org project error = %v, want not_found", err)
	}
	if _, err := svc.Traverse(ctx, tenantB.Actor, tenantB.OrgID, tenantA.ProjectID,
		AnchorRef{Kind: "task", Ref: "A"}, 1, "out", nil); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("Traverse cross-org project error = %v, want not_found", err)
	}

	// Tenant B can store the same key independently in its own project.
	resB, err := svc.Store(ctx, tenantB.Actor, metaFor("b_store"), baseStoreInput(tenantB, "shared/key", "tenant B content", "sha256:b"))
	if err != nil {
		t.Fatalf("store tenant B: %v", err)
	}
	if resB.Memory.ID == "" || resB.Memory.Content != "tenant B content" {
		t.Fatalf("tenant B memory = %+v", resB.Memory)
	}
	gotA, err := svc.Get(ctx, tenantA.Actor, tenantA.OrgID, tenantA.ProjectID, "shared/key")
	if err != nil || gotA.Content != "tenant A content" {
		t.Fatalf("tenant A memory after B store = %+v, %v", gotA, err)
	}
	gotB, err := svc.Get(ctx, tenantB.Actor, tenantB.OrgID, tenantB.ProjectID, "shared/key")
	if err != nil || gotB.Content != "tenant B content" {
		t.Fatalf("tenant B memory = %+v, %v", gotB, err)
	}

	// Same org, different project: rows, anchors, edges, and traversal are isolated.
	otherProject := addProject(t, s, tenantA.OrgID, tenantA.WorkspaceID, "Other")
	if _, err := svc.Store(ctx, tenantA.Actor, metaFor("other_store"), StoreInput{
		OrgID: tenantA.OrgID, WorkspaceID: tenantA.WorkspaceID, ProjectID: otherProject,
		Key: "shared/key", Content: "other project content", Digest: "sha256:other",
		Rationale: "other", AuthorPrincipalID: tenantA.PrincipalID, AuthorKind: "human",
	}); err != nil {
		t.Fatalf("store other project: %v", err)
	}
	otherGot, err := svc.Get(ctx, tenantA.Actor, tenantA.OrgID, otherProject, "shared/key")
	if err != nil || otherGot.Content != "other project content" {
		t.Fatalf("other project Get = %+v, %v", otherGot, err)
	}
	if _, err := svc.Archive(ctx, tenantA.Actor, metaFor("other_archive"), tenantA.OrgID, otherProject, "shared/key", "reason"); err != nil {
		t.Fatalf("archive other project memory: %v", err)
	}
	original, err := svc.Get(ctx, tenantA.Actor, tenantA.OrgID, tenantA.ProjectID, "shared/key")
	if err != nil || original.Archived {
		t.Fatalf("cross-project archive mutated original: %+v, %v", original, err)
	}
	if err := svc.RetireEdge(ctx, tenantA.Actor, metaFor("other_retire"), tenantA.OrgID, otherProject, edgeA.ID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("RetireEdge cross-project error = %v, want not_found", err)
	}
	g, err := svc.Traverse(ctx, tenantA.Actor, tenantA.OrgID, otherProject, AnchorRef{Kind: "task", Ref: "A"}, 1, "out", nil)
	if err != nil {
		t.Fatalf("Traverse other project: %v", err)
	}
	if len(g.Nodes) != 0 || len(g.Edges) != 0 {
		t.Fatalf("other project traversal leaked graph: %+v", g)
	}

	// Workspace mismatch on Store is rejected.
	wrongWS := tenantA.WorkspaceID
	otherWS := addWorkspace(t, s, tenantA.OrgID, "Other WS")
	wrongWSStore := baseStoreInput(tenantA, "ws/key", "v", "d")
	wrongWSStore.WorkspaceID = otherWS
	if _, err := svc.Store(ctx, tenantA.Actor, metaFor("wrong_ws"), wrongWSStore); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("Store workspace mismatch error = %v, want not_found: ws=%s", err, wrongWS)
	}

	// Empty actor org is forbidden; empty org ID param is invalid.
	if _, err := svc.Get(ctx, events.Actor{PrincipalID: "prn_x"}, tenantA.OrgID, tenantA.ProjectID, "shared/key"); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("Get empty actor org error = %v, want forbidden", err)
	}
	if _, err := svc.Get(ctx, tenantA.Actor, " ", tenantA.ProjectID, "shared/key"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Get empty org id error = %v, want invalid_argument", err)
	}

	// Edge from tenant A remains active after failed cross-project retire.
	rows := requireRows(t, s, `SELECT active FROM knowledge_edge WHERE record::id(id) = $id;`, map[string]any{"id": edgeA.ID})
	if len(rows) != 1 || rows[0]["active"] != true {
		t.Fatalf("tenant A edge mutated: %#v", rows)
	}
}

func TestRollbackAndFailureNoPartialRows(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	allMemoryTables := []string{"memory_entry", "memory_revision", "anchor", "knowledge_edge", "audit_event", "outbox_event"}
	assertEmpty := func(label string) {
		t.Helper()
		for _, table := range allMemoryTables {
			if n := countRows(t, s, table); n != 0 {
				t.Fatalf("%s: %s rows = %d, want 0", label, table, n)
			}
		}
	}

	// Missing request_id fails RecordTx after domain writes; full tx rolls back.
	noMeta := baseStoreInput(f, "rollback/key", "v1", "sha256:v1")
	noMeta.Links = []LinkInput{{ToKind: "file", ToRef: "design", Relation: "supports", Evidence: "EV"}}
	if _, err := svc.Store(ctx, f.Actor, events.Meta{}, noMeta); err == nil {
		t.Fatalf("Store without request_id: expected error")
	}
	assertEmpty("failed store")

	// Pre-cancelled context must not write anything.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.Store(cancelled, f.Actor, metaFor("cancelled_store"), baseStoreInput(f, "cancel/key", "v1", "sha256:v1")); err == nil {
		t.Fatalf("Store with cancelled context: expected error")
	}
	assertEmpty("cancelled store")

	// Successful baseline.
	created, err := svc.Store(ctx, f.Actor, metaFor("baseline"), baseStoreInput(f, "rollback/key", "v1", "sha256:v1"))
	if err != nil {
		t.Fatalf("baseline Store: %v", err)
	}
	baselineCounts := map[string]int{}
	for _, table := range allMemoryTables {
		baselineCounts[table] = countRows(t, s, table)
	}

	// Failed update with new links rolls back memory, revision, anchors, edges, audit, outbox.
	failedUpdate := baseStoreInput(f, "rollback/key", "v2", "sha256:v2")
	failedUpdate.ExpectedParentHash = strPtr(created.Memory.HeadHash)
	failedUpdate.Links = []LinkInput{{ToKind: "file", ToRef: "new-anchor", Relation: "supports", Evidence: "EV"}}
	if _, err := svc.Store(ctx, f.Actor, events.Meta{}, failedUpdate); err == nil {
		t.Fatalf("update without request_id: expected error")
	}
	for _, table := range allMemoryTables {
		if got := countRows(t, s, table); got != baselineCounts[table] {
			t.Fatalf("failed update changed %s rows: got %d, want %d", table, got, baselineCounts[table])
		}
	}
	got, err := svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, "rollback/key")
	if err != nil || got.Content != "v1" || got.Revision != 1 || got.HeadHash != created.Memory.HeadHash {
		t.Fatalf("memory after failed update = %+v, %v", got, err)
	}

	// Failed Archive/Restore/LinkEdge/RetireEdge roll back cleanly.
	if _, err := svc.Archive(ctx, f.Actor, events.Meta{}, f.OrgID, f.ProjectID, "rollback/key", "reason"); err == nil {
		t.Fatalf("Archive without request_id: expected error")
	}
	got, _ = svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, "rollback/key")
	if got.Archived {
		t.Fatalf("failed archive mutated memory: %+v", got)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, events.Meta{}, f.OrgID, f.ProjectID,
		AnchorRef{Kind: "task", Ref: "X"}, AnchorRef{Kind: "task", Ref: "Y"}, "supports", "EV", "manual"); err == nil {
		t.Fatalf("LinkEdge without request_id: expected error")
	}
	for _, table := range allMemoryTables {
		if got := countRows(t, s, table); got != baselineCounts[table] {
			t.Fatalf("failed archive/link changed %s rows: got %d, want %d", table, got, baselineCounts[table])
		}
	}

	// Create a link then exercise failing restore/retire.
	edge, err := svc.LinkEdge(ctx, f.Actor, metaFor("baseline_link"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "task", Ref: "X"}, AnchorRef{Kind: "task", Ref: "Y"}, "supports", "EV", "manual")
	if err != nil {
		t.Fatalf("baseline LinkEdge: %v", err)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("baseline_archive"), f.OrgID, f.ProjectID, "rollback/key", "reason"); err != nil {
		t.Fatalf("baseline Archive: %v", err)
	}
	countsBeforeFailures := map[string]int{}
	for _, table := range allMemoryTables {
		countsBeforeFailures[table] = countRows(t, s, table)
	}
	if _, err := svc.Restore(ctx, f.Actor, events.Meta{}, f.OrgID, f.ProjectID, "rollback/key"); err == nil {
		t.Fatalf("Restore without request_id: expected error")
	}
	if err := svc.RetireEdge(ctx, f.Actor, events.Meta{}, f.OrgID, f.ProjectID, edge.ID); err == nil {
		t.Fatalf("RetireEdge without request_id: expected error")
	}
	for _, table := range allMemoryTables {
		if got := countRows(t, s, table); got != countsBeforeFailures[table] {
			t.Fatalf("failed restore/retire changed %s rows: got %d, want %d", table, got, countsBeforeFailures[table])
		}
	}
	got, _ = svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, "rollback/key")
	if !got.Archived {
		t.Fatalf("failed restore unarchived memory: %+v", got)
	}
	edgeRows := requireRows(t, s, `SELECT active FROM knowledge_edge WHERE record::id(id) = $id;`, map[string]any{"id": edge.ID})
	if len(edgeRows) != 1 || edgeRows[0]["active"] != true {
		t.Fatalf("failed retire changed edge: %#v", edgeRows)
	}
}
