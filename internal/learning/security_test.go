package learning

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestLessonReviewRequiresAdminAndRejectsSelfReview(t *testing.T) {
	f := newFixture(t)
	proposed, err := f.svc.ProposeLesson(f.ctx, f.human, metaFor("sec_propose"), ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Title: "Security lesson", Rule: "Only admin reviewers", Condition: "Always",
		Evidence: []string{"cap_security"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson: %v", err)
	}
	reviewIn := ReviewLessonInput{OrgID: f.orgID, LessonID: proposed.ID, Decision: "approve", Note: "ok"}
	for _, tc := range []struct {
		name  string
		actor events.Actor
	}{
		{"agent", f.agent},
		{"member", f.member},
		{"owner proposer self", f.human},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.ReviewLesson(f.ctx, tc.actor, metaFor("sec_review_"+tc.name), reviewIn)
			requireAppCode(t, err, apperr.CodeForbidden)
		})
	}
	rows := requireRows(t, f.s, `SELECT status FROM lesson_candidate WHERE record::id(id) = $id;`, map[string]any{"id": proposed.ID})
	if len(rows) != 1 || rows[0]["status"] != "proposed" {
		t.Fatalf("failed reviews mutated lesson: %#v", rows)
	}
	approved, err := f.svc.ReviewLesson(f.ctx, f.reviewer, metaFor("sec_review_admin"), reviewIn)
	if err != nil {
		t.Fatalf("admin ReviewLesson: %v", err)
	}
	if approved.Status != "active" || approved.ReviewedBy == nil || *approved.ReviewedBy != f.reviewer.PrincipalID {
		t.Fatalf("approved lesson = %+v", approved)
	}
}

func TestMistakeTaskReferenceValidation(t *testing.T) {
	f := newFixture(t)
	base := RecordMistakeInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		RootCause: "root", Correction: "fix", RecurrenceTrigger: "trigger", Verification: "verify",
	}
	for _, tc := range []struct {
		name   string
		taskID string
	}{
		{"other project task", "tsk_other_project_target"},
		{"missing task", mustID(t, id.PrefixTask)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := countRows(t, f.s, "mistake_record", "", nil)
			in := base
			in.TaskID = tc.taskID
			_, err := f.svc.RecordMistake(f.ctx, f.human, metaFor("mst_ref_"+tc.name), in)
			requireAppCode(t, err, apperr.CodeNotFound)
			if got := countRows(t, f.s, "mistake_record", "", nil); got != before {
				t.Fatalf("failed mistake create mutated rows: %d -> %d", before, got)
			}
		})
	}
}

func TestFeedbackTargetReferenceValidation(t *testing.T) {
	f := newFixture(t)
	base := RecordFeedbackInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TargetType: "task", TargetID: "tsk_feedback_target", Outcome: "accepted", Note: "ok",
	}
	// Positive target in the same project succeeds.
	if _, err := f.svc.RecordFeedback(f.ctx, f.human, metaFor("fb_target_ok"), base); err != nil {
		t.Fatalf("valid feedback target: %v", err)
	}
	cases := []struct {
		name string
		mod  func(*RecordFeedbackInput)
		code apperr.Code
	}{
		{"other project task", func(in *RecordFeedbackInput) { in.TargetType = "task"; in.TargetID = "tsk_other_project_target" }, apperr.CodeNotFound},
		{"missing task", func(in *RecordFeedbackInput) { in.TargetType = "task"; in.TargetID = mustID(t, id.PrefixTask) }, apperr.CodeNotFound},
		{"missing memory", func(in *RecordFeedbackInput) { in.TargetType = "memory"; in.TargetID = "mem_feedback_target" }, apperr.CodeNotFound},
		{"wrong table for target type", func(in *RecordFeedbackInput) { in.TargetType = "memory"; in.TargetID = "tsk_feedback_target" }, apperr.CodeNotFound},
		{"unknown target type", func(in *RecordFeedbackInput) { in.TargetType = "bogus"; in.TargetID = "tsk_feedback_target" }, apperr.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := countRows(t, f.s, "feedback_record", "", nil)
			in := base
			tc.mod(&in)
			_, err := f.svc.RecordFeedback(f.ctx, f.human, metaFor("fb_bad_"+tc.name), in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "feedback_record", "", nil); got != before {
				t.Fatalf("failed feedback create mutated rows: %d -> %d", before, got)
			}
		})
	}
}

func TestScopedActorDeniedAtLearningServiceBoundary(t *testing.T) {
	f := newFixture(t)
	scoped := events.Actor{
		PrincipalID: f.human.PrincipalID,
		OrgID:       f.orgID,
		Kind:        f.human.Kind,
		Role:        f.human.Role,
		Scopes:      []events.TokenScope{{Type: "project", ID: "prj_other", Access: "write"}},
	}
	base := RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "manual", Kind: "finding", Summary: "s", Content: "c",
	}
	if _, err := f.svc.RecordCapture(f.ctx, scoped, metaFor("scoped_capture"), base); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("scoped RecordCapture error = %v, want forbidden", err)
	}
	if _, err := f.svc.RecordFeedback(f.ctx, scoped, metaFor("scoped_feedback"), RecordFeedbackInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TargetType: "task", TargetID: "tsk_1", Outcome: "accepted", Note: "ok",
	}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("scoped RecordFeedback error = %v, want forbidden", err)
	}
	if _, err := f.svc.RecordMistake(f.ctx, scoped, metaFor("scoped_mistake"), RecordMistakeInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		RootCause: "r", Correction: "c", RecurrenceTrigger: "t", Verification: "v",
	}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("scoped RecordMistake error = %v, want forbidden", err)
	}
	if _, err := f.svc.ProposeLesson(f.ctx, scoped, metaFor("scoped_lesson"), ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Title: "t", Rule: "r", Condition: "c", Evidence: []string{"cap_1"},
	}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("scoped ProposeLesson error = %v, want forbidden", err)
	}
}
