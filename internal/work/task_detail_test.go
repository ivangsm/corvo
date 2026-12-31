package work

import (
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestUpdateTaskDetailFields(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	task := f.createTask(t, "Original", 1)
	title := "  Updated title  "
	description := "Line 1\r\nLine 2\tindented\n\nLine 4"
	priority := 4
	due := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339Nano)
	start := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339Nano)
	estimate := 3600
	points := 5
	tags := []string{"external-report", " needs-info ", "external-report", ""}

	updated, err := f.svc.UpdateTask(ctx, f.human, metaFor("update_task"), UpdateTaskInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID,
		Title: &title, Description: &description, Priority: &priority,
		AssigneePrincipalID: &f.agent.PrincipalID, DueAt: &due, StartDate: &start,
		TimeEstimateSeconds: &estimate, SprintPoints: &points, Tags: &tags,
	})
	if err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if updated.Title != "Updated title" || updated.Description == nil ||
		*updated.Description != "Line 1\nLine 2\tindented\n\nLine 4" {
		t.Fatalf("title/description = %q / %v", updated.Title, updated.Description)
	}
	if updated.Priority != 4 || updated.AssigneePrincipalID == nil || *updated.AssigneePrincipalID != f.agent.PrincipalID {
		t.Fatalf("priority/assignee = %d / %v", updated.Priority, updated.AssigneePrincipalID)
	}
	if updated.DueAt == nil || updated.StartDate == nil || updated.TimeEstimateSeconds != 3600 ||
		updated.SprintPoints != 5 || len(updated.Tags) != 2 || updated.Tags[0] != "external-report" || updated.Tags[1] != "needs-info" {
		t.Fatalf("detail fields = %+v", updated)
	}
	reloaded, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if reloaded.Title != "Updated title" || len(reloaded.Tags) != 2 || reloaded.SprintPoints != 5 {
		t.Fatalf("reloaded = %+v", reloaded)
	}

	// Clear nullable fields and tags with empty strings/array.
	empty := ""
	emptyTags := []string{}
	cleared, err := f.svc.UpdateTask(ctx, f.human, metaFor("clear_task"), UpdateTaskInput{
		OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID,
		Description: &empty, AssigneePrincipalID: &empty, DueAt: &empty, StartDate: &empty, Tags: &emptyTags,
	})
	if err != nil {
		t.Fatalf("clear fields: %v", err)
	}
	if cleared.Description != nil || cleared.AssigneePrincipalID != nil || cleared.DueAt != nil ||
		cleared.StartDate != nil || len(cleared.Tags) != 0 {
		t.Fatalf("fields not cleared: %+v", cleared)
	}

	// No-op update does not add audit rows.
	noopPriority := cleared.Priority
	if _, err := f.svc.UpdateTask(ctx, f.human, metaFor("noop_task"), UpdateTaskInput{
		OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Priority: &noopPriority,
	}); err != nil {
		t.Fatalf("noop update: %v", err)
	}

	badCases := []struct {
		name string
		in   UpdateTaskInput
		code apperr.Code
	}{
		{name: "blank title", in: UpdateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Title: &empty}, code: apperr.CodeInvalidArgument},
		{name: "control description", in: UpdateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Description: func() *string { s := "bad\x01desc"; return &s }()}, code: apperr.CodeInvalidArgument},
		{name: "negative estimate", in: UpdateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, TimeEstimateSeconds: func() *int { n := -1; return &n }()}, code: apperr.CodeInvalidArgument},
		{name: "negative points", in: UpdateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, SprintPoints: func() *int { n := -1; return &n }()}, code: apperr.CodeInvalidArgument},
		{name: "bad due", in: UpdateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, DueAt: func() *string { s := "not-a-time"; return &s }()}, code: apperr.CodeInvalidArgument},
		{name: "control tag", in: UpdateTaskInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Tags: &[]string{"bad\x01"}}, code: apperr.CodeInvalidArgument},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.UpdateTask(ctx, f.human, metaFor("bad_update"), tc.in)
			requireAppCode(t, err, tc.code)
		})
	}
	_, err = f.svc.UpdateTask(ctx, f.human, metaFor("bad_assignee"), UpdateTaskInput{
		OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, AssigneePrincipalID: &f.otherActor.PrincipalID,
	})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.UpdateTask(ctx, f.otherActor, metaFor("cross_org"), UpdateTaskInput{
		OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Priority: &priority,
	})
	requireAppCode(t, err, apperr.CodeForbidden)

	if n := countRows(t, f.s, "audit_event", "action = 'task.update'", nil); n != 2 {
		t.Fatalf("task.update audit rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'task.update'", nil); n != 2 {
		t.Fatalf("task.update outbox rows = %d, want 2", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestTaskCommentsActivityAndTimeEntries(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "Commented task", 0)

	c1, err := f.svc.AddTaskComment(ctx, f.human, metaFor("comment1"), f.orgID, f.wsID, f.projectID, task.ID, "  First comment\nline 2  ")
	if err != nil {
		t.Fatalf("AddTaskComment 1: %v", err)
	}
	if c1.TaskID != task.ID || c1.AuthorPrincipalID != f.human.PrincipalID || c1.Body != "First comment\nline 2" {
		t.Fatalf("comment1 = %+v", c1)
	}
	c2, err := f.svc.AddTaskComment(ctx, f.agent, metaFor("comment2"), f.orgID, f.wsID, f.projectID, task.ID, "Agent comment")
	if err != nil {
		t.Fatalf("AddTaskComment 2: %v", err)
	}
	comments, err := f.svc.ListTaskComments(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("ListTaskComments: %v", err)
	}
	if len(comments) != 2 || comments[0].ID != c1.ID || comments[1].ID != c2.ID {
		t.Fatalf("comments = %+v", comments)
	}

	// Activity includes task.create and the comment audit is excluded from activity.
	priority := 3
	if _, err := f.svc.UpdateTask(ctx, f.human, metaFor("update_activity"), UpdateTaskInput{
		OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Priority: &priority,
	}); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	activity, err := f.svc.ListTaskActivity(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("ListTaskActivity: %v", err)
	}
	if len(activity) != 2 || activity[0].Action != "task.create" || activity[1].Action != "task.update" {
		t.Fatalf("activity = %+v", activity)
	}
	if !strings.Contains(activity[1].MetadataJSON, "priority") {
		t.Fatalf("activity metadata missing priority: %s", activity[1].MetadataJSON)
	}

	// Time entries scoped to task.
	entry, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("time_detail"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID, DurationSeconds: 90, Notes: "detail work",
	})
	if err != nil {
		t.Fatalf("AddTimeEntry: %v", err)
	}
	entries, err := f.svc.ListTaskTimeEntries(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil || len(entries) != 1 || entries[0].ID != entry.ID {
		t.Fatalf("ListTaskTimeEntries = %+v err=%v", entries, err)
	}

	for _, tc := range []struct {
		name string
		body string
		code apperr.Code
	}{
		{name: "blank", body: "  ", code: apperr.CodeInvalidArgument},
		{name: "control", body: "bad\x01", code: apperr.CodeInvalidArgument},
		{name: "long", body: strings.Repeat("x", maxCommentLength+1), code: apperr.CodeInvalidArgument},
	} {
		t.Run("comment_"+tc.name, func(t *testing.T) {
			_, err := f.svc.AddTaskComment(ctx, f.human, metaFor("bad_comment"), f.orgID, f.wsID, f.projectID, task.ID, tc.body)
			requireAppCode(t, err, tc.code)
		})
	}
	if _, err := f.svc.AddTaskComment(ctx, f.otherActor, metaFor("cross"), f.orgID, f.wsID, f.projectID, task.ID, "nope"); err == nil {
		t.Fatalf("cross-org comment expected error")
	}
	if _, err := f.svc.ListTaskComments(ctx, f.human, f.orgID, f.projectID, mustID(t, "tsk")); err == nil {
		t.Fatalf("comments of unknown task expected error")
	}
}
