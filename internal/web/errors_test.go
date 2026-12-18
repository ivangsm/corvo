package web_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/ivangsm/corvo/internal/web"
)

func TestNilServicesRender503FriendlyHTML(t *testing.T) {
	env := newWebEnv(t, func(deps *web.Deps) {
		deps.Memory = nil
		deps.Retrieval = nil
		deps.Work = nil
		deps.Governance = nil
		deps.Learning = nil
		deps.Audit = nil
	})
	fx := env.bootstrapOrg("Nil Services Org")
	c := newClient(env)
	// Login only needs identity. Fetching /panel without a project does not touch
	// work/governance/learning, so use settings to obtain a CSRF token.
	rec := c.loginRaw(fx.Token)
	assertStatus(t, rec, http.StatusSeeOther)
	rec = c.get("/panel/settings")
	assertStatus(t, rec, http.StatusOK)
	c.csrf = extractCSRF(t, rec.Body.String())

	for _, target := range []string{
		"/panel?project_id=" + url.QueryEscape(fx.Project.ID),
		"/panel/board?project_id=" + url.QueryEscape(fx.Project.ID),
		"/panel/memory?project_id=" + url.QueryEscape(fx.Project.ID),
		"/panel/memory/view?project_id=" + url.QueryEscape(fx.Project.ID) + "&key=k",
		"/panel/audit?project_id=" + url.QueryEscape(fx.Project.ID),
		"/panel/outbox?project_id=" + url.QueryEscape(fx.Project.ID),
		"/panel/queues?project_id=" + url.QueryEscape(fx.Project.ID),
		"/panel/tasks/tsk_missing?project_id=" + url.QueryEscape(fx.Project.ID),
	} {
		rec := c.get(target)
		assertStatus(t, rec, http.StatusServiceUnavailable)
		assertHTML(t, rec)
		assertContains(t, rec, "unavailable")
	}

	// Valid CSRF POST against a nil work service renders 503 rather than panicking.
	rec = c.post("/panel/tasks/create", url.Values{"project_id": {fx.Project.ID}, "title": {"x"}})
	assertStatus(t, rec, http.StatusServiceUnavailable)
	assertHTML(t, rec)

	// Login with nil identity fails closed with a friendly 503 page.
	nilIdentityEnv := newWebEnv(t, func(deps *web.Deps) {
		deps.Identity = nil
	})
	rec = envClientGet(t, nilIdentityEnv, "/login")
	assertStatus(t, rec, http.StatusServiceUnavailable)
	assertHTML(t, rec)
	assertContains(t, rec, "unavailable")
}
