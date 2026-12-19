package work

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestHandoffEvidenceDurabilityMemoryAndRollback(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "handoff evidence task", 0)
	claimed, err := f.svc.ClaimTask(ctx, f.agent, metaFor("claim_handoff_evidence"), ClaimInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	if claimed.LeaseID == nil {
		t.Fatalf("ClaimTask returned no lease")
	}
	leaseID := *claimed.LeaseID

	if err := f.s.Exec(ctx,
		`CREATE memory_entry SET id = 'mem_handoff_project', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			key = 'handoff/project-key', content = 'project content', digest = 'sha256:handoff-project', head_hash = 'head1',
			revision = 1, archived = false, created_by = $human_id, updated_by = $human_id;`,
		map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": f.human.PrincipalID}); err != nil {
		t.Fatalf("seed project memory: %v", err)
	}
	if err := f.s.Exec(ctx,
		`CREATE memory_entry SET id = 'mem_handoff_other_org', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			key = 'handoff/other-org-key', content = 'other org content', digest = 'sha256:handoff-other', head_hash = 'head2',
			revision = 1, archived = false, created_by = $human_id, updated_by = $human_id;`,
		map[string]any{"org_id": f.otherOrgID, "ws_id": f.otherWSID, "project_id": f.otherProj, "human_id": f.otherActor.PrincipalID}); err != nil {
		t.Fatalf("seed other org memory: %v", err)
	}

	base := func() HandoffInput {
		return HandoffInput{
			OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
			TaskID: task.ID, LeaseID: leaseID,
			Outcome: "PASS", Summary: "evidence validation", Evidence: []string{"memory:handoff/project-key"},
			Complete: false,
		}
	}

	invalidCases := []struct {
		name     string
		evidence string
		mod      func(*HandoffInput)
		code     apperr.Code
	}{
		{name: "missing memory", evidence: "memory:missing", code: apperr.CodeNotFound},
		{name: "missing memory case insensitive", evidence: "MEMORY:missing", code: apperr.CodeNotFound},
		{name: "missing memory complete rollback", evidence: "memory:missing", code: apperr.CodeNotFound, mod: func(in *HandoffInput) {
			in.Complete = true
			in.ToStatus = "doing"
		}},
		{name: "memory key in other org", evidence: "memory:handoff/other-org-key", code: apperr.CodeNotFound},
		{name: "empty memory key", evidence: "memory:", code: apperr.CodeInvalidArgument},
		{name: "blank memory key", evidence: "memory:   ", code: apperr.CodeInvalidArgument},
		{name: "absolute path", evidence: "/tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "user path", evidence: "~/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "file URI absolute", evidence: "file:///tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "file URI local host", evidence: "file://localhost/tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "file absolute path", evidence: "file:/tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "relative tmp path", evidence: "file:../tmp/evidence.txt", code: apperr.CodeInvalidArgument},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			in.Evidence = []string{tc.evidence}
			if tc.mod != nil {
				tc.mod(&in)
			}
			beforeHandoffs := countRows(t, f.s, "handoff", "", nil)
			beforeTransitions := countRows(t, f.s, "task_transition", "", nil)
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_evidence_bad"), in)
			requireAppCode(t, err, tc.code)
			if tc.code == apperr.CodeInvalidArgument && (strings.HasPrefix(tc.evidence, "file:") || tc.name == "absolute path" || tc.name == "user path") {
				if !strings.Contains(err.Error(), "durable references") {
					t.Fatalf("error %q does not mention durable references", err.Error())
				}
			}
			if got := countRows(t, f.s, "handoff", "", nil); got != beforeHandoffs {
				t.Fatalf("handoff rows = %d, want unchanged %d", got, beforeHandoffs)
			}
			if got := countRows(t, f.s, "task_transition", "", nil); got != beforeTransitions {
				t.Fatalf("task_transition rows = %d, want unchanged %d", got, beforeTransitions)
			}
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
			checkTask, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
			if err != nil {
				t.Fatalf("GetTask after rejected handoff: %v", err)
			}
			if checkTask.Status != "todo" || checkTask.LeaseID == nil || *checkTask.LeaseID != leaseID ||
				checkTask.LeaseOwner == nil || *checkTask.LeaseOwner != f.agent.PrincipalID {
				t.Fatalf("task mutated by rejected handoff: %+v", checkTask)
			}
		})
	}

	// Excerpt: positive cases below each write their own immutable handoff.
	positive := []struct {
		name     string
		evidence []string
		want     []string
	}{
		{name: "memory existing", evidence: []string{"memory:handoff/project-key"}, want: []string{"memory:handoff/project-key"}},
		{name: "memory existing case insensitive", evidence: []string{"MEMORY:handoff/project-key"}, want: []string{"MEMORY:handoff/project-key"}},
		{name: "literal existing key", evidence: []string{"handoff/project-key"}, want: []string{"handoff/project-key"}},
		{name: "legacy refs", evidence: []string{
			"git:abc123", "test:ok", "tests:pass", "log", "x", "capture:cap_123",
			"evidence", "notes", "note:progress", "file:docs/design.md", "artifact:ADR-1",
		}, want: []string{
			"git:abc123", "test:ok", "tests:pass", "log", "x", "capture:cap_123",
			"evidence", "notes", "note:progress", "file:docs/design.md", "artifact:ADR-1",
		}},
		{name: "redaction preserved", evidence: []string{"git:abc123", "access_token=evidenceSecret"}, want: []string{"git:abc123", "access_token=[REDACTED]"}},
	}
	for _, tc := range positive {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			in.Evidence = tc.evidence
			handoff, err := f.svc.RecordHandoff(ctx, f.agent, metaFor("handoff_evidence_ok"), in)
			if err != nil {
				t.Fatalf("RecordHandoff: %v", err)
			}
			if len(handoff.Evidence) != len(tc.want) {
				t.Fatalf("evidence = %#v, want %#v", handoff.Evidence, tc.want)
			}
			for i := range tc.want {
				if handoff.Evidence[i] != tc.want[i] {
					t.Fatalf("evidence[%d] = %q, want %q", i, handoff.Evidence[i], tc.want[i])
				}
			}
			rows := requireRows(t, f.s, `SELECT evidence_json FROM handoff WHERE record::id(id) = $id LIMIT 1;`,
				map[string]any{"id": handoff.ID})
			if len(rows) != 1 {
				t.Fatalf("stored handoff rows = %d, want 1", len(rows))
			}
			var stored []string
			if err := json.Unmarshal([]byte(stringValue(rows[0]["evidence_json"])), &stored); err != nil {
				t.Fatalf("stored evidence_json invalid: %v", err)
			}
			if len(stored) != len(tc.want) || stored[0] != tc.want[0] {
				t.Fatalf("stored evidence = %#v, want %#v", stored, tc.want)
			}
			if strings.Contains(stringValue(rows[0]["evidence_json"]), "evidenceSecret") {
				t.Fatalf("stored evidence leaked secret: %#v", rows[0]["evidence_json"])
			}
		})
	}
}
