// Package httpapi provides the HTTP server foundation shared by Corvo's API
// and web surfaces: health/readiness routes, standardized JSON responses,
// request IDs, panic recovery and request logging.
package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
)

const defaultReadinessTimeout = 2 * time.Second

// Pinger checks whether a backing dependency is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Options configures the HTTP API handler. Zero values select defaults:
// a 2s readiness timeout, no logging, a nil Pinger (which makes /readyz fail
// closed with 503), and rate limits of 500 requests/second with a burst of 2000.
type Options struct {
	Pinger           Pinger
	Logger           *slog.Logger
	ReadinessTimeout time.Duration
	// RateLimitRPS and RateLimitBurst configure the in-memory token bucket
	// limiter. Non-positive values select the defaults (500 RPS, burst 2000).
	RateLimitRPS   float64
	RateLimitBurst int
	// Metrics is the optional metrics registry to populate. Nil creates a new
	// registry owned by the server.
	Metrics *Metrics
	// GaugeCollectors add scrape-time gauges to Metrics.
	GaugeCollectors []GaugeCollector
	// CounterCollectors add scrape-time counter families to Metrics.
	CounterCollectors []CounterCollector
	// RegisterRoutes is called after the built-in health/readiness routes are
	// registered and before the fallback handlers. Extra routes registered here
	// participate in the same request ID, logging, panic recovery and JSON
	// error envelope behavior, including 404 and 405 responses.
	RegisterRoutes func(*http.ServeMux)

	// Test hooks; zero values select production defaults.
	rateLimitNow           func() time.Time
	rateLimitIdleTTL       time.Duration
	rateLimitSweepInterval time.Duration
	rateLimitMaxEntries    int
}

type server struct {
	pinger           Pinger
	logger           *slog.Logger
	readinessTimeout time.Duration
	registerRoutes   func(*http.ServeMux)
	metrics          *Metrics
	limiter          *rateLimiter
}

type statusResponse struct {
	Status string `json:"status"`
}

// New returns the HTTP API handler.
func New(opts Options) http.Handler {
	s := newServer(opts)
	return s.middleware(s.routes())
}

func newServer(opts Options) *server {
	timeout := opts.ReadinessTimeout
	if timeout <= 0 {
		timeout = defaultReadinessTimeout
	}
	rps := opts.RateLimitRPS
	if !(rps > 0) || math.IsInf(rps, 0) {
		rps = defaultRateLimitRPS
	}
	burst := opts.RateLimitBurst
	if burst <= 0 {
		burst = defaultRateLimitBurst
	}
	metrics := opts.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}
	for _, collector := range opts.GaugeCollectors {
		metrics.addGaugeCollector(collector)
	}
	for _, collector := range opts.CounterCollectors {
		metrics.addCounterCollector(collector)
	}
	return &server{
		pinger:           opts.Pinger,
		logger:           opts.Logger,
		readinessTimeout: timeout,
		registerRoutes:   opts.RegisterRoutes,
		metrics:          metrics,
		limiter: newRateLimiter(rateLimitConfig{
			rps:           rps,
			burst:         float64(burst),
			idleTTL:       opts.rateLimitIdleTTL,
			sweepInterval: opts.rateLimitSweepInterval,
			maxEntries:    opts.rateLimitMaxEntries,
			now:           opts.rateLimitNow,
		}),
	}
}

func (s *server) middleware(next http.Handler) http.Handler {
	h := s.rateLimitMiddleware(next)
	h = s.recoverMiddleware(h)
	h = s.metricsMiddleware(h)
	h = s.loggingMiddleware(h)
	return requestIDMiddleware(h)
}

type routeDef struct {
	method  string
	path    string
	handler http.HandlerFunc
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	routes := []routeDef{
		{http.MethodGet, "/healthz", s.handleHealthz},
		{http.MethodGet, "/readyz", s.handleReadyz},
	}
	allowed := make(map[string][]string, len(routes))
	for _, rt := range routes {
		mux.HandleFunc(rt.method+" "+rt.path, rt.handler)
		allowed[rt.path] = append(allowed[rt.path], rt.method)
	}
	for path, methods := range allowed {
		sort.Strings(methods)
		mux.HandleFunc(path, methodNotAllowedHandler(methods))
	}
	if s.registerRoutes != nil {
		s.registerRoutes(mux)
	}
	return fallbackHandler(mux)
}

// fallbackHandler keeps the ServeMux's built-in method matching for routes
// registered by callers while translating its plain-text 404/405 responses
// into the project's JSON error envelope. Routes with a matching method are
// dispatched by the mux itself; paths without a match are probed against the
// mux's own fallback handler so the Allow header and status stay authoritative.
func fallbackHandler(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		pw := &probeWriter{header: make(http.Header)}
		h.ServeHTTP(pw, r)
		if pw.status == 0 {
			pw.status = http.StatusOK
		}
		switch pw.status {
		case http.StatusNotFound:
			notFoundHandler(w, r)
		case http.StatusMethodNotAllowed:
			if allow := pw.header.Get("Allow"); allow != "" {
				w.Header().Set("Allow", allow)
			}
			writeErrorCode(w, r, http.StatusMethodNotAllowed, codeMethodNotAllowed, false, "method not allowed")
		default:
			for k, values := range pw.header {
				for _, v := range values {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(pw.status)
			_, _ = w.Write(pw.body.Bytes())
		}
	})
}

type probeWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (p *probeWriter) Header() http.Header { return p.header }

func (p *probeWriter) WriteHeader(code int) {
	if p.status == 0 {
		p.status = code
	}
}

func (p *probeWriter) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}
	return p.body.Write(b)
}

func (s *server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}

func (s *server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.pinger == nil {
		s.logReadinessFailure(r)
		WriteError(w, r, apperr.Unavailable("service unavailable"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.readinessTimeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- s.pinger.Ping(ctx)
	}()

	select {
	case err := <-done:
		if err == nil {
			WriteJSON(w, http.StatusOK, statusResponse{Status: "ready"})
			return
		}
	case <-ctx.Done():
	}
	s.logReadinessFailure(r)
	WriteError(w, r, apperr.Unavailable("service unavailable"))
}

func (s *server) logReadinessFailure(r *http.Request) {
	if s.logger != nil {
		s.logger.Warn("readiness check failed", "request_id", RequestID(r.Context()))
	}
}

func notFoundHandler(w http.ResponseWriter, r *http.Request) {
	WriteError(w, r, apperr.NotFound("not found"))
}

func methodNotAllowedHandler(methods []string) http.HandlerFunc {
	allow := strings.Join(methods, ", ")
	return func(w http.ResponseWriter, r *http.Request) {
		if allow != "" {
			w.Header().Set("Allow", allow)
		}
		writeErrorCode(w, r, http.StatusMethodNotAllowed, codeMethodNotAllowed, false, "method not allowed")
	}
}
