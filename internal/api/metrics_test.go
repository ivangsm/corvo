package api_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/api"
)

func TestMetricsEndpointRequiresAuthentication(t *testing.T) {
	env := newTestEnv(t, nil)

	rec := env.do(http.MethodGet, "/metrics", map[string]string{"X-Request-ID": "req-metrics-missing"}, nil)
	payload := assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "req-metrics-missing")
	if payload.Retryable {
		t.Fatalf("retryable = true, want false")
	}

	rec = env.do(http.MethodGet, "/metrics", map[string]string{
		"Authorization": "Bearer not-a-real-token",
		"X-Request-ID":  "req-metrics-invalid",
	}, nil)
	assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "req-metrics-invalid")
}

func TestMetricsEndpointExposesPrometheusText(t *testing.T) {
	env := newTestEnv(t, nil)
	boot, _ := env.bootstrap("Metrics Org", "Owner", "owner@metrics.example.com")
	token := boot.Token.Plain

	if rec := env.do(http.MethodGet, "/v1/me", authHeaders(token), nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/me status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	rec := env.do(http.MethodGet, "/metrics", authHeaders(token), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want Prometheus text content type", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"# HELP corvo_http_requests_total",
		"# TYPE corvo_http_requests_total counter",
		`corvo_http_requests_total{method="GET",route="GET /v1/me",status="200"} 1`,
		"# TYPE corvo_http_request_duration_seconds histogram",
		`corvo_http_request_duration_seconds_count{method="GET",route="GET /v1/me"} 1`,
		"# TYPE corvo_rate_limit_rejections_total counter",
		"corvo_rate_limit_rejections_total 0",
		"corvo_outbox_sse_subscribers_active 0",
		"corvo_outbox_sse_subscribers_limit 256",
		"# TYPE corvo_runtime_goroutines gauge",
		"# TYPE corvo_runtime_heap_alloc_bytes gauge",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, token) {
		t.Fatalf("metrics leaked bearer token")
	}
}

func TestMetricsEndpointCountsRateLimitedRequests(t *testing.T) {
	env := newTestEnv(t, func(opts *api.Options) {
		opts.RateLimitRPS = 1
		opts.RateLimitBurst = 1
	})
	orgA := env.directOrg("Metrics Limit A")
	orgB := env.directOrg("Metrics Limit B")
	tokenA := orgA.Token.Plain
	tokenB := orgB.Token.Plain

	if rec := env.do(http.MethodGet, "/v1/me", authHeaders(tokenA), nil); rec.Code != http.StatusOK {
		t.Fatalf("first token-a request status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	rec := env.do(http.MethodGet, "/v1/me", authHeaders(tokenA), nil)
	payload := assertError(t, rec, http.StatusTooManyRequests, "rate_limited", "")
	if !payload.Retryable {
		t.Fatalf("rate_limited retryable = false, want true")
	}
	retry, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || retry < 1 {
		t.Fatalf("Retry-After = %q (err=%v), want positive integer", rec.Header().Get("Retry-After"), err)
	}

	metricsRec := env.do(http.MethodGet, "/metrics", authHeaders(tokenB), nil)
	if metricsRec.Code != http.StatusOK {
		t.Fatalf("GET /metrics with token-b status = %d, want 200; body=%s", metricsRec.Code, metricsRec.Body.String())
	}
	body := metricsRec.Body.String()
	for _, want := range []string{
		"corvo_rate_limit_rejections_total 1",
		`corvo_http_requests_total{method="GET",route="rate_limited",status="429"} 1`,
		`corvo_http_requests_total{method="GET",route="GET /v1/me",status="200"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, tokenA) || strings.Contains(body, tokenB) {
		t.Fatalf("metrics leaked bearer token")
	}
}
