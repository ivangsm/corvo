package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/web"
)

func TestLegacySessionRevalidatesTokenState(t *testing.T) {
	env := newWebEnv(t, nil)
	fx := env.bootstrapOrg("Legacy Revalidate")
	c := newClient(env)
	c.mustLogin(fx.Token)

	rec := c.get("/panel")
	assertStatus(t, rec, http.StatusOK)

	if err := env.identity.RevokeToken(env.ctx, fx.Actor, env.meta(), fx.Org.ID, fx.TokenID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}

	rec = c.get("/panel")
	assertStatus(t, rec, http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Fatalf("revoked session redirect Location = %q, want /login", loc)
	}
	if c.cookieValue != "" {
		t.Fatalf("revoked session cookie was not cleared")
	}

	loginRec := c.get("/login")
	assertStatus(t, loginRec, http.StatusOK)
}

func TestSessionCookieSecureWithTrustedProxy(t *testing.T) {
	cases := []struct {
		name       string
		trustProxy bool
		proto      string
		wantSecure bool
	}{
		{name: "direct http ignores forwarded", trustProxy: false, proto: "https", wantSecure: false},
		{name: "trusted proxy https", trustProxy: true, proto: "https", wantSecure: true},
		{name: "trusted proxy comma list", trustProxy: true, proto: "https, http", wantSecure: true},
		{name: "trusted proxy http", trustProxy: true, proto: "http", wantSecure: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newWebEnv(t, func(deps *web.Deps) {
				deps.TrustProxy = tc.trustProxy
			})
			fx := env.bootstrapOrg("Proxy " + tc.name)

			req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"token": {fx.Token}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Forwarded-Proto", tc.proto)
			rec := httptest.NewRecorder()
			env.handler.ServeHTTP(rec, req)
			assertStatus(t, rec, http.StatusSeeOther)

			var cookie *http.Cookie
			for _, ck := range rec.Result().Cookies() {
				if ck.Name == testSessionCookieName {
					cookie = ck
				}
			}
			if cookie == nil {
				t.Fatalf("login did not set session cookie")
			}
			if cookie.Secure != tc.wantSecure {
				t.Fatalf("session cookie Secure = %v, want %v", cookie.Secure, tc.wantSecure)
			}
			if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("session cookie flags = %+v", cookie)
			}
		})
	}
}
