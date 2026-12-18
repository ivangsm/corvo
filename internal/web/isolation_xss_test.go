package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/work"
)

func TestCrossOrgScopeIsolationOnPagesAndActions(t *testing.T) {
	env := newWebEnv(t, nil)
	org1 := env.bootstrapOrg("Scope Alpha")
	org2 := env.bootstrapOrg("Scope Beta")

	env.createWorkflow(org1)
	env.createWorkflow(org2)
	task1 := env.createTask(org1, "Alpha Task", 2)
	task2 := env.createTask(org2, "Beta Secret Task", 3)
	env.storeMemory(org1, "alpha-key", "alpha content")
	env.storeMemory(org2, "beta-key", "beta secret content")
	conflict1 := env.openConflict(org1, org1.Owner, "instruction")
	conflict2 := env.openConflict(org2, org2.Owner, "instruction")
	awaiting1 := env.requestAction(org1, org1.Owner, "file.delete", "interactive")
	awaiting2 := env.requestAction(org2, org2.Owner, "file.delete", "interactive")
	review2 := env.requestAction(org2, env.createTurboAgent(org2, "Org2 Turbo"), "cache.purge", "turbo")
	lesson1 := env.proposeLesson(org1, "Alpha Lesson")
	lesson2 := env.proposeLesson(org2, "Beta Lesson")

	c := newClient(env)
	c.mustLogin(org1.Token)
	c.fetchCSRF()

	// Own pages show own data and never leak the other organization's data.
	rec := c.get("/panel?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, conflict1.ID)
	assertContains(t, rec, awaiting1.ID)
	assertContains(t, rec, lesson1.Title)
	for _, secret := range []string{org2.Project.ID, org2.Project.Name, task2.ID, task2.Title, conflict2.ID, awaiting2.ID, review2.ID, lesson2.ID, lesson2.Title, "beta-key"} {
		assertNotContains(t, rec, secret)
	}

	rec = c.get("/panel/board?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, task1.Title)
	assertContains(t, rec, task1.ID)
	for _, secret := range []string{org2.Project.Name, task2.ID, task2.Title} {
		assertNotContains(t, rec, secret)
	}

	rec = c.get("/panel/memory?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "alpha-key")
	assertNotContains(t, rec, "beta-key")
	assertNotContains(t, rec, "beta secret content")

	rec = c.get("/panel/queues?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, conflict1.ID)
	assertContains(t, rec, awaiting1.ID)
	assertContains(t, rec, lesson1.Title)
	for _, secret := range []string{conflict2.ID, awaiting2.ID, review2.ID, lesson2.ID, lesson2.Title} {
		assertNotContains(t, rec, secret)
	}

	rec = c.get("/panel/audit?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "project:"+org1.Project.ID)
	assertNotContains(t, rec, "project:"+org2.Project.ID)

	rec = c.get("/panel/outbox?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertNotContains(t, rec, org2.Project.ID)

	// Foreign project IDs in every read surface return 404 and hide org2 data.
	for _, target := range []string{
		"/panel?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/board?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/tasks/" + url.QueryEscape(task2.ID) + "?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/memory?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/memory/view?project_id=" + url.QueryEscape(org2.Project.ID) + "&key=beta-key",
		"/panel/queues?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/audit?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/outbox?project_id=" + url.QueryEscape(org2.Project.ID),
		"/panel/settings?project_id=" + url.QueryEscape(org2.Project.ID),
	} {
		rec = c.get(target)
		assertStatus(t, rec, http.StatusNotFound)
		for _, secret := range []string{org2.Project.Name, task2.Title, "beta-key", "beta secret content", conflict2.ID, lesson2.Title} {
			assertNotContains(t, rec, secret)
		}
	}
	// A foreign task ID cannot be read through the caller's own project either.
	rec = c.get("/panel/tasks/" + url.QueryEscape(task2.ID) + "?project_id=" + url.QueryEscape(org1.Project.ID))
	assertStatus(t, rec, http.StatusNotFound)
	assertNotContains(t, rec, task2.Title)

	// Foreign memory key cannot be viewed in the caller's project.
	rec = c.get("/panel/memory/view?project_id=" + url.QueryEscape(org1.Project.ID) + "&key=beta-key")
	assertStatus(t, rec, http.StatusNotFound)
	assertNotContains(t, rec, "beta secret content")

	// Cross-org mutations against org2 resources using the caller's own project
	// are rejected by the service, report an error flash, and do not mutate.
	actions := []struct {
		name   string
		target string
		form   url.Values
	}{
		{"resolve conflict", "/panel/conflicts/" + conflict2.ID + "/resolve", url.Values{"project_id": {org1.Project.ID}, "state": {"resolved_by_user"}, "reason": {"cross-org attempt"}}},
		{"decide confirmation", "/panel/confirmations/" + awaiting2.ID + "/decide", url.Values{"project_id": {org1.Project.ID}, "decision": {"approve"}, "reason": {""}}},
		{"review confirmation", "/panel/confirmations/" + review2.ID + "/review", url.Values{"project_id": {org1.Project.ID}, "notes": {"cross-org review"}}},
		{"review lesson", "/panel/lessons/" + lesson2.ID + "/review", url.Values{"project_id": {org1.Project.ID}, "decision": {"approve"}, "note": {"cross-org"}}},
		{"archive memory", "/panel/memory/archive", url.Values{"project_id": {org1.Project.ID}, "key": {"beta-key"}, "reason": {"cross-org"}}},
	}
	for _, tc := range actions {
		t.Run(tc.name, func(t *testing.T) {
			rec := c.post(tc.target, tc.form)
			assertStatus(t, rec, http.StatusSeeOther)
			follow := c.follow(rec)
			if follow.Code != http.StatusOK {
				t.Fatalf("follow status = %d", follow.Code)
			}
			body := follow.Body.String()
			if !strings.Contains(body, "not found") && !strings.Contains(body, "flash-error") {
				t.Fatalf("expected error flash after cross-org %s, body=%s", tc.name, body)
			}
		})
	}

	// Mutations with a foreign project_id are rejected before touching data.
	for _, tc := range []struct {
		target string
		form   url.Values
	}{
		{"/panel/conflicts/" + conflict2.ID + "/resolve", url.Values{"project_id": {org2.Project.ID}, "state": {"resolved_by_user"}, "reason": {"foreign project"}}},
		{"/panel/confirmations/" + awaiting2.ID + "/decide", url.Values{"project_id": {org2.Project.ID}, "decision": {"approve"}}},
		{"/panel/tasks/" + task2.ID + "/claim", url.Values{"project_id": {org2.Project.ID}, "lease_ttl_seconds": {"60"}}},
		{"/panel/tasks/create", url.Values{"project_id": {org2.Project.ID}, "title": {"Foreign Task"}, "priority": {"0"}}},
	} {
		rec := c.post(tc.target, tc.form)
		assertStatus(t, rec, http.StatusNotFound)
	}

	// Assert real org2 state is untouched via services scoped to org2.
	pending2, err := env.governance.ListPendingConflicts(env.ctx, org2.Actor, org2.Org.ID, org2.Project.ID)
	if err != nil {
		t.Fatalf("ListPendingConflicts org2: %v", err)
	}
	if len(pending2) != 1 || pending2[0].ID != conflict2.ID {
		t.Fatalf("org2 conflict mutated: %+v", pending2)
	}
	awaitingList2, err := env.governance.ListAwaitingConfirmations(env.ctx, org2.Actor, org2.Org.ID, org2.Project.ID)
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations org2: %v", err)
	}
	if len(awaitingList2) != 1 || awaitingList2[0].ID != awaiting2.ID {
		t.Fatalf("org2 awaiting confirmation mutated: %+v", awaitingList2)
	}
	reviewList2, err := env.governance.ListReviewQueue(env.ctx, org2.Actor, org2.Org.ID, org2.Project.ID)
	if err != nil {
		t.Fatalf("ListReviewQueue org2: %v", err)
	}
	if len(reviewList2) != 1 || reviewList2[0].ID != review2.ID {
		t.Fatalf("org2 review confirmation mutated: %+v", reviewList2)
	}
	proposed2, err := env.learning.ListProposedLessons(env.ctx, org2.Actor, org2.Org.ID, org2.Project.ID)
	if err != nil {
		t.Fatalf("ListProposedLessons org2: %v", err)
	}
	if len(proposed2) != 1 || proposed2[0].ID != lesson2.ID {
		t.Fatalf("org2 proposed lessons mutated: %+v", proposed2)
	}
	mem2, err := env.memory.Get(env.ctx, org2.Actor, org2.Org.ID, org2.Project.ID, "beta-key")
	if err != nil {
		t.Fatalf("Get org2 memory: %v", err)
	}
	if mem2.Archived {
		t.Fatalf("org2 memory was archived by cross-org action")
	}
	tasks2, err := env.work.ListTasks(env.ctx, org2.Actor, org2.Org.ID, org2.Project.ID, work.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks org2: %v", err)
	}
	if len(tasks2) != 1 || tasks2[0].ID != task2.ID || tasks2[0].LeaseID != nil {
		t.Fatalf("org2 tasks mutated: %+v", tasks2)
	}
}

func TestMemoryContentAndTitlesAreHTMLEscaped(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOrg("XSS Org")
	env.createWorkflow(fx)
	payload := `<script>alert(1)</script>`
	env.storeMemory(fx, "xss-key", payload)
	env.createTask(fx, `<script>alert(2)</script>`, 1)

	c := newClient(env)
	c.mustLogin(fx.Token)

	rec := c.get("/panel/memory/view?project_id=" + url.QueryEscape(fx.Project.ID) + "&key=xss-key")
	assertStatus(t, rec, http.StatusOK)
	assertHTML(t, rec)
	assertContains(t, rec, "&lt;script&gt;alert(1)&lt;/script&gt;")
	assertNotContains(t, rec, payload)
	if strings.Contains(strings.ToLower(rec.Body.String()), "<script") {
		t.Fatalf("rendered memory view contains a raw script tag")
	}

	rec = c.get("/panel/board?project_id=" + url.QueryEscape(fx.Project.ID))
	assertStatus(t, rec, http.StatusOK)
	assertContains(t, rec, "&lt;script&gt;alert(2)&lt;/script&gt;")
	assertNotContains(t, rec, `<script>alert(2)</script>`)
	if strings.Contains(strings.ToLower(rec.Body.String()), "<script") {
		t.Fatalf("rendered board contains a raw script tag")
	}
}
