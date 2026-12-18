// Package api implements Corvo's versioned HTTP API on top of the shared
// httpapi foundation and the domain services.
package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"time"

	"github.com/ivangsm/corvo/internal/contextpack"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
	"github.com/ivangsm/corvo/internal/web"
	"github.com/ivangsm/corvo/internal/work"
)

// Options configures the Corvo API handler.
type Options struct {
	// Identity is the identity domain service backing the API. A nil service
	// fails closed with 503 on identity-backed routes.
	Identity *identity.Service
	// Memory is the versioned memory and evidence graph service. A nil service
	// fails closed with 503 on its routes.
	Memory *memory.Service
	// Retrieval is the indexing, search, and context pack service. A nil
	// service fails closed with 503 on its routes.
	Retrieval *retrieval.Service
	// Work is the workflow, task, handoff, time, and stats service. A nil
	// service fails closed with 503 on its routes.
	Work *work.Service
	// Instructions is the prioritized instructions service. A nil service
	// fails closed with 503 on its routes.
	Instructions *instructions.Service
	// Governance is the conflict and confirmation service. A nil service fails
	// closed with 503 on its routes.
	Governance *governance.Service
	// Learning is the capture, feedback, mistake, and lesson service. A nil
	// service fails closed with 503 on its routes.
	Learning *learning.Service
	// Context is the budgeted context bundle composer. A nil service fails
	// closed with 503 on its route.
	Context *contextpack.Service
	// Store backs audit chain inspection/verification and outbox reading. A
	// nil store fails closed with 503 on its routes.
	Store *store.Store
	// BootstrapToken is the shared secret that authorizes POST /v1/bootstrap.
	// An empty value disables bootstrap (503) rather than bypassing auth.
	BootstrapToken string
	// Logger receives the shared HTTP request log. Nil disables logging.
	Logger *slog.Logger
	// Pinger backs GET /readyz. Nil makes readiness fail closed with 503.
	Pinger httpapi.Pinger
	// ReadinessTimeout bounds GET /readyz. Zero selects the httpapi default.
	ReadinessTimeout time.Duration
	// OutboxStreamPollInterval bounds how often GET /v1/outbox/stream polls the
	// durable outbox for new events. Non-positive values select the 500ms
	// default.
	OutboxStreamPollInterval time.Duration
	// OutboxStreamHeartbeatInterval is the idle interval after which
	// GET /v1/outbox/stream emits an SSE heartbeat comment when no events have
	// been written. Non-positive values select the 15s default.
	OutboxStreamHeartbeatInterval time.Duration
	// Web is the optional server-rendered web panel handler. When nil no panel
	// routes are mounted; health/readiness and /v1/* routes are unaffected.
	Web *web.Handler
	// SPA is the optional single-page application panel handler served under
	// /app/. When non-nil it is mounted under /app/, legacy panel URLs (/,
	// /panel, /login) redirect to /app/ with 302, and health/readiness and
	// /v1/* routes are unaffected.
	SPA http.Handler
}

type server struct {
	identity                      *identity.Service
	memory                        *memory.Service
	retrieval                     *retrieval.Service
	work                          *work.Service
	instructions                  *instructions.Service
	governance                    *governance.Service
	learning                      *learning.Service
	context                       *contextpack.Service
	store                         *store.Store
	logger                        *slog.Logger
	bootstrapDigest               [sha256.Size]byte
	bootstrapConfigured           bool
	outboxStreamPollInterval      time.Duration
	outboxStreamHeartbeatInterval time.Duration
	web                           *web.Handler
	spa                           http.Handler
}

// New returns the Corvo HTTP API handler with health/readiness and all domain
// routes mounted.
func New(opts Options) http.Handler {
	pollInterval := opts.OutboxStreamPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultOutboxStreamPollInterval
	}
	heartbeatInterval := opts.OutboxStreamHeartbeatInterval
	if heartbeatInterval <= 0 {
		heartbeatInterval = defaultOutboxStreamHeartbeatInterval
	}
	s := &server{
		identity:                      opts.Identity,
		memory:                        opts.Memory,
		retrieval:                     opts.Retrieval,
		work:                          opts.Work,
		instructions:                  opts.Instructions,
		governance:                    opts.Governance,
		learning:                      opts.Learning,
		context:                       opts.Context,
		store:                         opts.Store,
		logger:                        opts.Logger,
		bootstrapDigest:               sha256.Sum256([]byte(opts.BootstrapToken)),
		bootstrapConfigured:           opts.BootstrapToken != "",
		outboxStreamPollInterval:      pollInterval,
		outboxStreamHeartbeatInterval: heartbeatInterval,
		web:                           opts.Web,
		spa:                           opts.SPA,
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
	mux.HandleFunc("GET /v1/workspaces", s.authenticated(s.handleListWorkspaces))
	mux.HandleFunc("POST /v1/projects", s.authenticated(s.handleCreateProject))
	mux.HandleFunc("GET /v1/projects", s.authenticated(s.handleListProjects))
	mux.HandleFunc("POST /v1/principals", s.authenticated(s.handleCreatePrincipal))
	mux.HandleFunc("GET /v1/principals", s.authenticated(s.handleListPrincipals))
	mux.HandleFunc("POST /v1/principals/{principal_id}/tokens", s.authenticated(s.handleIssueToken))
	mux.HandleFunc("GET /v1/tokens", s.authenticated(s.handleListTokens))
	mux.HandleFunc("DELETE /v1/tokens/{token_id}", s.authenticated(s.handleRevokeToken))

	// Memory, graph, retrieval.
	mux.HandleFunc("POST /v1/projects/{project_id}/memories", s.authenticated(s.handleStoreMemory))
	mux.HandleFunc("GET /v1/projects/{project_id}/memories", s.authenticated(s.handleListMemories))
	mux.HandleFunc("GET /v1/projects/{project_id}/memories/by-key", s.authenticated(s.handleGetMemory))
	mux.HandleFunc("GET /v1/projects/{project_id}/memories/history", s.authenticated(s.handleMemoryHistory))
	mux.HandleFunc("POST /v1/projects/{project_id}/memories/archive", s.authenticated(s.handleArchiveMemory))
	mux.HandleFunc("POST /v1/projects/{project_id}/memories/restore", s.authenticated(s.handleRestoreMemory))
	mux.HandleFunc("POST /v1/projects/{project_id}/memories/index", s.authenticated(s.handleIndexMemory))
	mux.HandleFunc("POST /v1/projects/{project_id}/graph/edges", s.authenticated(s.handleLinkEdge))
	mux.HandleFunc("DELETE /v1/projects/{project_id}/graph/edges/{edge_id}", s.authenticated(s.handleRetireEdge))
	mux.HandleFunc("GET /v1/projects/{project_id}/graph/traverse", s.authenticated(s.handleTraverseGraph))
	mux.HandleFunc("POST /v1/projects/{project_id}/search", s.authenticated(s.handleSearch))
	mux.HandleFunc("POST /v1/projects/{project_id}/context", s.authenticated(s.handleContextPack))

	// Work.
	mux.HandleFunc("PUT /v1/projects/{project_id}/workflow", s.authenticated(s.handleUpsertWorkflow))
	mux.HandleFunc("GET /v1/projects/{project_id}/workflow", s.authenticated(s.handleGetWorkflow))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks", s.authenticated(s.handleCreateTask))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks", s.authenticated(s.handleListTasks))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks/{task_id}", s.authenticated(s.handleGetTask))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/claim", s.authenticated(s.handleClaimTask))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/lease/renew", s.authenticated(s.handleRenewLease))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/transition", s.authenticated(s.handleTransitionTask))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/handoffs", s.authenticated(s.handleRecordHandoff))
	mux.HandleFunc("POST /v1/projects/{project_id}/time-entries", s.authenticated(s.handleAddTimeEntry))
	mux.HandleFunc("POST /v1/projects/{project_id}/timers/start", s.authenticated(s.handleStartTimer))
	mux.HandleFunc("POST /v1/projects/{project_id}/timers/{entry_id}/stop", s.authenticated(s.handleStopTimer))
	mux.HandleFunc("GET /v1/projects/{project_id}/stats", s.authenticated(s.handleProjectStats))

	// Context bundles, audit, outbox.
	mux.HandleFunc("POST /v1/projects/{project_id}/context-bundle", s.authenticated(s.handleContextBundle))
	mux.HandleFunc("GET /v1/projects/{project_id}/audit", s.authenticated(s.handleListAuditEvents))
	mux.HandleFunc("POST /v1/projects/{project_id}/audit/verify", s.authenticated(s.handleVerifyAuditChain))
	mux.HandleFunc("GET /v1/outbox", s.authenticated(s.handleListOutboxEvents))
	mux.HandleFunc("GET /v1/outbox/stream", s.authenticated(s.handleStreamOutboxEvents))

	// Instructions.
	mux.HandleFunc("POST /v1/instructions", s.authenticated(s.handleCreateInstruction))
	mux.HandleFunc("PUT /v1/instructions/{instruction_id}", s.authenticated(s.handleUpdateInstruction))
	mux.HandleFunc("GET /v1/instructions/effective", s.authenticated(s.handleListEffectiveInstructions))
	mux.HandleFunc("POST /v1/instructions/{instruction_id}/ack", s.authenticated(s.handleAcknowledgeInstruction))

	// Governance.
	mux.HandleFunc("POST /v1/conflicts", s.authenticated(s.handleOpenConflict))
	mux.HandleFunc("POST /v1/conflicts/{conflict_id}/resolve", s.authenticated(s.handleResolveConflict))
	mux.HandleFunc("GET /v1/conflicts", s.authenticated(s.handleListPendingConflicts))
	mux.HandleFunc("POST /v1/confirmations", s.authenticated(s.handleRequestConfirmation))
	mux.HandleFunc("POST /v1/confirmations/{confirmation_id}/decision", s.authenticated(s.handleDecideConfirmation))
	mux.HandleFunc("POST /v1/confirmations/{confirmation_id}/review", s.authenticated(s.handleReviewConfirmation))
	mux.HandleFunc("GET /v1/confirmations/review-queue", s.authenticated(s.handleListReviewQueue))
	mux.HandleFunc("GET /v1/confirmations/pending", s.authenticated(s.handleListPendingConfirmations))

	// Learning.
	mux.HandleFunc("POST /v1/projects/{project_id}/captures", s.authenticated(s.handleRecordCapture))
	mux.HandleFunc("GET /v1/projects/{project_id}/captures", s.authenticated(s.handleListCaptureEvents))
	mux.HandleFunc("POST /v1/projects/{project_id}/feedback", s.authenticated(s.handleRecordFeedback))
	mux.HandleFunc("POST /v1/projects/{project_id}/mistakes", s.authenticated(s.handleRecordMistake))
	mux.HandleFunc("PATCH /v1/mistakes/{mistake_id}/status", s.authenticated(s.handleUpdateMistakeStatus))
	mux.HandleFunc("POST /v1/projects/{project_id}/lessons", s.authenticated(s.handleProposeLesson))
	mux.HandleFunc("POST /v1/lessons/{lesson_id}/review", s.authenticated(s.handleReviewLesson))
	mux.HandleFunc("GET /v1/lessons/active", s.authenticated(s.handleListActiveLessons))
	mux.HandleFunc("GET /v1/lessons/proposed", s.authenticated(s.handleListProposedLessons))
	mux.HandleFunc("POST /v1/lessons/{lesson_id}/retire", s.authenticated(s.handleRetireLesson))

	if s.spa != nil {
		s.registerSPARoutes(mux)
	}
	if s.web != nil {
		s.web.RegisterRoutes(mux)
	}
}

// registerSPARoutes mounts the SPA handler under /app/ and redirects legacy
// panel entry points to it. The root pattern is exact (GET /{$}) so unknown
// API paths still fall through to the JSON 404/405 handling.
func (s *server) registerSPARoutes(mux *http.ServeMux) {
	mux.Handle("GET /app/", s.spa)
	mux.Handle("GET /app", s.spa)
	redirectToSPA := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/", http.StatusFound)
	}
	mux.HandleFunc("GET /{$}", redirectToSPA)
	mux.HandleFunc("GET /panel", redirectToSPA)
	mux.HandleFunc("GET /login", redirectToSPA)
}

func (s *server) verifyBootstrapToken(provided string) bool {
	digest := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(digest[:], s.bootstrapDigest[:]) == 1
}
