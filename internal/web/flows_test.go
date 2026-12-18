package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auditview"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/work"
)

func TestPanelCriticalFlowEndToEnd(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOnly("Flow Org")
	c := newClient(env)
	c.mustLogin(fx.Token)

	// Settings: create workspace and project through the panel forms.
	rec := c.get("/panel/settings")
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "Create workspace")
	assertContains(t, rec, "Create project")

	rec = c.post("/panel/workspaces", url.Values{"name": {"Flow WS"}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow := c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Workspace created.")
	assertContains(t, follow, "Flow WS")
	workspaces, err := env.identity.ListWorkspaces(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if len(workspaces) != 1 || workspaces[0].Name != "Flow WS" {
		t.Fatalf("workspaces after panel create = %+v", workspaces)
	}
	ws := workspaces[0]

	rec = c.get("/panel/settings")
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, `value="`+ws.ID+`"`)

	rec = c.post("/panel/projects", url.Values{
		"workspace_id": {ws.ID},
		"name":         {"Flow Project"},
		"description":  {"Panel-created project"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	projects, err := env.identity.ListProjects(env.ctx, fx.Actor, fx.Org.ID, "")
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(projects) != 1 || projects[0].Name != "Flow Project" || projects[0].WorkspaceID != ws.ID {
		t.Fatalf("projects after panel create = %+v", projects)
	}
	project := projects[0]
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, project.ID) {
		t.Fatalf("project create Location = %q, want project id %s", loc, project.ID)
	}
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Project created.")
	assertContains(t, follow, "Flow Project")
	assertContains(t, follow, "Panel-created project")

	fx.Workspace = ws
	fx.Project = project

	// Board shows a clear message for a project without a workflow.
	rec = c.get("/panel/board?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "No workflow configured")

	workflow := env.createWorkflow(fx)
	rec = c.get("/panel/board?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "Flow Project")
	assertContains(t, rec, workflow.Name)
	assertContains(t, rec, "todo")
	assertContains(t, rec, "doing")
	assertContains(t, rec, "done")

	// Create a task from the board form.
	rec = c.post("/panel/tasks/create", url.Values{
		"project_id":  {project.ID},
		"title":       {"Panel Task"},
		"priority":    {"3"},
		"description": {"created via panel"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Task created.")
	assertContains(t, follow, "Panel Task")
	assertContains(t, follow, "priority 3")
	tasks, err := env.work.ListTasks(env.ctx, fx.Actor, fx.Org.ID, project.ID, work.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Title != "Panel Task" || tasks[0].Priority != 3 || tasks[0].Status != "todo" {
		t.Fatalf("tasks after panel create = %+v", tasks)
	}
	task := tasks[0]

	auditPage, err := env.audit.ListProjectAuditEvents(env.ctx, fx.Actor, project.ID, 0, 200)
	if err != nil {
		t.Fatalf("ListProjectAuditEvents after task create: %v", err)
	}
	if !auditHasAction(auditPage.Events, "task.create") {
		t.Fatalf("audit chain missing task.create: %+v", auditPage.Events)
	}
	outboxEvents, err := env.audit.ListOutboxEvents(env.ctx, fx.Actor, project.ID, 200)
	if err != nil {
		t.Fatalf("ListOutboxEvents after task create: %v", err)
	}
	if !outboxHasEvent(outboxEvents, "task.create") {
		t.Fatalf("outbox missing task.create: %+v", outboxEvents)
	}

	// Task detail + claim + renew.
	rec = c.get("/panel/tasks/" + url.QueryEscape(task.ID) + "?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "Panel Task")
	assertContains(t, rec, "created via panel")
	assertContains(t, rec, "No lease on this task.")

	rec = c.post("/panel/tasks/"+task.ID+"/claim", url.Values{
		"project_id":        {project.ID},
		"lease_ttl_seconds": {"90"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Task claimed.")
	claimed, err := env.work.GetTask(env.ctx, fx.Actor, fx.Org.ID, project.ID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after claim: %v", err)
	}
	if claimed.LeaseID == nil || *claimed.LeaseID == "" {
		t.Fatalf("claimed task missing lease: %+v", claimed)
	}
	leaseID := *claimed.LeaseID
	assertContains(t, follow, leaseID)

	rec = c.post("/panel/tasks/"+task.ID+"/lease/renew", url.Values{
		"project_id":  {project.ID},
		"lease_id":    {leaseID},
		"ttl_seconds": {"120"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Lease renewed.")

	// Transition with lease fencing.
	rec = c.post("/panel/tasks/"+task.ID+"/transition", url.Values{
		"project_id": {project.ID},
		"to_status":  {"doing"},
		"lease_id":   {leaseID},
		"rationale":  {"starting work"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Task transitioned to doing.")
	transitioned, err := env.work.GetTask(env.ctx, fx.Actor, fx.Org.ID, project.ID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after transition: %v", err)
	}
	if transitioned.Status != "doing" || transitioned.LeaseID == nil || *transitioned.LeaseID != leaseID {
		t.Fatalf("transitioned task = %+v", transitioned)
	}

	// Non-completing handoff (evidence lines parsed into array).
	rec = c.post("/panel/tasks/"+task.ID+"/handoff", url.Values{
		"project_id": {project.ID},
		"lease_id":   {leaseID},
		"outcome":    {"progress"},
		"summary":    {"halfway there"},
		"evidence":   {"tests pass\n\nlog line"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Handoff recorded.")
	afterHandoff, err := env.work.GetTask(env.ctx, fx.Actor, fx.Org.ID, project.ID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after handoff: %v", err)
	}
	if afterHandoff.Status != "doing" || afterHandoff.LeaseID == nil || *afterHandoff.LeaseID != leaseID {
		t.Fatalf("task after non-completing handoff = %+v", afterHandoff)
	}
	auditPage, err = env.audit.ListProjectAuditEvents(env.ctx, fx.Actor, project.ID, 0, 200)
	if err != nil {
		t.Fatalf("ListProjectAuditEvents after handoff: %v", err)
	}
	foundEvidenceCount := false
	for _, ev := range auditPage.Events {
		if ev.Action == "handoff.record" && strings.Contains(ev.MetadataJSON, `"evidence_count":2`) && strings.Contains(ev.MetadataJSON, `"complete":false`) {
			foundEvidenceCount = true
		}
	}
	if !foundEvidenceCount {
		t.Fatalf("handoff.record audit metadata did not record 2 evidence lines")
	}

	// Completing handoff transitions to done and clears the lease.
	rec = c.post("/panel/tasks/"+task.ID+"/handoff", url.Values{
		"project_id": {project.ID},
		"lease_id":   {leaseID},
		"outcome":    {"done"},
		"summary":    {"all complete"},
		"evidence":   {"verified"},
		"complete":   {"1"},
		"to_status":  {"done"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Handoff recorded and task transitioned.")
	completed, err := env.work.GetTask(env.ctx, fx.Actor, fx.Org.ID, project.ID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after completing handoff: %v", err)
	}
	if completed.Status != "done" || completed.LeaseID != nil {
		t.Fatalf("completed task = %+v", completed)
	}

	// Service errors are visible flashes, not crashes (stale lease).
	rec = c.post("/panel/tasks/"+task.ID+"/lease/renew", url.Values{
		"project_id":  {project.ID},
		"lease_id":    {leaseID},
		"ttl_seconds": {"60"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "lease lost")

	// Time entry.
	rec = c.post("/panel/tasks/"+task.ID+"/time-entry", url.Values{
		"project_id":       {project.ID},
		"duration_seconds": {"90"},
		"notes":            {"manual work"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Time entry added.")

	// Timer start exposes the entry ID in the flash; stop uses it.
	rec = c.post("/panel/tasks/"+task.ID+"/timer/start", url.Values{
		"project_id": {project.ID},
		"notes":      {"live timer"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Timer started. Entry ID:")
	entryMatch := regexp.MustCompile(`Entry ID: (tim_[0-9a-f]+)`).FindStringSubmatch(follow.Body.String())
	if len(entryMatch) != 2 {
		t.Fatalf("could not extract timer entry id from flash")
	}
	rec = c.post("/panel/tasks/"+task.ID+"/timer/stop", url.Values{
		"project_id": {project.ID},
		"entry_id":   {entryMatch[1]},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Timer stopped.")

	stats, err := env.work.ProjectStats(env.ctx, fx.Actor, fx.Org.ID, project.ID)
	if err != nil {
		t.Fatalf("ProjectStats: %v", err)
	}
	if stats.TasksTotal != 1 || stats.HandoffsTotal != 2 || stats.TransitionsTotal != 2 || stats.TrackedSecondsHuman < 91 {
		t.Fatalf("project stats = %+v", stats)
	}

	// Memory create via service, then list/view/index/search/archive/restore via panel.
	mem := env.storeMemory(fx, "panel-key", "deploy on monday\nuse checklist")
	rec = c.get("/panel/memory?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "panel-key")

	rec = c.get("/panel/memory/view?project_id=" + url.QueryEscape(project.ID) + "&key=panel-key")
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "deploy on monday")
	assertContains(t, rec, mem.Memory.HeadHash)
	assertContains(t, rec, "Revision history")

	rec = c.post("/panel/memory/index", url.Values{"project_id": {project.ID}, "key": {"panel-key"}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Memory indexed.")

	rec = c.get("/panel/memory?project_id=" + url.QueryEscape(project.ID) + "&q=deploy")
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "panel-key")
	assertContains(t, rec, "score ")

	rec = c.post("/panel/memory/archive", url.Values{"project_id": {project.ID}, "key": {"panel-key"}, "reason": {"obsolete"}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Memory archived.")
	assertContains(t, follow, "Restore memory")
	archived, err := env.memory.Get(env.ctx, fx.Actor, fx.Org.ID, project.ID, "panel-key")
	if err != nil || !archived.Archived {
		t.Fatalf("memory after archive = %+v err=%v", archived, err)
	}

	rec = c.post("/panel/memory/restore", url.Values{"project_id": {project.ID}, "key": {"panel-key"}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Memory restored.")
	restored, err := env.memory.Get(env.ctx, fx.Actor, fx.Org.ID, project.ID, "panel-key")
	if err != nil || restored.Archived {
		t.Fatalf("memory after restore = %+v err=%v", restored, err)
	}

	// Conflict open by another principal then resolve via panel as owner.
	conflictProposer := env.createAgent(fx, "Conflict Proposer")
	conflict := env.openConflict(fx, conflictProposer, "instruction")
	rec = c.get("/panel?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, conflict.ID)
	assertContains(t, rec, "Tasks total")

	rec = c.get("/panel/queues?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, conflict.ID)
	assertContains(t, rec, "/panel/conflicts/"+conflict.ID+"/resolve")

	rec = c.post("/panel/conflicts/"+conflict.ID+"/resolve", url.Values{
		"project_id": {project.ID},
		"state":      {"resolved_by_user"},
		"reason":     {"human picked the instruction"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Conflict resolved.")
	pending, err := env.governance.ListPendingConflicts(env.ctx, fx.Actor, fx.Org.ID, project.ID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending conflicts after resolve = %+v err=%v", pending, err)
	}

	// Confirmation queues: self-approval denied visibly; agent-requested approved.
	agent := env.createAgent(fx, "Worker Agent")
	turboAgent := env.createTurboAgent(fx, "Turbo Agent")
	agentConfirmation := env.requestAction(fx, agent, "file.delete", "interactive")
	selfConfirmation := env.requestAction(fx, fx.Owner, "db.drop", "interactive")
	reviewConfirmation := env.requestAction(fx, turboAgent, "cache.purge", "turbo")

	rec = c.get("/panel/queues?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, agentConfirmation.ID)
	assertContains(t, rec, selfConfirmation.ID)
	assertContains(t, rec, reviewConfirmation.ID)
	assertContains(t, rec, "file.delete")
	assertContains(t, rec, "pending_review")

	rec = c.post("/panel/confirmations/"+selfConfirmation.ID+"/decide", url.Values{
		"project_id": {project.ID},
		"decision":   {"approve"},
		"reason":     {"self approval"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "requester cannot decide their own confirmation")
	awaiting, err := env.governance.ListAwaitingConfirmations(env.ctx, fx.Actor, fx.Org.ID, project.ID)
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations after self approval attempt: %v", err)
	}
	if !awaitingHasID(awaiting, selfConfirmation.ID) {
		t.Fatalf("self-confirmation was decided despite self-approval denial")
	}

	rec = c.post("/panel/confirmations/"+agentConfirmation.ID+"/decide", url.Values{
		"project_id": {project.ID},
		"decision":   {"approve"},
		"reason":     {"approved by owner"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Confirmation approved.")
	awaiting, err = env.governance.ListAwaitingConfirmations(env.ctx, fx.Actor, fx.Org.ID, project.ID)
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations after approval: %v", err)
	}
	if awaitingHasID(awaiting, agentConfirmation.ID) || !awaitingHasID(awaiting, selfConfirmation.ID) {
		t.Fatalf("awaiting confirmations after approval = %+v", awaiting)
	}

	rec = c.post("/panel/confirmations/"+reviewConfirmation.ID+"/review", url.Values{
		"project_id": {project.ID},
		"notes":      {"looks fine"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Recorded action marked reviewed.")
	reviewQueue, err := env.governance.ListReviewQueue(env.ctx, fx.Actor, fx.Org.ID, project.ID)
	if err != nil || len(reviewQueue) != 0 {
		t.Fatalf("review queue after review = %+v err=%v", reviewQueue, err)
	}

	// Lesson propose via service, approve then retire via panel.
	proposer := env.createAgent(fx, "Lesson Proposer")
	lesson := env.proposeLessonAs(fx, proposer, "Always run tests")
	rec = c.get("/panel/queues?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, lesson.ID)
	assertContains(t, rec, "Always run tests")

	rec = c.post("/panel/lessons/"+lesson.ID+"/review", url.Values{
		"project_id": {project.ID},
		"decision":   {"approve"},
		"note":       {"good lesson"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Lesson approved.")
	proposed, err := env.learning.ListProposedLessons(env.ctx, fx.Actor, fx.Org.ID, project.ID)
	if err != nil || len(proposed) != 0 {
		t.Fatalf("proposed lessons after approve = %+v err=%v", proposed, err)
	}
	active, err := env.learning.ListActiveLessons(env.ctx, fx.Actor, fx.Org.ID, ws.ID, project.ID)
	if err != nil || !lessonsHaveID(active, lesson.ID) {
		t.Fatalf("active lessons after approve = %+v err=%v", active, err)
	}

	rec = c.get("/panel/queues?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, lesson.ID)
	assertContains(t, rec, "/panel/lessons/"+lesson.ID+"/retire")

	rec = c.post("/panel/lessons/"+lesson.ID+"/retire", url.Values{
		"project_id": {project.ID},
		"note":       {"no longer needed"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Lesson retired.")
	active, err = env.learning.ListActiveLessons(env.ctx, fx.Actor, fx.Org.ID, ws.ID, project.ID)
	if err != nil || len(active) != 0 {
		t.Fatalf("active lessons after retire = %+v err=%v", active, err)
	}

	// Audit page lists events and verifies the intact chain.
	rec = c.get("/panel/audit?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "project:"+project.ID)
	assertContains(t, rec, "task.create")
	assertContains(t, rec, "conflict.resolve")
	assertContains(t, rec, "confirmation.decide")
	assertContains(t, rec, "confirmation.review")
	assertContains(t, rec, "lesson.retire")
	assertContains(t, rec, "Verify chain")

	rec = c.get("/panel/audit?project_id=" + url.QueryEscape(project.ID) + "&after_seq=abc")
	assertStatus(t, rec, http.StatusBadRequest)
	rec = c.get("/panel/audit?project_id=" + url.QueryEscape(project.ID) + "&after_seq=1")
	assertStatus(t, rec, http.StatusOK)

	rec = c.post("/panel/audit/verify", url.Values{"project_id": {project.ID}})
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/panel/audit?project_id="+url.QueryEscape(project.ID) {
		t.Fatalf("audit verify Location = %q", loc)
	}
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Audit chain verified: true")

	// Outbox page shows project outbox events for the flow actions.
	rec = c.get("/panel/outbox?project_id=" + url.QueryEscape(project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "project.created")
	assertContains(t, rec, "task.create")
	assertContains(t, rec, "conflict.resolved")
	assertContains(t, rec, "confirmation.reviewed")
	assertContains(t, rec, "lesson.retired")

	// Tampering with the chain is detected by the panel verify action.
	if err := env.store.Exec(env.ctx, `UPDATE audit_event SET action = 'tampered' WHERE org_id = $org_id AND project_id = $project_id AND chain_seq = 1;`,
		map[string]any{"org_id": fx.Org.ID, "project_id": project.ID}); err != nil {
		t.Fatalf("tamper audit chain: %v", err)
	}
	rec = c.post("/panel/audit/verify", url.Values{"project_id": {project.ID}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow = c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Audit chain verified: false")

	// Audit actions persisted outcomes.
	finalAudit, err := env.audit.ListProjectAuditEvents(env.ctx, fx.Actor, project.ID, 0, 200)
	if err != nil {
		t.Fatalf("final audit list: %v", err)
	}
	if !auditHasOutcome(finalAudit.Events, "confirmation.decide", "approved") {
		t.Fatalf("audit missing approved confirmation.decide event")
	}
	if !auditHasAction(finalAudit.Events, "lesson.retire") {
		t.Fatalf("audit missing lesson.retire event")
	}
}

var tokenPlainPattern = regexp.MustCompile(`<pre class="token-plain">([^<]+)</pre>`)

func TestSettingsTokenIssueShowOnceAndRevoke(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOrg("Token Org")
	c := newClient(env)
	c.mustLogin(fx.Token)

	rec := c.get("/panel/settings")
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, fx.Owner.DisplayName)
	assertContains(t, rec, fx.Owner.ID)
	assertContains(t, rec, "bootstrap")
	assertContains(t, rec, "/panel/tokens/"+fx.TokenID+"/revoke")
	assertContains(t, rec, "Issue token")
	assertNotContains(t, rec, fx.Token)

	rec = c.post("/panel/tokens/issue", url.Values{
		"project_id":   {fx.Project.ID},
		"principal_id": {fx.Owner.ID},
		"label":        {"panel-issued"},
	})
	assertStatus(t, rec, http.StatusSeeOther)
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "/panel/tokens/issued?id=") {
		t.Fatalf("token issue Location = %q, want /panel/tokens/issued?id=...", location)
	}

	issuedRec := c.follow(rec)
	assertStatus(t, issuedRec, http.StatusOK)
	assertHTML(t, issuedRec)
	assertContains(t, issuedRec, "Copy this token now")
	assertContains(t, issuedRec, "panel-issued")
	m := tokenPlainPattern.FindStringSubmatch(issuedRec.Body.String())
	if len(m) != 2 || len(m[1]) < 20 {
		t.Fatalf("could not extract issued plaintext token from response page")
	}
	plain := m[1]
	if strings.Contains(location, plain) || strings.Contains(location, url.QueryEscape(plain)) {
		t.Fatalf("token issue Location leaked plaintext token: %q", location)
	}
	if strings.Contains(c.cookieValue, plain) {
		t.Fatalf("session cookie leaked issued plaintext token")
	}

	// The issuance URL is single-use.
	reuse := c.get(location)
	assertStatus(t, reuse, http.StatusGone)
	assertNotContains(t, reuse, plain)

	// The issued plaintext token is a real working API credential.
	auth, err := env.identity.AuthenticateToken(env.ctx, plain)
	if err != nil {
		t.Fatalf("AuthenticateToken(issued plain): %v", err)
	}
	if auth.Principal.ID != fx.Owner.ID || auth.Token.Label != "panel-issued" {
		t.Fatalf("issued token auth = %+v", auth)
	}
	tokens, err := env.identity.ListTokens(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListTokens: %v", err)
	}
	var issuedTokenID string
	for _, tok := range tokens {
		if tok.Label == "panel-issued" {
			issuedTokenID = tok.ID
			if tok.Status != "active" {
				t.Fatalf("issued token status = %q, want active", tok.Status)
			}
		}
	}
	if issuedTokenID == "" {
		t.Fatalf("issued token not found in ListTokens: %+v", tokens)
	}

	// Plaintext token never appears in settings HTML, dashboard HTML, or logs.
	rec = c.get("/panel/settings?project_id=" + url.QueryEscape(fx.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "panel-issued")
	assertNotContains(t, rec, plain)
	rec = c.get("/panel")
	assertStatus(t, rec, http.StatusOK)
	assertNotContains(t, rec, plain)
	logs := env.logBuf.String()
	if strings.Contains(logs, plain) || strings.Contains(logs, fx.Token) {
		t.Fatalf("logs leaked plaintext API token: %s", logs)
	}

	// Revoke via panel form.
	rec = c.post("/panel/tokens/"+issuedTokenID+"/revoke", url.Values{"project_id": {fx.Project.ID}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow := c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Token revoked.")
	tokens, err = env.identity.ListTokens(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListTokens after revoke: %v", err)
	}
	foundRevoked := false
	for _, tok := range tokens {
		if tok.ID == issuedTokenID {
			foundRevoked = tok.Status == "revoked" && tok.RevokedAt != nil
		}
	}
	if !foundRevoked {
		t.Fatalf("issued token not revoked: %+v", tokens)
	}
	if _, err := env.identity.AuthenticateToken(env.ctx, plain); err == nil || !apperr.IsCode(err, apperr.CodeUnauthenticated) {
		t.Fatalf("revoked token authentication error = %v, want unauthenticated", err)
	}
	// The issuing session remains valid for its own token.
	rec = c.get("/panel")
	assertStatus(t, rec, http.StatusOK)
}

func auditHasAction(events []auditview.AuditEvent, action string) bool {
	for _, ev := range events {
		if ev.Action == action {
			return true
		}
	}
	return false
}

func auditHasOutcome(events []auditview.AuditEvent, action, outcome string) bool {
	for _, ev := range events {
		if ev.Action == action && ev.Outcome == outcome {
			return true
		}
	}
	return false
}

func outboxHasEvent(events []auditview.OutboxEvent, eventType string) bool {
	for _, ev := range events {
		if ev.EventType == eventType {
			return true
		}
	}
	return false
}

func awaitingHasID(records []governance.ConfirmationRecord, id string) bool {
	for _, rec := range records {
		if rec.ID == id {
			return true
		}
	}
	return false
}

func lessonsHaveID(lessons []learning.Lesson, id string) bool {
	for _, lesson := range lessons {
		if lesson.ID == id {
			return true
		}
	}
	return false
}
