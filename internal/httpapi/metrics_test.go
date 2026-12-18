package httpapi

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestMetricsPrometheusFormatEscapingAndZeroState(t *testing.T) {
	m := NewMetrics()
	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	body := buf.String()
	for _, want := range []string{
		"# HELP corvo_http_requests_total Total HTTP requests handled.",
		"# TYPE corvo_http_requests_total counter",
		"# TYPE corvo_http_request_duration_seconds histogram",
		"# TYPE corvo_rate_limit_rejections_total counter",
		"corvo_rate_limit_rejections_total 0",
		"# TYPE corvo_runtime_goroutines gauge",
		"corvo_runtime_goroutines ",
		"# TYPE corvo_runtime_heap_alloc_bytes gauge",
		"corvo_runtime_heap_alloc_bytes ",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("zero-state metrics missing %q:\n%s", want, body)
		}
	}

	m.addGaugeCollector(GaugeCollector{
		Name:  "corvo_test_gauge",
		Help:  "line1\\line2\nline3",
		Value: func() float64 { return 7 },
	})
	m.observeHTTP("GET", "GET /v1/weird\"path\\x\nnext", http.StatusOK, 2*time.Millisecond)
	m.observeHTTP("BREW", "GET /v1/weird\"path\\x\nnext", http.StatusTooManyRequests, 3*time.Second)
	m.recordRateLimitRejected()
	buf.Reset()
	m.WritePrometheus(&buf)
	body = buf.String()

	routeLabel := `route="GET /v1/weird\"path\\x\nnext"`
	for _, want := range []string{
		`corvo_http_requests_total{method="GET",` + routeLabel + `,status="200"} 1`,
		`corvo_http_requests_total{method="OTHER",` + routeLabel + `,status="429"} 1`,
		`corvo_http_request_duration_seconds_bucket{method="GET",` + routeLabel + `,le="0.005"} 1`,
		`corvo_http_request_duration_seconds_bucket{method="GET",` + routeLabel + `,le="+Inf"} 1`,
		`corvo_http_request_duration_seconds_bucket{method="OTHER",` + routeLabel + `,le="2.5"} 0`,
		`corvo_http_request_duration_seconds_bucket{method="OTHER",` + routeLabel + `,le="5"} 1`,
		`corvo_http_request_duration_seconds_count{method="GET",` + routeLabel + `} 1`,
		`corvo_rate_limit_rejections_total 1`,
		`# HELP corvo_test_gauge line1\\line2\nline3`,
		`# TYPE corvo_test_gauge gauge`,
		`corvo_test_gauge 7`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("rendered metrics missing %q:\n%s", want, body)
		}
	}
}

func TestMetricsMiddlewareRecordsNormalAndRateLimitedRequests(t *testing.T) {
	now := time.Unix(4000, 0)
	m := NewMetrics()
	h := New(Options{
		RateLimitRPS:   1,
		RateLimitBurst: 1,
		rateLimitNow:   func() time.Time { return now },
		Metrics:        m,
		RegisterRoutes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /v1/things/{thing_id}", func(w http.ResponseWriter, r *http.Request) {
				WriteJSON(w, http.StatusOK, map[string]string{"id": r.PathValue("thing_id")})
			})
		},
	})

	if rec := serve(h, http.MethodGet, "/v1/ping", nil); rec.Code != http.StatusNotFound {
		// Unknown route is still counted and still consumes a token.
		t.Fatalf("missing route status = %d, want 404", rec.Code)
	}
	now = now.Add(2 * time.Second)
	if rec := serve(h, http.MethodGet, "/v1/things/secret-id-123", nil); rec.Code != http.StatusOK {
		t.Fatalf("thing request status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec := serve(h, http.MethodGet, "/v1/things/secret-id-123", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second thing request status = %d, want 429", rec.Code)
	}

	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	body := buf.String()
	for _, want := range []string{
		`corvo_http_requests_total{method="GET",route="GET /v1/things/{thing_id}",status="200"} 1`,
		`corvo_http_requests_total{method="GET",route="rate_limited",status="429"} 1`,
		`corvo_rate_limit_rejections_total 1`,
		`corvo_http_request_duration_seconds_count{method="GET",route="GET /v1/things/{thing_id}"} 1`,
		`corvo_http_requests_total{method="GET",route="unmatched",status="404"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "secret-id-123") {
		t.Fatalf("metrics leaked raw path ID:\n%s", body)
	}
}
