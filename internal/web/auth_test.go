package web_test

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLoginSessionLogoutAndExpiry(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOrg("Auth Org")

	// Unauthenticated panel pages redirect to /login with 303.
	for _, target := range []string{"/panel", "/panel/board", "/panel/memory", "/panel/queues", "/panel/audit", "/panel/settings", "/panel/tasks/tsk_missing?project_id=" + fx.Project.ID} {
		rec := envClientGet(t, env, target)
		assertStatus(t, rec, http.StatusSeeOther)
		if loc := rec.Header().Get("Location"); loc != "/login" {
			t.Fatalf("GET %s Location = %q, want /login", target, loc)
		}
	}

	// GET /login renders a form with no session required, and never sets a session cookie.
	rec := envClientGet(t, env, "/login")
	assertStatus(t, rec, http.StatusOK)
	assertHTML(t, rec)
	assertContains(t, rec, `name="token"`)
	if strings.Contains(rec.Header().Get("Set-Cookie"), testSessionCookieName+"=") {
		t.Fatalf("GET /login unexpectedly set session cookie: %q", rec.Header().Get("Set-Cookie"))
	}

	// Bad and empty tokens are rejected with a generic error and never echoed or logged.
	c := newClient(env)
	badToken := "tok_bad_secret_token_0123456789abcdef"
	rec = c.loginRaw(badToken)
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusOK {
		t.Fatalf("bad login status = %d, want 401 or 200; body=%s", rec.Code, rec.Body.String())
	}
	assertContains(t, rec, "Invalid API token.")
	assertNotContains(t, rec, badToken)
	if c.cookieValue != "" {
		t.Fatalf("bad login set session cookie %q", c.cookieValue)
	}
	rec = c.loginRaw("")
	if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusOK {
		t.Fatalf("empty login status = %d, want 401 or 200", rec.Code)
	}
	assertContains(t, rec, "Invalid API token.")

	// Good token sets an HttpOnly SameSite=Lax cookie, does not store the API token, and redirects.
	rec = c.loginRaw(fx.Token)
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/panel" {
		t.Fatalf("login Location = %q, want /panel", loc)
	}
	if c.lastSetCookie == nil {
		t.Fatalf("login did not set session cookie; Set-Cookie=%q", rec.Header().Get("Set-Cookie"))
	}
	if !c.lastSetCookie.HttpOnly || c.lastSetCookie.SameSite != http.SameSiteLaxMode || c.lastSetCookie.Path != "/" {
		t.Fatalf("session cookie flags = %+v", c.lastSetCookie)
	}
	if c.lastSetCookie.Secure {
		t.Fatalf("plain HTTP login cookie unexpectedly Secure")
	}
	if strings.Contains(c.cookieValue, fx.Token) {
		t.Fatalf("session cookie leaks API token")
	}

	// Session works for panel pages, and /login redirects to /panel when logged in.
	rec = c.get("/panel")
	assertStatus(t, rec, http.StatusOK)
	assertHTML(t, rec)
	assertContains(t, rec, fx.Owner.DisplayName)
	assertContains(t, rec, fx.Org.ID)
	assertContains(t, rec, fx.Project.Name)
	assertNotContains(t, rec, fx.Token)
	c.csrf = extractCSRF(t, rec.Body.String())
	if c.csrf == "" || strings.Contains(c.csrf, fx.Token) {
		t.Fatalf("invalid csrf token %q", c.csrf)
	}
	rec = c.get("/login")
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/panel" {
		t.Fatalf("logged-in /login Location = %q, want /panel", loc)
	}

	// Secure flag is set when the request is TLS.
	tlsReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"token": {fx.Token}}.Encode()))
	tlsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tlsReq.TLS = &tls.ConnectionState{}
	tlsRec := httptest.NewRecorder()
	env.handler.ServeHTTP(tlsRec, tlsReq)
	assertStatus(t, tlsRec, http.StatusSeeOther)
	setCookies := tlsRec.Result().Cookies()
	var foundCookie *http.Cookie
	for _, ck := range setCookies {
		if ck.Name == testSessionCookieName {
			foundCookie = ck
		}
	}
	if foundCookie == nil || !foundCookie.Secure || !foundCookie.HttpOnly || foundCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("TLS login session cookie = %+v, want Secure HttpOnly SameSite=Lax", foundCookie)
	}

	// Logout requires CSRF; missing CSRF is 403 and leaves the session valid.
	rec = c.post("/logout", url.Values{"_csrf": {""}})
	assertStatus(t, rec, http.StatusForbidden)
	rec = c.get("/panel")
	assertStatus(t, rec, http.StatusOK)

	// Valid logout invalidates the session server-side and clears the cookie.
	oldSession := c.cookieValue
	rec = c.post("/logout", url.Values{})
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Fatalf("logout Location = %q, want /login", loc)
	}
	if c.cookieValue != "" {
		t.Fatalf("logout did not clear client session cookie: %q", c.cookieValue)
	}
	if c.lastSetCookie == nil || c.lastSetCookie.MaxAge >= 0 {
		t.Fatalf("logout Set-Cookie did not expire cookie: %+v", c.lastSetCookie)
	}
	// Reusing the old session ID after logout redirects to /login.
	replay := envClientWithCookieGet(t, env, oldSession, "/panel")
	assertStatus(t, replay, http.StatusSeeOther)
	if loc := replay.Header().Get("Location"); loc != "/login" {
		t.Fatalf("replayed logged-out session Location = %q, want /login", loc)
	}

	// No plaintext API token or session cookie value appears in request logs.
	logs := env.logBuf.String()
	if strings.Contains(logs, fx.Token) || strings.Contains(logs, badToken) {
		t.Fatalf("logs leaked API token: %s", logs)
	}
	if oldSession != "" && strings.Contains(logs, oldSession) {
		t.Fatalf("logs leaked session cookie value: %s", logs)
	}
}

func TestSessionExpiresWithInjectedClock(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOrg("Expiry Org")
	c := newClient(env)
	c.mustLogin(fx.Token)

	rec := c.get("/panel")
	assertStatus(t, rec, http.StatusOK)

	env.clock.Advance(testDefaultSessionTTL + time.Minute)
	rec = c.get("/panel")
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Fatalf("expired session redirect Location = %q, want /login", loc)
	}
	// Expired cookie is cleared along with the redirect.
	if c.cookieValue != "" {
		t.Fatalf("expired session cookie was not cleared")
	}
	// POST actions with an expired session redirect rather than mutating.
	env.clock.Advance(testDefaultSessionTTL)
	rec = c.post("/panel/workspaces", url.Values{"name": {"Should Not Exist"}})
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Fatalf("expired POST redirect Location = %q, want /login", loc)
	}
	workspaces, err := env.identity.ListWorkspaces(env.ctx, fx.Actor, fx.Org.ID)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	for _, ws := range workspaces {
		if ws.Name == "Should Not Exist" {
			t.Fatalf("expired session mutation persisted: %+v", ws)
		}
	}
}

func envClientGet(t *testing.T, env *webEnv, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	return rec
}

func envClientWithCookieGet(t *testing.T, env *webEnv, cookieValue, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(&http.Cookie{Name: testSessionCookieName, Value: cookieValue})
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	return rec
}

func TestHealthAndReadyRemainJSONWithWebMounted(t *testing.T) {
	env := newWebEnv(t, nil)
	for _, tc := range []struct {
		target string
		want   string
	}{
		{"/healthz", "ok"},
		{"/readyz", "ready"},
	} {
		rec := envClientGet(t, env, tc.target)
		assertStatus(t, rec, http.StatusOK)
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("%s Content-Type = %q, want application/json", tc.target, ct)
		}
		var body struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s body JSON: %v", tc.target, err)
		}
		if body.Status != tc.want {
			t.Fatalf("%s status = %q, want %q", tc.target, body.Status, tc.want)
		}
	}
}
