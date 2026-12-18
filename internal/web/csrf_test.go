package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/work"
)

func TestCSRFAndPostOnlyMutationGuards(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOrg("CSRF Org")
	env.createWorkflow(fx)
	c := newClient(env)
	c.mustLogin(fx.Token)

	before, err := env.identity.ListWorkspaces(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListWorkspaces before: %v", err)
	}

	// Missing CSRF -> 403 HTML and no mutation.
	rec := c.post("/panel/workspaces", url.Values{"name": {"Missing CSRF WS"}, "_csrf": {""}})
	assertStatus(t, rec, http.StatusForbidden)
	assertHTML(t, rec)
	assertContains(t, rec, "CSRF")
	// Wrong CSRF -> 403 and no mutation.
	rec = c.post("/panel/workspaces", url.Values{"name": {"Wrong CSRF WS"}, "_csrf": {"deadbeef"}})
	assertStatus(t, rec, http.StatusForbidden)
	assertHTML(t, rec)
	// Missing CSRF on task creation -> 403 and no task created.
	rec = c.post("/panel/tasks/create", url.Values{
		"project_id": {fx.Project.ID},
		"title":      {"Unsecured Task"},
		"priority":   {"1"},
		"_csrf":      {""},
	})
	assertStatus(t, rec, http.StatusForbidden)
	// Non-POST mutation route is rejected with 405 and no mutation.
	rec = c.get("/panel/workspaces")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Fatalf("405 Allow = %q, want POST", allow)
	}

	after, err := env.identity.ListWorkspaces(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListWorkspaces after: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("workspaces count changed after rejected CSRF/non-POST: before=%d after=%d", len(before), len(after))
	}
	tasks, err := env.work.ListTasks(env.ctx, fx.Actor, fx.Org.ID, fx.Project.ID, work.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks after rejected CSRF: %v", err)
	}
	if len(tasks) != 0 {
		t.Fatalf("task persisted after rejected CSRF: %+v", tasks)
	}

	// Valid CSRF -> 303 and real mutation.
	rec = c.post("/panel/workspaces", url.Values{"name": {"Valid CSRF WS"}})
	assertStatus(t, rec, http.StatusSeeOther)
	follow := c.follow(rec)
	assertStatus(t, follow, http.StatusOK)
	assertContains(t, follow, "Workspace created.")
	assertContains(t, follow, "Valid CSRF WS")
	// Flash is one-time.
	again := c.get("/panel/settings")
	assertNotContains(t, again, "Workspace created.")

	final, err := env.identity.ListWorkspaces(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListWorkspaces final: %v", err)
	}
	found := false
	for _, ws := range final {
		if ws.Name == "Valid CSRF WS" {
			found = true
		}
		if ws.Name == "Missing CSRF WS" || ws.Name == "Wrong CSRF WS" {
			t.Fatalf("rejected CSRF workspace persisted: %+v", ws)
		}
	}
	if !found {
		t.Fatalf("valid CSRF workspace not persisted: %+v", final)
	}
}
