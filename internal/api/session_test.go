package api_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/identity"
)

type sessionResponseBody struct {
	CSRFToken    string                 `json:"csrf_token"`
	Principal    identity.Principal     `json:"principal"`
	AgentProfile *identity.AgentProfile `json:"agent_profile"`
	Token        identity.TokenMetadata `json:"token"`
}

func findCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func sessionCookieHeader(sessionValue, csrfValue string) string {
	parts := []string{"corvo_session=" + sessionValue}
	if csrfValue != "" {
		parts = append(parts, "corvo_csrf="+csrfValue)
	}
	return strings.Join(parts, "; ")
}

func startSession(t *testing.T, env *testEnv, token string) (sessionResponseBody, *http.Cookie, *http.Cookie, *httptest.ResponseRecorder) {
	t.Helper()
	rec := env.do(http.MethodPost, "/v1/session", nil, map[string]any{"token": token})
	assertStatus(t, rec, http.StatusOK)
	body := decodeBody[sessionResponseBody](t, rec)
	sessionCookie := findCookie(rec, "corvo_session")
	csrfCookie := findCookie(rec, "corvo_csrf")
	if sessionCookie == nil || csrfCookie == nil {
		t.Fatalf("POST /v1/session missing cookies: session=%v csrf=%v", sessionCookie, csrfCookie)
	}
	return body, sessionCookie, csrfCookie, rec
}

func TestSessionLoginSetsCookiesAndAuthenticates(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Session Org", "Ada", "ada@example.com")

	body, sessionCookie, csrfCookie, rec := startSession(t, env, boot.Token.Plain)
	if strings.Contains(rec.Body.String(), boot.Token.Plain) {
		t.Fatalf("login response leaked plaintext token: %s", rec.Body.String())
	}
	if body.CSRFToken == "" || body.CSRFToken != csrfCookie.Value {
		t.Fatalf("csrf_token = %q, cookie = %q", body.CSRFToken, csrfCookie.Value)
	}
	if body.Principal.ID != boot.Owner.ID || body.Token.ID != boot.Token.Token.ID {
		t.Fatalf("login session body = %+v", body)
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode || sessionCookie.Path != "/" ||
		sessionCookie.Value != boot.Token.Plain || sessionCookie.MaxAge <= 0 || sessionCookie.MaxAge > 7*24*3600 ||
		sessionCookie.Secure {
		t.Fatalf("session cookie = %+v", sessionCookie)
	}
	if csrfCookie.HttpOnly || csrfCookie.SameSite != http.SameSiteStrictMode || csrfCookie.Path != "/" ||
		csrfCookie.Value == "" || csrfCookie.MaxAge <= 0 || csrfCookie.Secure {
		t.Fatalf("csrf cookie = %+v", csrfCookie)
	}

	// GET /v1/session restores the session from the cookies and returns the same CSRF token.
	getRec := env.do(http.MethodGet, "/v1/session", map[string]string{"Cookie": sessionCookieHeader(sessionCookie.Value, csrfCookie.Value)}, nil)
	assertStatus(t, getRec, http.StatusOK)
	restored := decodeBody[sessionResponseBody](t, getRec)
	if restored.CSRFToken != csrfCookie.Value || restored.Principal.ID != boot.Owner.ID || restored.Token.ID != boot.Token.Token.ID {
		t.Fatalf("GET /v1/session = %+v", restored)
	}

	// GET /v1/me accepts cookie auth without a CSRF header.
	meRec := env.do(http.MethodGet, "/v1/me", map[string]string{"Cookie": "corvo_session=" + sessionCookie.Value}, nil)
	assertStatus(t, meRec, http.StatusOK)
	me := decodeBody[meResponse](t, meRec)
	if me.Principal.ID != boot.Owner.ID || me.Token.ID != boot.Token.Token.ID {
		t.Fatalf("GET /v1/me = %+v", me)
	}

	// GET /v1/session with Bearer also works and does not require cookies.
	bearerSession := env.doWithToken(http.MethodGet, "/v1/session", boot.Token.Plain, nil)
	assertStatus(t, bearerSession, http.StatusOK)
	if got := decodeBody[sessionResponseBody](t, bearerSession); got.Principal.ID != boot.Owner.ID || got.CSRFToken == "" {
		t.Fatalf("Bearer GET /v1/session = %+v", got)
	}

	// GET /v1/session without credentials is unauthenticated.
	unauth := env.do(http.MethodGet, "/v1/session", nil, nil)
	assertError(t, unauth, http.StatusUnauthorized, "unauthenticated", "")

	// Secure flag is set when the login request is served over direct TLS.
	rawBody := marshalBody(t, map[string]any{"token": boot.Token.Plain})
	tlsReq := httptest.NewRequest(http.MethodPost, "/v1/session", strings.NewReader(string(rawBody)))
	tlsReq.TLS = &tls.ConnectionState{}
	tlsRec := httptest.NewRecorder()
	env.handler.ServeHTTP(tlsRec, tlsReq)
	assertStatus(t, tlsRec, http.StatusOK)
	for _, name := range []string{"corvo_session", "corvo_csrf"} {
		cookie := findCookie(tlsRec, name)
		if cookie == nil || !cookie.Secure {
			t.Fatalf("TLS %s cookie = %+v, want Secure", name, cookie)
		}
	}

	// Cookie Max-Age is bounded by a token expiring sooner than the default 7d.
	expiresAt := time.Now().UTC().Add(60 * time.Second).Format(time.RFC3339Nano)
	shortToken := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(
		http.MethodPost, "/v1/principals/"+boot.Owner.ID+"/tokens", boot.Token.Plain,
		map[string]any{"label": "short-session", "expires_at": expiresAt},
	), http.StatusCreated)
	_, shortCookie, _, _ := startSession(t, env, shortToken.Plain)
	if shortCookie.MaxAge <= 0 || shortCookie.MaxAge > 61 {
		t.Fatalf("short-lived session Max-Age = %d, want <= 60", shortCookie.MaxAge)
	}
}

func TestSessionCookieCSRFAndBearerAuth(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("CSRF Org", "Ada", "ada@example.com")
	_, sessionCookie, csrfCookie, _ := startSession(t, env, boot.Token.Plain)

	headers := func(extra map[string]string) map[string]string {
		out := map[string]string{
			"Cookie": sessionCookieHeader(sessionCookie.Value, csrfCookie.Value),
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	for _, tc := range []struct {
		name    string
		headers map[string]string
	}{
		{"missing csrf header", headers(nil)},
		{"wrong csrf header", headers(map[string]string{"X-CSRF-Token": "wrong-" + csrfCookie.Value})},
		{
			"missing csrf cookie",
			map[string]string{
				"Cookie":       "corvo_session=" + sessionCookie.Value,
				"X-CSRF-Token": csrfCookie.Value,
			},
		},
		{
			"cross-site fetch metadata",
			headers(map[string]string{"X-CSRF-Token": csrfCookie.Value, "Sec-Fetch-Site": "cross-site"}),
		},
		{
			"cross-origin header",
			headers(map[string]string{"X-CSRF-Token": csrfCookie.Value, "Origin": "https://evil.example"}),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(http.MethodPost, "/v1/workspaces", tc.headers, map[string]any{"name": "Rejected"})
			assertError(t, rec, http.StatusForbidden, "forbidden", "")
		})
	}

	// Rejected mutations did not create workspaces.
	listRec := env.do(http.MethodGet, "/v1/workspaces", map[string]string{"Cookie": "corvo_session=" + sessionCookie.Value}, nil)
	assertStatus(t, listRec, http.StatusOK)
	listed := decodeBody[struct {
		Workspaces []identity.Workspace `json:"workspaces"`
	}](t, listRec)
	if len(listed.Workspaces) != 0 {
		t.Fatalf("workspaces after rejected CSRF mutations = %+v, want empty", listed.Workspaces)
	}

	// Correct double-submit header plus same-origin metadata mutates state.
	okHeaders := headers(map[string]string{
		"X-CSRF-Token":   csrfCookie.Value,
		"Origin":         "http://example.com",
		"Sec-Fetch-Site": "same-origin",
	})
	wsRec := env.do(http.MethodPost, "/v1/workspaces", okHeaders, map[string]any{"name": "Cookie WS"})
	assertStatus(t, wsRec, http.StatusCreated)

	// Bearer remains unchanged: no CSRF header required, even alongside cookies.
	bearerRec := env.doWithToken(http.MethodPost, "/v1/workspaces", boot.Token.Plain, map[string]any{"name": "Bearer WS"})
	assertStatus(t, bearerRec, http.StatusCreated)
	meRec := env.doWithToken(http.MethodGet, "/v1/me", boot.Token.Plain, nil)
	assertStatus(t, meRec, http.StatusOK)
	bearerWins := env.do(http.MethodPost, "/v1/workspaces", map[string]string{
		"Authorization": "Bearer " + boot.Token.Plain,
		"Cookie":        "corvo_session=" + sessionCookie.Value,
	}, map[string]any{"name": "Bearer Wins"})
	assertStatus(t, bearerWins, http.StatusCreated)

	// Malformed Authorization is rejected rather than falling back to the cookie.
	malformed := env.do(http.MethodGet, "/v1/me", map[string]string{
		"Authorization": "Basic not-bearer",
		"Cookie":        "corvo_session=" + sessionCookie.Value,
	}, nil)
	assertError(t, malformed, http.StatusUnauthorized, "unauthenticated", "")
}

func TestSessionLoginRejectsInvalidAndExpiredTokens(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Invalid Session Org", "Ada", "ada@example.com")

	for _, token := range []string{"not-a-token", ""} {
		rec := env.do(http.MethodPost, "/v1/session", nil, map[string]any{"token": token})
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("invalid login set cookies: %+v", cookies)
		}
	}

	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	expired := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(
		http.MethodPost, "/v1/principals/"+boot.Owner.ID+"/tokens", boot.Token.Plain,
		map[string]any{"label": "expired", "expires_at": past},
	), http.StatusCreated)
	rec := env.do(http.MethodPost, "/v1/session", nil, map[string]any{"token": expired.Plain})
	assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("expired login set cookies: %+v", cookies)
	}
	cookieMe := env.do(http.MethodGet, "/v1/me", map[string]string{"Cookie": "corvo_session=" + expired.Plain}, nil)
	assertError(t, cookieMe, http.StatusUnauthorized, "unauthenticated", "")
}

func TestSessionLogoutClearsCookiesAndRevokesToken(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Logout Org", "Ada", "ada@example.com")
	_, sessionCookie, csrfCookie, _ := startSession(t, env, boot.Token.Plain)

	// Logout without CSRF is rejected and leaves the token active.
	rejected := env.do(http.MethodDelete, "/v1/session", map[string]string{
		"Cookie": sessionCookieHeader(sessionCookie.Value, csrfCookie.Value),
	}, nil)
	assertError(t, rejected, http.StatusForbidden, "forbidden", "")
	assertStatus(t, env.do(http.MethodGet, "/v1/me", map[string]string{"Cookie": "corvo_session=" + sessionCookie.Value}, nil), http.StatusOK)

	logout := env.do(http.MethodDelete, "/v1/session", map[string]string{
		"Cookie":       sessionCookieHeader(sessionCookie.Value, csrfCookie.Value),
		"X-CSRF-Token": csrfCookie.Value,
	}, nil)
	assertStatus(t, logout, http.StatusNoContent)
	for _, name := range []string{"corvo_session", "corvo_csrf"} {
		cookie := findCookie(logout, name)
		if cookie == nil || cookie.Value != "" || cookie.MaxAge > 0 || !cookie.Expires.Before(time.Now()) {
			t.Fatalf("cleared %s cookie = %+v", name, cookie)
		}
	}
	foundSessionClear, foundCSRFClear := false, false
	for _, raw := range logout.Header().Values("Set-Cookie") {
		if strings.HasPrefix(raw, "corvo_session=") && strings.Contains(raw, "Max-Age=0") {
			foundSessionClear = true
		}
		if strings.HasPrefix(raw, "corvo_csrf=") && strings.Contains(raw, "Max-Age=0") {
			foundCSRFClear = true
		}
	}
	if !foundSessionClear || !foundCSRFClear {
		t.Fatalf("logout Set-Cookie headers = %v, want expired session and csrf cookies", logout.Header().Values("Set-Cookie"))
	}

	// The token is revoked server-side: neither the cookie nor the token can authenticate.
	assertError(t, env.do(http.MethodPost, "/v1/session", nil, map[string]any{"token": boot.Token.Plain}), http.StatusUnauthorized, "unauthenticated", "")
	assertError(t, env.do(http.MethodGet, "/v1/me", map[string]string{"Cookie": "corvo_session=" + sessionCookie.Value}, nil), http.StatusUnauthorized, "unauthenticated", "")
	assertError(t, env.doWithToken(http.MethodGet, "/v1/me", boot.Token.Plain, nil), http.StatusUnauthorized, "unauthenticated", "")
	rows := env.queryRows(`SELECT status FROM api_token WHERE record::id(id) = $id;`, map[string]any{"id": boot.Token.Token.ID})
	if len(rows) != 1 || rows[0]["status"] != "revoked" {
		t.Fatalf("token row after logout = %#v, want revoked", rows)
	}
}

func TestDeleteSessionWithBearerRevokesToken(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Bearer Logout Org", "Ada", "ada@example.com")
	rec := env.doWithToken(http.MethodDelete, "/v1/session", boot.Token.Plain, nil)
	assertStatus(t, rec, http.StatusNoContent)
	assertError(t, env.doWithToken(http.MethodGet, "/v1/me", boot.Token.Plain, nil), http.StatusUnauthorized, "unauthenticated", "")
}

func TestSelfRevokeAllowedAndNonAdminCannotRevokeOther(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Self Revoke Org", "Ada", "ada@example.com")
	memberRec := env.doWithToken(http.MethodPost, "/v1/principals", boot.Token.Plain, map[string]any{
		"kind": "human", "display_name": "Member", "role": "member",
	})
	member := decodeBodyAt[createPrincipalResponse](t, memberRec, http.StatusCreated).Principal
	issued := decodeBodyAt[identity.IssuedToken](t, env.doWithToken(
		http.MethodPost, "/v1/principals/"+member.ID+"/tokens", boot.Token.Plain,
		map[string]any{"label": "member-session"},
	), http.StatusCreated)

	// A non-admin cannot revoke another principal's token.
	other := env.doWithToken(http.MethodDelete, "/v1/tokens/"+boot.Token.Token.ID, issued.Plain, nil)
	assertError(t, other, http.StatusForbidden, "forbidden", "")
	assertStatus(t, env.doWithToken(http.MethodGet, "/v1/me", issued.Plain, nil), http.StatusOK)

	// A non-admin can revoke their own token (logout path).
	own := env.doWithToken(http.MethodDelete, "/v1/tokens/"+issued.Token.ID, issued.Plain, nil)
	assertStatus(t, own, http.StatusNoContent)
	assertError(t, env.doWithToken(http.MethodGet, "/v1/me", issued.Plain, nil), http.StatusUnauthorized, "unauthenticated", "")
}
