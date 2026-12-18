package memory

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestHistoryTamperDetection(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	createAndUpdate := func(key string) []Revision {
		t.Helper()
		created, err := svc.Store(ctx, f.Actor, metaFor("tamper_create_"+key), baseStoreInput(f, key, "original content", "sha256:v1"))
		if err != nil {
			t.Fatalf("create %s: %v", key, err)
		}
		in := baseStoreInput(f, key, "updated content", "sha256:v2")
		in.ExpectedParentHash = strPtr(created.Memory.HeadHash)
		if _, err := svc.Store(ctx, f.Actor, metaFor("tamper_update_"+key), in); err != nil {
			t.Fatalf("update %s: %v", key, err)
		}
		history, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, key)
		if err != nil || len(history) != 2 {
			t.Fatalf("History %s = %d, %v", key, len(history), err)
		}
		return history
	}

	t.Run("content", func(t *testing.T) {
		history := createAndUpdate("tamper/content")
		requireExec(t, s, `UPDATE memory_revision SET content = 'tampered content' WHERE record::id(id) = $id;`,
			map[string]any{"id": history[0].ID})
		_, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "tamper/content")
		if !apperr.IsCode(err, apperr.CodeInternal) {
			t.Fatalf("History tampered content error = %v, want internal", err)
		}
	})
	t.Run("parent hash", func(t *testing.T) {
		history := createAndUpdate("tamper/parent")
		requireExec(t, s, `UPDATE memory_revision SET parent_hash = 'ffff' WHERE record::id(id) = $id;`,
			map[string]any{"id": history[1].ID})
		if _, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "tamper/parent"); !apperr.IsCode(err, apperr.CodeInternal) {
			t.Fatalf("History tampered parent error = %v, want internal", err)
		}
	})
	t.Run("forced flag", func(t *testing.T) {
		history := createAndUpdate("tamper/forced")
		requireExec(t, s, `UPDATE memory_revision SET forced = true WHERE record::id(id) = $id;`,
			map[string]any{"id": history[1].ID})
		if _, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "tamper/forced"); !apperr.IsCode(err, apperr.CodeInternal) {
			t.Fatalf("History tampered forced error = %v, want internal", err)
		}
	})
	t.Run("links json invalid", func(t *testing.T) {
		history := createAndUpdate("tamper/links")
		requireExec(t, s, `UPDATE memory_revision SET links_json = 'not-json' WHERE record::id(id) = $id;`,
			map[string]any{"id": history[0].ID})
		if _, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "tamper/links"); !apperr.IsCode(err, apperr.CodeInternal) {
			t.Fatalf("History tampered links_json error = %v, want internal", err)
		}
	})
	t.Run("head hash", func(t *testing.T) {
		createAndUpdate("tamper/head")
		got, err := svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, "tamper/head")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		requireExec(t, s, `UPDATE memory_entry SET head_hash = 'ffff' WHERE record::id(id) = $id;`,
			map[string]any{"id": got.ID})
		if _, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "tamper/head"); !apperr.IsCode(err, apperr.CodeInternal) {
			t.Fatalf("History tampered head error = %v, want internal", err)
		}
	})
}

func TestAuditChainAndOutboxForAllMutations(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	const (
		contentSecret1  = "AUDIT_CONTENT_SECRET_ONE"
		contentSecret2  = "AUDIT_CONTENT_SECRET_TWO"
		rationaleSecret = "AUDIT_RATIONALE_SECRET"
		evidenceSecret  = "AUDIT_EVIDENCE_SECRET"
	)
	createIn := baseStoreInput(f, "audit/key", contentSecret1, "sha256:v1")
	createIn.Rationale = rationaleSecret
	createIn.Links = []LinkInput{{ToKind: "file", ToRef: "audit-design", Relation: "supports", Evidence: evidenceSecret}}
	created, err := svc.Store(ctx, f.Actor, metaFor("audit_store_create"), createIn)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	updateIn := baseStoreInput(f, "audit/key", contentSecret2, "sha256:v2")
	updateIn.ExpectedParentHash = strPtr(created.Memory.HeadHash)
	updateIn.Rationale = rationaleSecret
	if _, err := svc.Store(ctx, f.Actor, metaFor("audit_store_update"), updateIn); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("audit_archive"), f.OrgID, f.ProjectID, "audit/key", "audit reason"); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if _, err := svc.Restore(ctx, f.Actor, metaFor("audit_restore"), f.OrgID, f.ProjectID, "audit/key"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	edge, err := svc.LinkEdge(ctx, f.Actor, metaFor("audit_link"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "task", Ref: "AUDIT-A"}, AnchorRef{Kind: "task", Ref: "AUDIT-B"},
		"contradicts", evidenceSecret, "manual")
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if err := svc.RetireEdge(ctx, f.Actor, metaFor("audit_retire"), f.OrgID, f.ProjectID, edge.ID); err != nil {
		t.Fatalf("retire: %v", err)
	}

	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	auditRows := requireRows(t, s,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, chain_id, chain_seq,
			actor_principal_id, actor_kind, action, resource_type, resource_id, outcome,
			request_id, trace_id, before_hash, after_hash, metadata_json
		FROM audit_event ORDER BY chain_seq ASC;`, nil)
	if len(auditRows) != 6 {
		t.Fatalf("audit rows = %d, want 6", len(auditRows))
	}
	wantActions := []string{
		"memory.store", "memory.store", "memory.archive", "memory.restore",
		"graph.edge.link", "graph.edge.retire",
	}
	wantResourceTypes := []string{
		"memory", "memory", "memory", "memory", "knowledge_edge", "knowledge_edge",
	}
	wantRequestLabels := []string{
		"audit_store_create", "audit_store_update", "audit_archive", "audit_restore",
		"audit_link", "audit_retire",
	}
	for i, row := range auditRows {
		if row["action"] != wantActions[i] || row["resource_type"] != wantResourceTypes[i] {
			t.Fatalf("audit[%d] action/resource = %v/%v, want %s/%s", i, row["action"], row["resource_type"], wantActions[i], wantResourceTypes[i])
		}
		if row["org_id"] != f.OrgID || row["workspace_id"] != f.WorkspaceID || row["project_id"] != f.ProjectID ||
			row["chain_id"] != "project:"+f.ProjectID {
			t.Fatalf("audit[%d] scope = %#v", i, row)
		}
		if seq, ok := intValue(row["chain_seq"]); !ok || seq != i+1 {
			t.Fatalf("audit[%d] chain_seq = %v", i, row["chain_seq"])
		}
		if row["actor_principal_id"] != f.PrincipalID || row["actor_kind"] != "human" || row["outcome"] != "success" {
			t.Fatalf("audit[%d] actor/outcome = %#v", i, row)
		}
		if stringValue(row["resource_id"]) == "" {
			t.Fatalf("audit[%d] empty resource_id", i)
		}
		if row["request_id"] != "req_"+wantRequestLabels[i] || row["trace_id"] != "trace_"+wantRequestLabels[i] {
			t.Fatalf("audit[%d] correlation = %v/%v", i, row["request_id"], row["trace_id"])
		}
		metaText := stringValue(row["metadata_json"])
		if !json.Valid([]byte(metaText)) {
			t.Fatalf("audit[%d] invalid metadata_json: %s", i, metaText)
		}
		for _, secret := range []string{contentSecret1, contentSecret2, rationaleSecret, evidenceSecret} {
			if strings.Contains(metaText, secret) {
				t.Fatalf("audit[%d] metadata leaked %q: %s", i, secret, metaText)
			}
		}
	}
	if auditRows[0]["resource_id"] != created.Memory.ID || auditRows[1]["resource_id"] != created.Memory.ID ||
		auditRows[2]["resource_id"] != created.Memory.ID || auditRows[3]["resource_id"] != created.Memory.ID ||
		auditRows[4]["resource_id"] != edge.ID || auditRows[5]["resource_id"] != edge.ID {
		t.Fatalf("audit resource ids mismatch: %#v", auditRows)
	}

	outboxRows := requireRows(t, s,
		`SELECT sequence, org_id, workspace_id, project_id, event_type, entity_type, entity_id, payload_json
		FROM outbox_event ORDER BY sequence ASC;`, nil)
	if len(outboxRows) != 6 {
		t.Fatalf("outbox rows = %d, want 6", len(outboxRows))
	}
	wantEvents := []string{
		"memory.stored", "memory.stored", "memory.archived", "memory.restored",
		"graph.edge.linked", "graph.edge.retired",
	}
	for i, row := range outboxRows {
		if seq, ok := intValue(row["sequence"]); !ok || seq != i+1 {
			t.Fatalf("outbox[%d] sequence = %v", i, row["sequence"])
		}
		if row["event_type"] != wantEvents[i] || row["entity_type"] != wantResourceTypes[i] ||
			row["entity_id"] != auditRows[i]["resource_id"] {
			t.Fatalf("outbox[%d] = %#v", i, row)
		}
		if row["org_id"] != f.OrgID || row["workspace_id"] != f.WorkspaceID || row["project_id"] != f.ProjectID {
			t.Fatalf("outbox[%d] scope = %#v", i, row)
		}
		payload := stringValue(row["payload_json"])
		if !json.Valid([]byte(payload)) {
			t.Fatalf("outbox[%d] invalid payload_json: %s", i, payload)
		}
		for _, secret := range []string{contentSecret1, contentSecret2, rationaleSecret, evidenceSecret} {
			if strings.Contains(payload, secret) {
				t.Fatalf("outbox[%d] payload leaked %q: %s", i, secret, payload)
			}
		}
	}
}
