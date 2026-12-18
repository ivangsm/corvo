package work

import (
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestManualTimeEntriesAndValidation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "timed task", 0)

	before := time.Now().UTC()
	entry, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("manual_1"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: "", ProjectID: f.projectID,
		DurationSeconds: 3600,
	})
	if err != nil {
		t.Fatalf("AddTimeEntry human: %v", err)
	}
	after := time.Now().UTC()
	if !id.Valid(id.PrefixTimeEntry, entry.ID) {
		t.Fatalf("time entry ID = %q, want valid tim id", entry.ID)
	}
	if entry.OrgID != f.orgID || entry.WorkspaceID != f.wsID || entry.ProjectID != f.projectID ||
		entry.TaskID != nil || entry.Notes != nil {
		t.Fatalf("manual entry scope/optionals mismatch: %+v", entry)
	}
	if entry.ActorPrincipalID != f.human.PrincipalID || entry.ActorKind != "human" || entry.Source != "manual" {
		t.Fatalf("manual entry provenance mismatch: %+v", entry)
	}
	if entry.EndedAt == nil {
		t.Fatalf("manual entry ended_at is nil")
	}
	started := requireTimestamp(t, entry.StartedAt, "manual started_at")
	ended := requireOptionalTimestamp(t, entry.EndedAt, "manual ended_at")
	if !ended.Equal(started) {
		t.Fatalf("manual implicit ended_at %s != started_at %s, want both now", ended, started)
	}
	if started.Before(before.Add(-2*time.Second)) || ended.After(after.Add(2*time.Second)) {
		t.Fatalf("manual implicit times outside call window: %s .. %s (call %s .. %s)", started, ended, before, after)
	}
	if entry.DurationSeconds != 3600 {
		t.Fatalf("manual duration = %d, want 3600", entry.DurationSeconds)
	}
	requireTimestamp(t, entry.CreatedAt, "manual created_at")
	requireTimestamp(t, entry.UpdatedAt, "manual updated_at")

	explicitStart := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	agentEntry, err := f.svc.AddTimeEntry(ctx, f.agent, metaFor("manual_2"), TimeEntryInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TaskID: task.ID, DurationSeconds: 90, StartedAt: &explicitStart, Notes: "  pairing  ",
	})
	if err != nil {
		t.Fatalf("AddTimeEntry agent: %v", err)
	}
	if agentEntry.TaskID == nil || *agentEntry.TaskID != task.ID || agentEntry.ActorKind != "agent" ||
		agentEntry.ActorPrincipalID != f.agent.PrincipalID || agentEntry.Source != "manual" ||
		agentEntry.Notes == nil || *agentEntry.Notes != "pairing" || agentEntry.DurationSeconds != 90 {
		t.Fatalf("agent manual entry mismatch: %+v", agentEntry)
	}
	if gotStart := requireTimestamp(t, agentEntry.StartedAt, "agent started_at"); !gotStart.Equal(explicitStart) {
		t.Fatalf("agent started_at = %s, want %s", gotStart, explicitStart)
	}
	agentEnded := requireOptionalTimestamp(t, agentEntry.EndedAt, "agent ended_at")
	if !agentEnded.Equal(explicitStart.Add(90 * time.Second)) {
		t.Fatalf("agent ended_at = %s, want %s", agentEnded, explicitStart.Add(90*time.Second))
	}

	// Other project fixture for cross-project task reference.
	if _, err := f.svc.CreateOrUpdateWorkflow(ctx, f.otherActor, metaFor("other_wf"), f.otherOrgID, f.otherWSID, f.otherProj, "Other", standardDefinition()); err != nil {
		t.Fatalf("create other workflow: %v", err)
	}
	otherTask, err := f.svc.CreateTask(ctx, f.otherActor, metaFor("other_task"), CreateTaskInput{OrgID: f.otherOrgID, WorkspaceID: f.otherWSID, ProjectID: f.otherProj, Title: "Other task"})
	if err != nil {
		t.Fatalf("create other task: %v", err)
	}

	invalidCases := []struct {
		name string
		in   TimeEntryInput
		code apperr.Code
	}{
		{name: "zero duration", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 0}, code: apperr.CodeInvalidArgument},
		{name: "negative duration", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: -5}, code: apperr.CodeInvalidArgument},
		{name: "huge duration", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: maxTimeEntryDurationSeconds + 1}, code: apperr.CodeInvalidArgument},
		{name: "control notes", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 5, Notes: "bad\x00notes"}, code: apperr.CodeInvalidArgument},
		{name: "long notes", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 5, Notes: strings.Repeat("n", maxNotesLength+1)}, code: apperr.CodeInvalidArgument},
		{name: "unknown task", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 5, TaskID: mustID(t, id.PrefixTask)}, code: apperr.CodeNotFound},
		{name: "cross-project task", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 5, TaskID: otherTask.ID}, code: apperr.CodeNotFound},
		{name: "workspace mismatch", in: TimeEntryInput{OrgID: f.orgID, WorkspaceID: f.otherWSID, ProjectID: f.projectID, DurationSeconds: 5}, code: apperr.CodeNotFound},
		{name: "unknown project", in: TimeEntryInput{OrgID: f.orgID, ProjectID: mustID(t, id.PrefixProject), DurationSeconds: 5}, code: apperr.CodeNotFound},
		{name: "cross-org project", in: TimeEntryInput{OrgID: f.orgID, ProjectID: f.otherProj, DurationSeconds: 5}, code: apperr.CodeNotFound},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.AddTimeEntry(ctx, f.human, metaFor("bad_manual"), tc.in)
			requireAppCode(t, err, tc.code)
		})
	}
	_, err = f.svc.AddTimeEntry(ctx, f.otherActor, metaFor("other_org"), TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 5})
	requireAppCode(t, err, apperr.CodeForbidden)

	// Audit failure rolls back the entry row.
	_, err = f.svc.AddTimeEntry(ctx, f.human, events.Meta{}, TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 30})
	requireAppCode(t, err, apperr.CodeInvalidArgument)

	if n := countRows(t, f.s, "time_entry", "", nil); n != 2 {
		t.Fatalf("time_entry rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'time.entry.add'", nil); n != 2 {
		t.Fatalf("audit time.entry.add rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'time.entry.add'", nil); n != 2 {
		t.Fatalf("outbox time.entry.add rows = %d, want 2", n)
	}
	rows := requireRows(t, f.s, `SELECT actor_kind, source, duration_seconds, task_id, notes FROM time_entry WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": entry.ID})
	if len(rows) != 1 || rows[0]["actor_kind"] != "human" || rows[0]["source"] != "manual" || rows[0]["task_id"] != nil || rows[0]["notes"] != nil {
		t.Fatalf("stored manual entry mismatch: %#v", rows)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestTimerStartStopAndValidation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)
	task := f.createTask(t, "timer task", 0)

	timer, err := f.svc.StartTimer(ctx, f.human, metaFor("timer_start_1"), TimerInput{
		OrgID: f.orgID, WorkspaceID: "", ProjectID: f.projectID, TaskID: task.ID, Notes: "  focus  ",
	})
	if err != nil {
		t.Fatalf("StartTimer human: %v", err)
	}
	if !id.Valid(id.PrefixTimeEntry, timer.ID) {
		t.Fatalf("timer ID = %q, want valid tim id", timer.ID)
	}
	if timer.OrgID != f.orgID || timer.WorkspaceID != f.wsID || timer.ProjectID != f.projectID ||
		timer.TaskID == nil || *timer.TaskID != task.ID || timer.ActorPrincipalID != f.human.PrincipalID ||
		timer.ActorKind != "human" || timer.Source != "timer" || timer.EndedAt != nil ||
		timer.DurationSeconds != 0 || timer.Notes == nil || *timer.Notes != "focus" {
		t.Fatalf("timer start mismatch: %+v", timer)
	}
	timerStart := requireTimestamp(t, timer.StartedAt, "timer started_at")
	requireTimestamp(t, timer.CreatedAt, "timer created_at")
	requireTimestamp(t, timer.UpdatedAt, "timer updated_at")

	// Duplicate active timer for same actor/project rejected.
	_, err = f.svc.StartTimer(ctx, f.human, metaFor("timer_dup"), TimerInput{OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, TaskID: task.ID})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "time_entry", "", nil); n != 1 {
		t.Fatalf("time_entry rows after duplicate timer = %d, want 1", n)
	}

	agentTimer, err := f.svc.StartTimer(ctx, f.agent, metaFor("timer_start_agent"), TimerInput{OrgID: f.orgID, ProjectID: f.projectID})
	if err != nil {
		t.Fatalf("StartTimer agent: %v", err)
	}
	if agentTimer.ActorKind != "agent" || agentTimer.TaskID != nil || agentTimer.Notes != nil || agentTimer.Source != "timer" {
		t.Fatalf("agent timer mismatch: %+v", agentTimer)
	}

	// Invalid timer starts leave no rows.
	_, err = f.svc.StartTimer(ctx, f.agent, metaFor("timer_bad_task"), TimerInput{OrgID: f.orgID, ProjectID: f.projectID, TaskID: mustID(t, id.PrefixTask)})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.StartTimer(ctx, f.agent, metaFor("timer_bad_ws"), TimerInput{OrgID: f.orgID, WorkspaceID: f.otherWSID, ProjectID: f.projectID})
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.StartTimer(ctx, f.agent, metaFor("timer_bad_notes"), TimerInput{OrgID: f.orgID, ProjectID: f.projectID, Notes: "bad\x07"})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	_, err = f.svc.StartTimer(ctx, f.otherActor, metaFor("timer_other_org"), TimerInput{OrgID: f.orgID, ProjectID: f.projectID})
	requireAppCode(t, err, apperr.CodeForbidden)
	// Audit failure rolls back timer row (agent already has active timer so use another project? release via check with new fixture actor? Instead test with human after stop below).
	if n := countRows(t, f.s, "time_entry", "", nil); n != 2 {
		t.Fatalf("time_entry rows after invalid timer starts = %d, want 2", n)
	}

	// Ownership and state checks for StopTimer.
	_, err = f.svc.StopTimer(ctx, f.human, metaFor("stop_foreign"), f.orgID, f.projectID, agentTimer.ID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.StopTimer(ctx, f.agent, metaFor("stop_foreign2"), f.orgID, f.projectID, timer.ID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.StopTimer(ctx, f.human, metaFor("stop_unknown"), f.orgID, f.projectID, mustID(t, id.PrefixTimeEntry))
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.StopTimer(ctx, f.human, metaFor("stop_blank"), f.orgID, f.projectID, "  ")
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	_, err = f.svc.StopTimer(ctx, f.otherActor, metaFor("stop_cross_org"), f.orgID, f.projectID, timer.ID)
	requireAppCode(t, err, apperr.CodeForbidden)

	time.Sleep(30 * time.Millisecond)
	stopped, err := f.svc.StopTimer(ctx, f.human, metaFor("timer_stop_1"), f.orgID, f.projectID, timer.ID)
	if err != nil {
		t.Fatalf("StopTimer human: %v", err)
	}
	if stopped.EndedAt == nil {
		t.Fatalf("stopped timer ended_at is nil")
	}
	stoppedEnd := requireTimestamp(t, *stopped.EndedAt, "stopped ended_at")
	if stoppedEnd.Before(timerStart) {
		t.Fatalf("stopped timer ended_at %s before started_at %s", stoppedEnd, timerStart)
	}
	if stopped.DurationSeconds < 1 {
		t.Fatalf("stopped timer duration = %d, want >= 1", stopped.DurationSeconds)
	}
	if stopped.Source != "timer" || stopped.ActorPrincipalID != f.human.PrincipalID || stopped.TaskID == nil || *stopped.TaskID != task.ID {
		t.Fatalf("stopped timer fields mismatch: %+v", stopped)
	}
	requireTimestamp(t, stopped.UpdatedAt, "stopped updated_at")

	// Stopping again conflicts and writes nothing.
	auditStopsBefore := countRows(t, f.s, "audit_event", "action = 'time.timer.stop'", nil)
	_, err = f.svc.StopTimer(ctx, f.human, metaFor("timer_stop_again"), f.orgID, f.projectID, timer.ID)
	requireAppCode(t, err, apperr.CodeConflict)
	if got := countRows(t, f.s, "audit_event", "action = 'time.timer.stop'", nil); got != auditStopsBefore {
		t.Fatalf("failed StopTimer wrote audit rows: %d -> %d", auditStopsBefore, got)
	}

	// Manual entry cannot be stopped as a timer.
	manual, err := f.svc.AddTimeEntry(ctx, f.agent, metaFor("manual_for_stop"), TimeEntryInput{OrgID: f.orgID, ProjectID: f.projectID, DurationSeconds: 10})
	if err != nil {
		t.Fatalf("AddTimeEntry manual: %v", err)
	}
	_, err = f.svc.StopTimer(ctx, f.agent, metaFor("stop_manual"), f.orgID, f.projectID, manual.ID)
	requireAppCode(t, err, apperr.CodeConflict)

	// Agent stops own timer; immediate stop still records >= 1 second.
	agentStopped, err := f.svc.StopTimer(ctx, f.agent, metaFor("timer_stop_agent"), f.orgID, f.projectID, agentTimer.ID)
	if err != nil {
		t.Fatalf("StopTimer agent: %v", err)
	}
	if agentStopped.EndedAt == nil || agentStopped.DurationSeconds < 1 || agentStopped.TaskID != nil {
		t.Fatalf("agent stopped timer mismatch: %+v", agentStopped)
	}

	// After stopping, human may start a new timer; audit failure rolls it back.
	_, err = f.svc.StartTimer(ctx, f.human, events.Meta{}, TimerInput{OrgID: f.orgID, ProjectID: f.projectID})
	requireAppCode(t, err, apperr.CodeInvalidArgument)
	if n := countRows(t, f.s, "time_entry", "actor_principal_id = $id AND ended_at = NONE", map[string]any{"id": f.human.PrincipalID}); n != 0 {
		t.Fatalf("active human timers after audit rollback = %d, want 0", n)
	}
	timer2, err := f.svc.StartTimer(ctx, f.human, metaFor("timer_start_2"), TimerInput{OrgID: f.orgID, ProjectID: f.projectID})
	if err != nil {
		t.Fatalf("StartTimer human second: %v", err)
	}
	if timer2.ID == timer.ID {
		t.Fatalf("second timer reused ID")
	}
	if _, err := f.svc.StopTimer(ctx, f.human, metaFor("timer_stop_2"), f.orgID, f.projectID, timer2.ID); err != nil {
		t.Fatalf("StopTimer human second: %v", err)
	}

	if n := countRows(t, f.s, "time_entry", "", nil); n != 4 {
		t.Fatalf("total time_entry rows = %d, want 4", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'time.timer.start'", nil); n != 3 {
		t.Fatalf("audit time.timer.start rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'time.timer.stop'", nil); n != 3 {
		t.Fatalf("audit time.timer.stop rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'time.timer.start'", nil); n != 3 {
		t.Fatalf("outbox time.timer.start rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'time.timer.stop'", nil); n != 3 {
		t.Fatalf("outbox time.timer.stop rows = %d, want 3", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
