package webui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func serve(h http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":     &fstest.MapFile{Data: []byte("<!doctype html><html><body><div id=\"app\">spa</div></body></html>")},
		"assets/app.js":  &fstest.MapFile{Data: []byte("console.log('corvo');")},
		"assets/app.css": &fstest.MapFile{Data: []byte("body{margin:0}")},
		"robots.txt":     &fstest.MapFile{Data: []byte("User-agent: *\nDisallow:\n")},
	}
}

func TestEmbeddedSPA(t *testing.T) {
	h, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := serve(h, http.MethodGet, "/app/")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /app/ status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'self'", "script-src 'self'", "style-src 'self' 'unsafe-inline'", "img-src 'self' data:", "connect-src 'self'", "base-uri 'none'", "form-action 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Fatalf("Content-Security-Policy = %q, missing %q", csp, directive)
		}
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if !strings.Contains(rec.Body.String(), "Corvo") {
		t.Fatalf("embedded index body = %q", rec.Body.String())
	}

	route := serve(h, http.MethodGet, "/app/projects/p_123/board")
	if route.Code != http.StatusOK {
		t.Fatalf("SPA route status = %d, want 200", route.Code)
	}
	if route.Body.String() != rec.Body.String() {
		t.Fatalf("SPA route did not serve index.html")
	}

	redirect := serve(h, http.MethodGet, "/app")
	if redirect.Code != http.StatusTemporaryRedirect {
		t.Fatalf("GET /app status = %d, want 307", redirect.Code)
	}
	if loc := redirect.Header().Get("Location"); loc != "/app/" {
		t.Fatalf("GET /app Location = %q, want /app/", loc)
	}

	missing := serve(h, http.MethodGet, "/app/missing.js")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("GET /app/missing.js status = %d, want 404", missing.Code)
	}

	post := serve(h, http.MethodPost, "/app/")
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /app/ status = %d, want 405", post.Code)
	}
	if allow := post.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("POST /app/ Allow = %q, want GET, HEAD", allow)
	}
}

func TestHandlerStaticAssetsAndFallback(t *testing.T) {
	h, err := newHandler(testFS())
	if err != nil {
		t.Fatalf("newHandler: %v", err)
	}

	index := serve(h, http.MethodGet, "/app/")
	if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), "spa") {
		t.Fatalf("GET /app/ = %d %q", index.Code, index.Body.String())
	}

	t.Run("asset cache headers and content types", func(t *testing.T) {
		js := serve(h, http.MethodGet, "/app/assets/app.js")
		if js.Code != http.StatusOK {
			t.Fatalf("GET app.js status = %d", js.Code)
		}
		if body := js.Body.String(); body != "console.log('corvo');" {
			t.Fatalf("app.js body = %q", body)
		}
		if ct := js.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
			t.Fatalf("app.js Content-Type = %q, want text/javascript", ct)
		}
		if cc := js.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Fatalf("app.js Cache-Control = %q", cc)
		}

		jsVersioned := serve(h, http.MethodGet, "/app/assets/app.js?v=abc123")
		if jsVersioned.Code != http.StatusOK || jsVersioned.Body.String() != "console.log('corvo');" {
			t.Fatalf("versioned app.js = %d %q", jsVersioned.Code, jsVersioned.Body.String())
		}

		css := serve(h, http.MethodGet, "/app/assets/app.css")
		if css.Code != http.StatusOK {
			t.Fatalf("GET app.css status = %d", css.Code)
		}
		if ct := css.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
			t.Fatalf("app.css Content-Type = %q, want text/css", ct)
		}

		robots := serve(h, http.MethodGet, "/app/robots.txt")
		if robots.Code != http.StatusOK || !strings.Contains(robots.Body.String(), "User-agent") {
			t.Fatalf("robots.txt = %d %q", robots.Code, robots.Body.String())
		}
		if cc := robots.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("robots.txt Cache-Control = %q, want no-store", cc)
		}
	})

	t.Run("head requests have no body", func(t *testing.T) {
		rec := serve(h, http.MethodHead, "/app/")
		if rec.Code != http.StatusOK {
			t.Fatalf("HEAD /app/ status = %d", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD /app/ body length = %d, want 0", rec.Body.Len())
		}
		if rec.Header().Get("Content-Length") == "" {
			t.Fatalf("HEAD /app/ missing Content-Length")
		}
		asset := serve(h, http.MethodHead, "/app/assets/app.js")
		if asset.Code != http.StatusOK || asset.Body.Len() != 0 {
			t.Fatalf("HEAD app.js = %d body=%q", asset.Code, asset.Body.String())
		}
	})

	t.Run("spa fallback only for extensionless unknown routes", func(t *testing.T) {
		deep := serve(h, http.MethodGet, "/app/workspaces/ws_1/projects/p_1?tab=board")
		if deep.Code != http.StatusOK || !strings.Contains(deep.Body.String(), "spa") {
			t.Fatalf("deep route = %d %q", deep.Code, deep.Body.String())
		}
		if cc := deep.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("deep route Cache-Control = %q, want no-store", cc)
		}

		for _, target := range []string{"/app/missing.js", "/app/assets/missing.css", "/app/assets/missing", "/app/assets/", "/app/unknown.json"} {
			rec := serve(h, http.MethodGet, target)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", target, rec.Code)
			}
		}
	})

	t.Run("path traversal is rejected", func(t *testing.T) {
		targets := []string{
			"/app/../secret",
			"/app/assets/../index.html",
			"/app/%2e%2e/index.html",
			"/app/..%2f..%2fetc%2fpasswd",
			"/app//index.html",
			"/app/./index.html",
		}
		for _, target := range targets {
			rec := serve(h, http.MethodGet, target)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404; body=%q", target, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "spa") || strings.Contains(rec.Body.String(), "etc/passwd") {
				t.Fatalf("GET %s leaked body %q", target, rec.Body.String())
			}
		}
	})

	t.Run("redirects and methods", func(t *testing.T) {
		redirect := serve(h, http.MethodGet, "/app?tab=queue")
		if redirect.Code != http.StatusTemporaryRedirect {
			t.Fatalf("GET /app status = %d, want 307", redirect.Code)
		}
		if loc := redirect.Header().Get("Location"); loc != "/app/?tab=queue" {
			t.Fatalf("GET /app Location = %q, want /app/?tab=queue", loc)
		}

		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			rec := serve(h, method, "/app/")
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s /app/ status = %d, want 405", method, rec.Code)
			}
			if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
				t.Fatalf("%s /app/ Allow = %q, want GET, HEAD", method, allow)
			}
		}

		outside := serve(h, http.MethodGet, "/healthz")
		if outside.Code != http.StatusNotFound {
			t.Fatalf("GET /healthz via webui status = %d, want 404", outside.Code)
		}
	})
}

func TestNewHandlerRequiresIndex(t *testing.T) {
	if _, err := newHandler(fstest.MapFS{}); err == nil {
		t.Fatal("newHandler without index.html succeeded, want error")
	}
	if _, err := newHandler(nil); err == nil {
		t.Fatal("newHandler with nil FS succeeded, want error")
	}
	var _ fs.FS = testFS()
}
