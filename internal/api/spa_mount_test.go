package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/web"
)

func TestSPAMountingAndLegacyRedirects(t *testing.T) {
	var sawPath string
	spa := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("spa:" + r.URL.Path))
	})
	env := newTestEnv(t, func(opts *api.Options) {
		opts.SPA = spa
	})
	fx := env.newProjectFixture("SPA Mount")

	t.Run("app routes reach the spa with prefix intact", func(t *testing.T) {
		for _, target := range []string{"/app/", "/app/projects/" + fx.Project.ID, "/app"} {
			sawPath = ""
			rec := env.do(http.MethodGet, target, map[string]string{
				"X-Request-ID": "req-spa-route",
			}, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200; body=%s", target, rec.Code, rec.Body.String())
			}
			if sawPath != target {
				t.Fatalf("SPA handler saw path %q, want %q", sawPath, target)
			}
			if !strings.Contains(rec.Body.String(), "spa:"+target) {
				t.Fatalf("GET %s body = %q", target, rec.Body.String())
			}
			if rec.Header().Get("X-Request-ID") != "req-spa-route" {
				t.Fatalf("GET %s request id = %q", target, rec.Header().Get("X-Request-ID"))
			}
		}
	})

	t.Run("legacy entry points redirect to app", func(t *testing.T) {
		for _, target := range []string{"/", "/panel", "/login"} {
			rec := env.do(http.MethodGet, target, map[string]string{
				"X-Request-ID": "req-spa-redirect",
			}, nil)
			if rec.Code != http.StatusFound {
				t.Fatalf("GET %s status = %d, want 302", target, rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != "/app/" {
				t.Fatalf("GET %s Location = %q, want /app/", target, loc)
			}
			if rec.Header().Get("X-Request-ID") != "req-spa-redirect" {
				t.Fatalf("GET %s request id = %q", target, rec.Header().Get("X-Request-ID"))
			}
		}
	})

	t.Run("health readiness and api routes are unaffected", func(t *testing.T) {
		health := env.do(http.MethodGet, "/healthz", nil, nil)
		assertStatus(t, health, http.StatusOK)
		if !strings.Contains(health.Body.String(), `"status":"ok"`) {
			t.Fatalf("healthz body = %s", health.Body.String())
		}

		ready := env.do(http.MethodGet, "/readyz", nil, nil)
		assertStatus(t, ready, http.StatusOK)

		me := env.doWithToken(http.MethodGet, "/v1/me", fx.Token, nil)
		assertStatus(t, me, http.StatusOK)
		if !strings.Contains(me.Body.String(), fx.Owner.ID) {
			t.Fatalf("me body = %s", me.Body.String())
		}

		sawPath = ""
		unknownAPI := env.do(http.MethodGet, "/v1/unknown", map[string]string{
			"Authorization": "Bearer " + fx.Token,
			"X-Request-ID":  "req-spa-api-404",
		}, nil)
		assertError(t, unknownAPI, http.StatusNotFound, "not_found", "req-spa-api-404")
		if sawPath != "" {
			t.Fatalf("SPA handler captured /v1/unknown: %q", sawPath)
		}

		unknownRoot := env.do(http.MethodGet, "/does-not-exist", map[string]string{
			"X-Request-ID": "req-spa-root-404",
		}, nil)
		assertError(t, unknownRoot, http.StatusNotFound, "not_found", "req-spa-root-404")
		if sawPath != "" {
			t.Fatalf("SPA handler captured unknown root path: %q", sawPath)
		}

		badMethod := env.do(http.MethodPost, "/healthz", map[string]string{
			"X-Request-ID": "req-spa-health-405",
		}, nil)
		assertError(t, badMethod, http.StatusMethodNotAllowed, "method_not_allowed", "req-spa-health-405")
		if allow := badMethod.Header().Get("Allow"); allow != "GET" {
			t.Fatalf("Allow = %q, want GET", allow)
		}
	})

	t.Run("non-get under app is rejected as json 405", func(t *testing.T) {
		sawPath = ""
		rec := env.do(http.MethodPost, "/app/", map[string]string{
			"X-Request-ID": "req-spa-405",
		}, nil)
		assertError(t, rec, http.StatusMethodNotAllowed, "method_not_allowed", "req-spa-405")
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, want GET, HEAD", allow)
		}
		if sawPath != "" {
			t.Fatalf("SPA handler received POST /app/: %q", sawPath)
		}
	})
}

func TestNoSPAMountingKeepsRootAndLegacyPanel404(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, target := range []string{"/", "/panel", "/login"} {
		rec := env.do(http.MethodGet, target, map[string]string{"X-Request-ID": "req-nospa-404"}, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "req-nospa-404")
	}
}

func TestSPAAndLegacyWebAreMutuallyExclusive(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatalf("api.New succeeded with both Options.SPA and Options.Web set")
		}
		msg, ok := recovered.(string)
		if !ok || !strings.Contains(msg, "mutually exclusive") || !strings.Contains(msg, "Options.SPA") || !strings.Contains(msg, "Options.Web") {
			t.Fatalf("panic = %v, want clear mutual-exclusion message", recovered)
		}
	}()
	api.New(api.Options{
		SPA: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
		Web: web.New(web.Deps{}),
	})
}
