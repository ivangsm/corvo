package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
)

func pingRoutes(opts Options) Options {
	if opts.RegisterRoutes == nil {
		opts.RegisterRoutes = func(mux *http.ServeMux) {
			mux.HandleFunc("GET /v1/ping", func(w http.ResponseWriter, r *http.Request) {
				WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			})
		}
	}
	return opts
}

func serveFrom(h http.Handler, method, target, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRateLimitRejectsAndRecovers(t *testing.T) {
	now := time.Unix(1000, 0)
	opts := pingRoutes(Options{
		RateLimitRPS:   1,
		RateLimitBurst: 2,
		rateLimitNow:   func() time.Time { return now },
	})
	h := New(opts)
	for i := 0; i < 2; i++ {
		rec := serve(h, http.MethodGet, "/v1/ping", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i, rec.Code)
		}
	}
	rec := serve(h, http.MethodGet, "/v1/ping", map[string]string{HeaderRequestID: "req-rate-limited"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
	env := decodeEnvelope(t, rec)
	if env.Error.Code != string(apperr.CodeRateLimited) || !env.Error.Retryable {
		t.Fatalf("unexpected error envelope: %+v", env.Error)
	}
	if env.Error.RequestID != "req-rate-limited" || rec.Header().Get(HeaderRequestID) != "req-rate-limited" {
		t.Fatalf("request id mismatch: header=%q body=%q", rec.Header().Get(HeaderRequestID), env.Error.RequestID)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1", got)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	now = now.Add(time.Second)
	rec = serve(h, http.MethodGet, "/v1/ping", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("recovered request status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestRateLimitBearerTokensAreIsolated(t *testing.T) {
	opts := pingRoutes(Options{
		RateLimitRPS:   1,
		RateLimitBurst: 1,
	})
	h := New(opts)
	tokenHeaders := func(tok string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + tok}
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", tokenHeaders("token-a")); rec.Code != http.StatusOK {
		t.Fatalf("token-a first status = %d, want 200", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", tokenHeaders("token-a")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("token-a second status = %d, want 429", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", tokenHeaders("token-b")); rec.Code != http.StatusOK {
		t.Fatalf("token-b status = %d, want 200", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", nil); rec.Code != http.StatusOK {
		t.Fatalf("unauthenticated IP request status = %d, want 200", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("unauthenticated IP second status = %d, want 429", rec.Code)
	}
}

func TestRateLimitSessionCookiesAreIsolated(t *testing.T) {
	h := New(pingRoutes(Options{RateLimitRPS: 1, RateLimitBurst: 1}))
	cookieHeaders := func(session string) map[string]string {
		return map[string]string{"Cookie": "corvo_session=" + session}
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", cookieHeaders("session-a")); rec.Code != http.StatusOK {
		t.Fatalf("session-a first status = %d, want 200", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", cookieHeaders("session-a")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("session-a second status = %d, want 429", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", cookieHeaders("session-b")); rec.Code != http.StatusOK {
		t.Fatalf("session-b status = %d, want 200", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", nil); rec.Code != http.StatusOK {
		t.Fatalf("unauthenticated IP request status = %d, want 200", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/v1/ping", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("unauthenticated IP second status = %d, want 429", rec.Code)
	}
}

func TestRateLimitExemptsHealthAndReady(t *testing.T) {
	h := New(Options{RateLimitRPS: 1, RateLimitBurst: 1})
	for i := 0; i < 5; i++ {
		rec := serve(h, http.MethodGet, "/healthz", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("healthz %d status = %d, want 200", i, rec.Code)
		}
		rec = serve(h, http.MethodGet, "/readyz", nil)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("readyz %d was rate limited", i)
		}
	}
	if rec := serve(h, http.MethodOptions, "/healthz", nil); rec.Code == http.StatusTooManyRequests {
		t.Fatalf("OPTIONS was rate limited")
	}
	// Non-exempt route still consumes the single burst token and then rejects.
	if rec := serve(h, http.MethodGet, "/missing", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("first missing status = %d, want 404", rec.Code)
	}
	if rec := serve(h, http.MethodGet, "/missing", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second missing status = %d, want 429", rec.Code)
	}
}

func TestRateLimitIgnoresForwardedForAndUsesRemoteHost(t *testing.T) {
	h := New(pingRoutes(Options{RateLimitRPS: 1, RateLimitBurst: 1}))
	first := serveFrom(h, http.MethodGet, "/v1/ping", "203.0.113.5:1000", map[string]string{"X-Forwarded-For": "198.51.100.1"})
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", first.Code)
	}
	second := serveFrom(h, http.MethodGet, "/v1/ping", "203.0.113.5:2000", map[string]string{"X-Forwarded-For": "198.51.100.2"})
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("same host different port/XFF status = %d, want 429", second.Code)
	}
	third := serveFrom(h, http.MethodGet, "/v1/ping", "203.0.113.6:1000", nil)
	if third.Code != http.StatusOK {
		t.Fatalf("different host status = %d, want 200", third.Code)
	}
}

func TestRateLimitDefaultsAllowNormalTraffic(t *testing.T) {
	h := New(pingRoutes(Options{}))
	for i := 0; i < 100; i++ {
		rec := serve(h, http.MethodGet, "/v1/ping", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i, rec.Code)
		}
	}
}

func TestRateLimitMemoryBoundedAndSwept(t *testing.T) {
	now := time.Unix(2000, 0)
	limiter := newRateLimiter(rateLimitConfig{
		rps:           100,
		burst:         1,
		idleTTL:       10 * time.Second,
		sweepInterval: time.Second,
		maxEntries:    3,
		now:           func() time.Time { return now },
	})
	for i := 0; i < 10; i++ {
		limiter.allow("key-" + strconv.Itoa(i))
	}
	limiter.mu.Lock()
	size := len(limiter.buckets)
	limiter.mu.Unlock()
	if size > 3 {
		t.Fatalf("bucket map size = %d, want <= 3", size)
	}

	now = now.Add(30 * time.Second)
	limiter.allow("fresh")
	limiter.mu.Lock()
	size = len(limiter.buckets)
	_, hasFresh := limiter.buckets["fresh"]
	limiter.mu.Unlock()
	if size != 1 || !hasFresh {
		t.Fatalf("after sweep size = %d, hasFresh = %v; want only fresh", size, hasFresh)
	}
}

func TestRateLimitConcurrentAccess(t *testing.T) {
	limiter := newRateLimiter(rateLimitConfig{rps: 1000, burst: 100})
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				key := "shared"
				if i%2 == 0 {
					key = "key-" + strconv.Itoa(g)
				}
				limiter.allow(key)
			}
		}(g)
	}
	wg.Wait()
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if len(limiter.buckets) == 0 || len(limiter.buckets) > 40 {
		t.Fatalf("unexpected bucket count %d", len(limiter.buckets))
	}
}

func TestRateLimitRetryAfterIsBounded(t *testing.T) {
	now := time.Unix(3000, 0)
	h := New(pingRoutes(Options{
		RateLimitRPS:   0.5,
		RateLimitBurst: 1,
		rateLimitNow:   func() time.Time { return now },
	}))
	if rec := serve(h, http.MethodGet, "/v1/ping", nil); rec.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", rec.Code)
	}
	rec := serve(h, http.MethodGet, "/v1/ping", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", rec.Code)
	}
	retry := rec.Header().Get("Retry-After")
	n, err := strconv.Atoi(retry)
	if err != nil || n != 2 {
		t.Fatalf("Retry-After = %q (err=%v), want 2", retry, err)
	}
	if body := rec.Body.String(); !strings.Contains(body, `"code":"rate_limited"`) {
		t.Fatalf("body missing rate_limited code: %s", body)
	}
}
