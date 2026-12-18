package work

import (
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestWorkRedactsFreeTextAndRequiresAdminWorkflowActor(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	// Only administrative human actors can create or update workflows.
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.agent, metaFor("wf_forbid_agent"), f.orgID, f.wsID, f.projectID, "Nope", standardDefinition()); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("agent CreateOrUpdateWorkflow error = %v, want forbidden", err)
	}
	f.createStandardWorkflow(t)

	task, err := f.svc.CreateTask(ctx, f.human, metaFor("redact_task"), CreateTaskInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
		Title:       "Deploy db_password=titlesecret",
		Description: "Use Authorization: Bearer bearerdescsecret and ghp_descsecret123",
		Priority:    2,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	for _, secret := range []string{"titlesecret", "bearerdescsecret", "ghp_descsecret123"} {
		if strings.Contains(task.Title, secret) || (task.Description != nil && strings.Contains(*task.Description, secret)) {
			t.Fatalf("task leaked secret %q: %+v", secret, task)
		}
	}
	if !strings.Contains(task.Title, "[REDACTED]") || task.Description == nil || !strings.Contains(*task.Description, "[REDACTED]") {
		t.Fatalf("task missing redaction markers: %+v", task)
	}

	entry, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("redact_time"), TimeEntryInput{
		OrgID:           f.orgID,
		WorkspaceID:     f.wsID,
		ProjectID:       f.projectID,
		DurationSeconds: 60,
		Notes:           "surreal_password=timesecret",
	})
	if err != nil {
		t.Fatalf("AddTimeEntry: %v", err)
	}
	if entry.Notes == nil || strings.Contains(*entry.Notes, "timesecret") || !strings.Contains(*entry.Notes, "[REDACTED]") {
		t.Fatalf("time entry notes = %v", entry.Notes)
	}

	claimed, err := f.svc.ClaimTask(ctx, f.human, metaFor("redact_claim"), ClaimInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
		TaskID:      task.ID,
		LeaseTTL:    time.Minute,
	})
	if err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	if claimed.LeaseID == nil {
		t.Fatalf("ClaimTask returned no lease")
	}
	handoff, err := f.svc.RecordHandoff(ctx, f.human, metaFor("redact_handoff"), HandoffInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
		TaskID:      task.ID,
		LeaseID:     *claimed.LeaseID,
		Outcome:     "ok",
		Summary:     "webhook_secret=summarysecret",
		Evidence:    []string{"access_token=evidenceSecret"},
	})
	if err != nil {
		t.Fatalf("RecordHandoff: %v", err)
	}
	if strings.Contains(handoff.Summary, "summarysecret") || !strings.Contains(handoff.Summary, "[REDACTED]") {
		t.Fatalf("handoff summary = %q", handoff.Summary)
	}
	for _, item := range handoff.Evidence {
		if strings.Contains(item, "evidenceSecret") || !strings.Contains(item, "[REDACTED]") {
			t.Fatalf("handoff evidence = %q", item)
		}
	}
	if _, err := f.svc.TransitionTask(ctx, f.human, metaFor("redact_transition"), f.orgID, f.projectID, task.ID, "doing", *claimed.LeaseID, "api_key=rationalesecret"); err != nil {
		t.Fatalf("TransitionTask: %v", err)
	}
	trRows := requireRows(t, f.s, `SELECT rationale FROM task_transition WHERE task_id = $id AND to_status = 'doing';`, map[string]any{"id": task.ID})
	if len(trRows) != 1 {
		t.Fatalf("transition rows = %#v", trRows)
	}
	if r := stringValue(trRows[0]["rationale"]); strings.Contains(r, "rationalesecret") || !strings.Contains(r, "[REDACTED]") {
		t.Fatalf("transition rationale = %q", r)
	}
}
