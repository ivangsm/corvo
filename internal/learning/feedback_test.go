package learning

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestFeedbackOutcomesValidationScopeAndRollback(t *testing.T) {
	f := newFixture(t)
	requireExec(t, f.s,
		`CREATE memory_entry SET id = 'mem_feedback_target', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			key = 'feedback-key', content = 'feedback content', digest = 'sha256:feedback', head_hash = 'head',
			revision = 1, archived = false, created_by = $human_id, updated_by = $human_id;`,
		map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": f.human.PrincipalID})
	requireExec(t, f.s,
		`CREATE lesson_candidate SET id = 'les_feedback_target', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			title = 'Feedback lesson', rule = 'rule', condition_string = 'cond', scope = 'project',
			evidence_json = '[]', status = 'proposed', proposed_by = $human_id;`,
		map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": f.human.PrincipalID})

	accepted, err := f.svc.RecordFeedback(f.ctx, f.human, metaFor("fb_accepted"), RecordFeedbackInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TargetType: "task", TargetID: "tsk_feedback_target",
		Outcome: "accepted", Note: "good work password=feedbacksecret123",
	})
	if err != nil {
		t.Fatalf("RecordFeedback accepted: %v", err)
	}
	if !id.Valid(id.PrefixFeedback, accepted.ID) {
		t.Fatalf("feedback id %q is not valid", accepted.ID)
	}
	if accepted.OrgID != f.orgID || accepted.WorkspaceID == nil || *accepted.WorkspaceID != f.wsID ||
		accepted.ProjectID == nil || *accepted.ProjectID != f.projectID {
		t.Fatalf("accepted scope = %+v", accepted)
	}
	if accepted.TargetType != "task" || accepted.TargetID != "tsk_feedback_target" ||
		accepted.ActorPrincipalID != f.human.PrincipalID || accepted.ActorKind != "human" ||
		accepted.Outcome != "accepted" {
		t.Fatalf("accepted fields = %+v", accepted)
	}
	if strings.Contains(accepted.Note, "feedbacksecret123") || !strings.Contains(accepted.Note, "[REDACTED]") {
		t.Fatalf("accepted note not redacted: %q", accepted.Note)
	}
	requireTimestamp(t, accepted.CreatedAt, "feedback.created_at")

	rejected, err := f.svc.RecordFeedback(f.ctx, f.agent, metaFor("fb_rejected"), RecordFeedbackInput{
		OrgID: f.orgID, WorkspaceID: f.wsID,
		TargetType: "memory", TargetID: "mem_feedback_target",
		Outcome: "rejected", Note: "rejected <private>hidden feedback</private>",
	})
	if err != nil {
		t.Fatalf("RecordFeedback rejected: %v", err)
	}
	if rejected.ProjectID != nil || rejected.WorkspaceID == nil || *rejected.WorkspaceID != f.wsID {
		t.Fatalf("rejected scope = %+v", rejected)
	}
	if rejected.ActorPrincipalID != f.agent.PrincipalID || rejected.ActorKind != "agent" ||
		rejected.Outcome != "rejected" || strings.Contains(rejected.Note, "hidden feedback") {
		t.Fatalf("rejected fields = %+v", rejected)
	}

	corrected, err := f.svc.RecordFeedback(f.ctx, f.human, metaFor("fb_corrected"), RecordFeedbackInput{
		OrgID: f.orgID, TargetType: "lesson", TargetID: "les_feedback_target",
		Outcome: "corrected", Note: "   ",
	})
	if err != nil {
		t.Fatalf("RecordFeedback corrected: %v", err)
	}
	if corrected.WorkspaceID != nil || corrected.ProjectID != nil || corrected.Note != "" || corrected.Outcome != "corrected" {
		t.Fatalf("corrected org-level fields = %+v", corrected)
	}

	if n := countRows(t, f.s, "feedback_record", "", nil); n != 3 {
		t.Fatalf("feedback_record rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'feedback.record'", nil); n != 3 {
		t.Fatalf("feedback audit rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'feedback.recorded'", nil); n != 3 {
		t.Fatalf("feedback outbox rows = %d, want 3", n)
	}
	stored := requireRows(t, f.s,
		`SELECT note, actor_principal_id, actor_kind, outcome FROM feedback_record WHERE record::id(id) = $id LIMIT 1;`,
		map[string]any{"id": accepted.ID})
	if len(stored) != 1 || stored[0]["note"] != accepted.Note || strings.Contains(stringValue(stored[0]["note"]), "feedbacksecret123") ||
		stored[0]["actor_principal_id"] != f.human.PrincipalID || stored[0]["actor_kind"] != "human" || stored[0]["outcome"] != "accepted" {
		t.Fatalf("stored feedback row = %#v", stored)
	}
	assertAuditAndOutboxClean(t, f.s, []string{"feedbacksecret123", "hidden feedback"})
	for _, chain := range []string{"project:" + f.projectID, "workspace:" + f.wsID, "org:" + f.orgID} {
		if err := events.VerifyChain(f.ctx, f.s, chain); err != nil {
			t.Fatalf("VerifyChain(%s): %v", chain, err)
		}
	}

	base := RecordFeedbackInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TargetType: "task", TargetID: "tsk_validation", Outcome: "accepted", Note: "ok",
	}
	cases := []struct {
		name  string
		actor events.Actor
		meta  events.Meta
		in    RecordFeedbackInput
		code  apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("fb_v_org"), in: func() RecordFeedbackInput { in := base; in.OrgID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("fb_v_actor"), in: base, code: apperr.CodeForbidden},
		{name: "blank target type", actor: f.human, meta: metaFor("fb_v_tt"), in: func() RecordFeedbackInput { in := base; in.TargetType = " "; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank target id", actor: f.human, meta: metaFor("fb_v_tid"), in: func() RecordFeedbackInput { in := base; in.TargetID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank outcome", actor: f.human, meta: metaFor("fb_v_out"), in: func() RecordFeedbackInput { in := base; in.Outcome = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "invalid outcome", actor: f.human, meta: metaFor("fb_v_out2"), in: func() RecordFeedbackInput { in := base; in.Outcome = "maybe"; return in }(), code: apperr.CodeInvalidArgument},
		{name: "long note", actor: f.human, meta: metaFor("fb_v_note"), in: func() RecordFeedbackInput {
			in := base
			in.Note = strings.Repeat("n", maxFeedbackNoteLength+1)
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "cross-org project", actor: f.human, meta: metaFor("fb_v_proj"), in: func() RecordFeedbackInput { in := base; in.ProjectID = f.otherProj; return in }(), code: apperr.CodeNotFound},
		{name: "cross-org workspace", actor: f.human, meta: metaFor("fb_v_ws"), in: func() RecordFeedbackInput { in := base; in.WorkspaceID = f.otherWSID; return in }(), code: apperr.CodeNotFound},
		{name: "workspace project mismatch", actor: f.human, meta: metaFor("fb_v_mismatch"), in: func() RecordFeedbackInput {
			in := base
			in.WorkspaceID = f.ws2ID
			return in
		}(), code: apperr.CodeNotFound},
		{name: "rollback on audit validation failure", actor: f.human, meta: events.Meta{}, in: func() RecordFeedbackInput {
			in := base
			in.TargetID = "tsk_rollback"
			return in
		}(), code: apperr.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeFeedback := countRows(t, f.s, "feedback_record", "", nil)
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.RecordFeedback(f.ctx, tc.actor, tc.meta, tc.in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "feedback_record", "", nil); got != beforeFeedback {
				t.Fatalf("feedback_record rows = %d, want unchanged %d", got, beforeFeedback)
			}
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if n := countRows(t, f.s, "feedback_record", "target_id = 'tsk_rollback'", nil); n != 0 {
		t.Fatalf("failed transaction left feedback row: %d", n)
	}
}
