// Package api implements Corvo's versioned HTTP API on top of the shared
// httpapi foundation and the identity domain service.
package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"time"

	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
)

// Options configures the Corvo API handler.
type Options struct {
	// Identity is the identity domain service backing the API. A nil service
	// fails closed with 503 on identity-backed routes.
	Identity *identity.Service
	// BootstrapToken is the shared secret that authorizes POST /v1/bootstrap.
	// An empty value disables bootstrap (503) rather than bypassing auth.
	BootstrapToken string
	// Logger receives the shared HTTP request log. Nil disables logging.
	Logger *slog.Logger
	// Pinger backs GET /readyz. Nil makes readiness fail closed with 503.
	Pinger httpapi.Pinger
	// ReadinessTimeout bounds GET /readyz. Zero selects the httpapi default.
	ReadinessTimeout time.Duration
}

type server struct {
	identity            *identity.Service
	bootstrapDigest     [sha256.Size]byte
	bootstrapConfigured bool
}

// New returns the Corvo HTTP API handler with health/readiness and identity
// routes mounted.
func New(opts Options) http.Handler {
	s := &server{
		identity:            opts.Identity,
		bootstrapDigest:     sha256.Sum256([]byte(opts.BootstrapToken)),
		bootstrapConfigured: opts.BootstrapToken != "",
	}
	return httpapi.New(httpapi.Options{
		Pinger:           opts.Pinger,
		Logger:           opts.Logger,
		ReadinessTimeout: opts.ReadinessTimeout,
		RegisterRoutes:   s.registerRoutes,
	})
}

func (s *server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/bootstrap", s.handleBootstrap)
	mux.HandleFunc("GET /v1/me", s.authenticated(s.handleMe))
	mux.HandleFunc("POST /v1/workspaces", s.authenticated(s.handleCreateWorkspace))
	mux.HandleFunc("POST /v1/projects", s.authenticated(s.handleCreateProject))
	mux.HandleFunc("GET /v1/projects", s.authenticated(s.handleListProjects))
	mux.HandleFunc("POST /v1/principals", s.authenticated(s.handleCreatePrincipal))
	mux.HandleFunc("POST /v1/principals/{principal_id}/tokens", s.authenticated(s.handleIssueToken))
	mux.HandleFunc("DELETE /v1/tokens/{token_id}", s.authenticated(s.handleRevokeToken))
}

func (s *server) verifyBootstrapToken(provided string) bool {
	digest := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(digest[:], s.bootstrapDigest[:]) == 1
}
