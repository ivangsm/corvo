package memory

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestStoreCreateUpdateHistoryAndAudit(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	in := baseStoreInput(f, "architecture/decision", "line one\nCONTENT_SECRET_TOKEN\nline three", "sha256:v1")
	in.Rationale = "RATIONALE_SECRET_TOKEN"
	res, err := svc.Store(ctx, f.Actor, metaFor("create"), in)
	if err != nil {
		t.Fatalf("Store create: %v", err)
	}
	if !res.Created || res.Memory.ID == "" || !strings.HasPrefix(res.Memory.ID, "mem_") {
		t.Fatalf("create result = %+v", res)
	}
	if res.Memory.Revision != 1 || res.Memory.Content != in.Content || res.Memory.Digest != "sha256:v1" ||
		res.Memory.Key != in.Key || res.Memory.OrgID != f.OrgID || res.Memory.ProjectID != f.ProjectID ||
		res.Memory.WorkspaceID != f.WorkspaceID || res.Memory.Archived || res.Memory.CreatedBy != f.PrincipalID ||
		res.Memory.UpdatedBy != f.PrincipalID {
		t.Fatalf("created memory = %+v", res.Memory)
	}
	requireTimestamp(t, res.Memory.CreatedAt, "memory.created_at")
	requireTimestamp(t, res.Memory.UpdatedAt, "memory.updated_at")
	if len(res.Memory.HeadHash) != 64 || res.Memory.HeadHash != strings.ToLower(res.Memory.HeadHash) {
		t.Fatalf("head hash = %q", res.Memory.HeadHash)
	}
	if res.Revision.Seq != 1 || res.Revision.ParentHash != "" || res.Revision.Hash != res.Memory.HeadHash ||
		res.Revision.Forced || res.Revision.MemoryID != res.Memory.ID || res.Revision.Content != in.Content ||
		res.Revision.Digest != "sha256:v1" || res.Revision.Rationale != in.Rationale ||
		res.Revision.AuthorPrincipalID != f.PrincipalID || res.Revision.AuthorKind != "human" {
		t.Fatalf("created revision = %+v", res.Revision)
	}
	if res.Revision.LinksJSON == nil || *res.Revision.LinksJSON != "[]" {
		t.Fatalf("created revision links_json = %v, want []", res.Revision.LinksJSON)
	}
	if res.Links == nil || len(res.Links) != 0 {
		t.Fatalf("created links = %#v, want non-nil empty", res.Links)
	}
	requireTimestamp(t, res.Revision.CreatedAt, "revision.created_at")

	// Update with correct expected parent hash and distinct revision author.
	update := baseStoreInput(f, in.Key, "line one\nline two\nline three", "sha256:v2")
	update.ExpectedParentHash = strPtr(res.Memory.HeadHash)
	update.Rationale = "second rationale"
	update.AuthorPrincipalID = mustID(t, "prn")
	update.AuthorKind = "agent"
	upd, err := svc.Store(ctx, f.Actor, metaFor("update"), update)
	if err != nil {
		t.Fatalf("Store update: %v", err)
	}
	if upd.Created || upd.Memory.ID != res.Memory.ID || upd.Memory.Revision != 2 ||
		upd.Memory.Content != update.Content || upd.Memory.Digest != "sha256:v2" ||
		upd.Memory.CreatedBy != f.PrincipalID || upd.Memory.UpdatedBy != f.PrincipalID {
		t.Fatalf("updated memory = %+v", upd.Memory)
	}
	if upd.Revision.Seq != 2 || upd.Revision.ParentHash != res.Memory.HeadHash ||
		upd.Revision.Hash != upd.Memory.HeadHash || upd.Revision.Forced ||
		upd.Revision.AuthorPrincipalID != update.AuthorPrincipalID || upd.Revision.AuthorKind != "agent" {
		t.Fatalf("updated revision = %+v", upd.Revision)
	}
	if upd.Revision.Hash == res.Revision.Hash {
		t.Fatalf("revision hash did not change on update")
	}

	got, err := svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, in.Key)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != upd.Memory.ID || got.Content != update.Content || got.HeadHash != upd.Revision.Hash || got.Revision != 2 {
		t.Fatalf("Get = %+v", got)
	}

	history, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, in.Key)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(history) != 2 || history[0].Seq != 1 || history[1].Seq != 2 ||
		history[1].ParentHash != history[0].Hash || history[0].ParentHash != "" ||
		history[1].Hash != upd.Memory.HeadHash {
		t.Fatalf("history = %+v", history)
	}

	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	auditRows := requireRows(t, s,
		`SELECT action, resource_type, resource_id, actor_principal_id, actor_kind, request_id, trace_id, before_hash, after_hash, metadata_json
		FROM audit_event WHERE resource_type = 'memory' ORDER BY chain_seq ASC;`, nil)
	if len(auditRows) != 2 {
		t.Fatalf("memory audit rows = %d, want 2", len(auditRows))
	}
	for i, want := range []struct {
		action     string
		beforeHash string
		afterHash  string
		key        string
	}{{"memory.store", "", res.Revision.Hash, "create"}, {"memory.store", res.Revision.Hash, upd.Revision.Hash, "update"}} {
		row := auditRows[i]
		if row["action"] != want.action || row["resource_type"] != "memory" || row["resource_id"] == "" ||
			row["actor_principal_id"] != f.PrincipalID || row["actor_kind"] != "human" ||
			row["request_id"] != "req_"+want.key || row["trace_id"] != "trace_"+want.key {
			t.Fatalf("audit row %d = %#v", i, row)
		}
		if stringValue(row["before_hash"]) != want.beforeHash || stringValue(row["after_hash"]) != want.afterHash {
			t.Fatalf("audit row %d before/after = %q/%q", i, stringValue(row["before_hash"]), stringValue(row["after_hash"]))
		}
		if meta := stringValue(row["metadata_json"]); !strings.Contains(meta, f.ProjectID) || !strings.Contains(meta, in.Key) {
			t.Fatalf("audit row %d metadata = %s", i, meta)
		}
	}
	outboxRows := requireRows(t, s,
		`SELECT sequence, event_type, entity_type, entity_id, payload_json FROM outbox_event ORDER BY sequence ASC;`, nil)
	if len(outboxRows) != 2 {
		t.Fatalf("outbox rows = %d, want 2", len(outboxRows))
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 || row["event_type"] != "memory.stored" ||
			row["entity_type"] != "memory" || row["entity_id"] != res.Memory.ID {
			t.Fatalf("outbox row %d = %#v", i, row)
		}
	}
	for _, table := range []string{"audit_event", "outbox_event"} {
		column := "metadata_json"
		if table == "outbox_event" {
			column = "payload_json"
		}
		rows := requireRows(t, s, `SELECT `+column+` FROM `+table+`;`, nil)
		for _, row := range rows {
			text := stringValue(row[column])
			for _, secret := range []string{"CONTENT_SECRET_TOKEN", "RATIONALE_SECRET_TOKEN"} {
				if strings.Contains(text, secret) {
					t.Fatalf("%s leaked %q: %s", table, secret, text)
				}
			}
		}
	}
}

func TestStoreStaleRevisionDetailsAndDiff(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	created, err := svc.Store(ctx, f.Actor, metaFor("create"), baseStoreInput(f, "stale/key", "alpha\nbeta\ngamma", "sha256:v1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	baseAudit := countRows(t, s, "audit_event")
	baseOutbox := countRows(t, s, "outbox_event")

	stale := baseStoreInput(f, "stale/key", "alpha\nBETA\ngamma\ndelta", "sha256:v2")
	stale.ExpectedParentHash = strPtr("deadbeef")
	_, err = svc.Store(ctx, f.Actor, metaFor("stale"), stale)
	ae, ok := apperr.As(err)
	if !ok || ae.Code != apperr.CodeStaleRevision {
		t.Fatalf("stale error = %v, want stale_revision", err)
	}
	if strings.TrimSpace(ae.Message) == "" || !strings.Contains(ae.Message, "forced=true") {
		t.Fatalf("stale message = %q", ae.Message)
	}
	if ae.Details["current_hash"] != created.Memory.HeadHash ||
		ae.Details["actual_head_hash"] != created.Memory.HeadHash ||
		ae.Details["expected_parent_hash"] != "deadbeef" ||
		ae.Details["current_content"] != created.Memory.Content {
		t.Fatalf("stale details = %#v", ae.Details)
	}
	diff, _ := ae.Details["diff"].(string)
	if !strings.Contains(diff, "--- current") || !strings.Contains(diff, "+++ proposed") ||
		!strings.Contains(diff, "-beta") || !strings.Contains(diff, "+BETA") || !strings.Contains(diff, "+delta") {
		t.Fatalf("stale diff = %q", diff)
	}
	if countRows(t, s, "audit_event") != baseAudit || countRows(t, s, "outbox_event") != baseOutbox {
		t.Fatalf("stale update wrote audit/outbox")
	}
	hist, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "stale/key")
	if err != nil || len(hist) != 1 {
		t.Fatalf("history after stale = %d, %v", len(hist), err)
	}

	// Missing expected parent hash on an existing key is stale.
	missing := baseStoreInput(f, "stale/key", "new", "sha256:v3")
	_, err = svc.Store(ctx, f.Actor, metaFor("missing"), missing)
	ae, ok = apperr.As(err)
	if !ok || ae.Code != apperr.CodeStaleRevision {
		t.Fatalf("missing expected error = %v, want stale_revision", err)
	}
	if ae.Details["expected_parent_hash"] != "" || ae.Details["current_hash"] != created.Memory.HeadHash ||
		ae.Details["current_content"] != created.Memory.Content {
		t.Fatalf("missing expected details = %#v", ae.Details)
	}

	// Explicit empty expected parent hash on existing key is also stale.
	emptyExpected := baseStoreInput(f, "stale/key", "new", "sha256:v3")
	emptyExpected.ExpectedParentHash = strPtr("")
	_, err = svc.Store(ctx, f.Actor, metaFor("empty_expected"), emptyExpected)
	if !apperr.IsCode(err, apperr.CodeStaleRevision) {
		t.Fatalf("empty expected error = %v, want stale_revision", err)
	}

	// Creating an existing key without force is stale and leaks current head details.
	recreate := baseStoreInput(f, "stale/key", "replacement", "sha256:v4")
	_, err = svc.Store(ctx, f.Actor, metaFor("recreate"), recreate)
	ae, ok = apperr.As(err)
	if !ok || ae.Code != apperr.CodeStaleRevision {
		t.Fatalf("recreate error = %v, want stale_revision", err)
	}
	if ae.Details["current_hash"] != created.Memory.HeadHash || ae.Details["current_content"] != created.Memory.Content ||
		!strings.Contains(ae.Details["diff"].(string), "+replacement") {
		t.Fatalf("recreate details = %#v", ae.Details)
	}

	// Expected parent provided for an absent key is stale.
	absent := baseStoreInput(f, "absent/key", "new", "sha256:v1")
	absent.ExpectedParentHash = strPtr(created.Memory.HeadHash)
	_, err = svc.Store(ctx, f.Actor, metaFor("absent_expected"), absent)
	ae, ok = apperr.As(err)
	if !ok || ae.Code != apperr.CodeStaleRevision {
		t.Fatalf("absent expected error = %v, want stale_revision", err)
	}
	if ae.Details["current_hash"] != "" || ae.Details["expected_parent_hash"] != created.Memory.HeadHash ||
		ae.Details["current_content"] != "" {
		t.Fatalf("absent expected details = %#v", ae.Details)
	}
	if countRows(t, s, "memory_entry") != 1 || countRows(t, s, "memory_revision") != 1 {
		t.Fatalf("stale attempts mutated memory rows")
	}
	if countRows(t, s, "audit_event") != baseAudit || countRows(t, s, "outbox_event") != baseOutbox {
		t.Fatalf("stale attempts wrote audit/outbox")
	}
}

func TestStoreForceOverwrite(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	created, err := svc.Store(ctx, f.Actor, metaFor("create"), baseStoreInput(f, "force/key", "v1", "sha256:v1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	forced := baseStoreInput(f, "force/key", "v2", "sha256:v2")
	forced.Forced = true
	// No expected parent hash: forced allows missing/mismatched parent.
	res2, err := svc.Store(ctx, f.Actor, metaFor("force1"), forced)
	if err != nil {
		t.Fatalf("forced update: %v", err)
	}
	if res2.Created || res2.Memory.ID != created.Memory.ID || res2.Memory.Revision != 2 ||
		res2.Memory.Content != "v2" || !res2.Revision.Forced || res2.Revision.ParentHash != created.Memory.HeadHash ||
		res2.Revision.Seq != 2 {
		t.Fatalf("forced result = %+v", res2)
	}
	forced.ExpectedParentHash = strPtr("wrong")
	res3, err := svc.Store(ctx, f.Actor, metaFor("force2"), forced)
	if err != nil {
		t.Fatalf("forced update with wrong expected: %v", err)
	}
	if res3.Revision.Seq != 3 || !res3.Revision.Forced || res3.Revision.ParentHash != res2.Revision.Hash {
		t.Fatalf("second forced revision = %+v", res3.Revision)
	}

	// Forced create of absent key still records forced=false.
	fresh := baseStoreInput(f, "force/new", "genesis", "sha256:g")
	fresh.Forced = true
	resNew, err := svc.Store(ctx, f.Actor, metaFor("force_new"), fresh)
	if err != nil {
		t.Fatalf("forced create: %v", err)
	}
	if !resNew.Created || resNew.Revision.Forced || resNew.Revision.Seq != 1 || resNew.Revision.ParentHash != "" {
		t.Fatalf("forced create result = %+v", resNew)
	}
	hist, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "force/key")
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(hist) != 3 || hist[0].Forced || !hist[1].Forced || !hist[2].Forced {
		t.Fatalf("forced history flags = %+v", hist)
	}
}
