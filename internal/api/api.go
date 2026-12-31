// Package api implements Corvo's versioned HTTP API on top of the shared
// httpapi foundation and the domain services.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"time"

	"github.com/ivangsm/corvo/internal/backup"
	"github.com/ivangsm/corvo/internal/contextpack"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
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
	// Backup is the optional SurrealDB backup service. Nil or a disabled
	// service makes POST /v1/admin/backups fail closed with 503.
	Backup *backup.Service
	// BootstrapToken is the shared secret that authorizes POST /v1/bootstrap.
	// An empty value disables bootstrap (503) rather than bypassing auth.
	BootstrapToken string
	// Logger receives the shared HTTP request log. Nil disables logging.
	Logger *slog.Logger
	// RateLimitRPS and RateLimitBurst configure the in-memory HTTP token
	// bucket limiter. Non-positive values select httpapi defaults (500 RPS,
	// burst 2000).
	RateLimitRPS   float64
	RateLimitBurst int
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
	// OutboxStreamAuthRevalidateInterval bounds how often an open
	// GET /v1/outbox/stream revalidates that its bearer token and principal
	// remain active. Non-positive values select the 5s default.
	OutboxStreamAuthRevalidateInterval time.Duration
	// ShutdownCtx is canceled when graceful shutdown begins. Open SSE streams
	// observe it and exit cleanly so http.Server.Shutdown does not block until
	// its timeout.
	ShutdownCtx context.Context
	// SPA is the optional single-page application panel handler served under
	// /app/. When non-nil it is mounted under /app/ (the handler itself
	// redirects /app to /app/ with 307), legacy panel URLs (/, /panel, /login)
	// redirect to /app/ with 302, and health/readiness and /v1/* routes are
	// unaffected. When nil no panel routes are mounted.
	SPA http.Handler
}

type server struct {
	identity                           *identity.Service
	memory                             *memory.Service
	retrieval                          *retrieval.Service
	work                               *work.Service
	instructions                       *instructions.Service
	governance                         *governance.Service
	learning                           *learning.Service
	context                            *contextpack.Service
	store                              *store.Store
	backup                             *backup.Service
	logger                             *slog.Logger
	bootstrapDigest                    [sha256.Size]byte
	bootstrapConfigured                bool
	outboxStreamPollInterval           time.Duration
	outboxStreamHeartbeatInterval      time.Duration
	outboxStreamAuthRevalidateInterval time.Duration
	outboxHub                          *outboxHub
	shutdownCtx                        context.Context
	spa                                http.Handler
	metrics                            *httpapi.Metrics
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
	authRevalidateInterval := opts.OutboxStreamAuthRevalidateInterval
	if authRevalidateInterval <= 0 {
		authRevalidateInterval = defaultOutboxStreamAuthRevalidateInterval
	}
	s := &server{
		identity:                           opts.Identity,
		memory:                             opts.Memory,
		retrieval:                          opts.Retrieval,
		work:                               opts.Work,
		instructions:                       opts.Instructions,
		governance:                         opts.Governance,
		learning:                           opts.Learning,
		context:                            opts.Context,
		store:                              opts.Store,
		backup:                             opts.Backup,
		logger:                             opts.Logger,
		bootstrapDigest:                    sha256.Sum256([]byte(opts.BootstrapToken)),
		bootstrapConfigured:                opts.BootstrapToken != "",
		outboxStreamPollInterval:           pollInterval,
		outboxStreamHeartbeatInterval:      heartbeatInterval,
		outboxStreamAuthRevalidateInterval: authRevalidateInterval,
		shutdownCtx:                        opts.ShutdownCtx,
		spa:                                opts.SPA,
	}
	s.metrics = httpapi.NewMetrics()
	s.outboxHub = newOutboxHub(s)
	gaugeCollectors := []httpapi.GaugeCollector{
		{
			Name:  "corvo_outbox_sse_subscribers_active",
			Help:  "Current number of active SSE outbox stream subscribers.",
			Value: func() float64 { return float64(s.outboxHub.totalSubscribers()) },
		},
		{
			Name:  "corvo_outbox_sse_subscribers_limit",
			Help:  "Maximum SSE outbox stream subscribers per organization.",
			Value: func() float64 { return float64(maxOutboxStreamSubscribersPerOrg) },
		},
		{
			Name: "corvo_backup_enabled",
			Help: "Whether automated backups are enabled (1) or disabled (0).",
			Value: func() float64 {
				if s.backup != nil && s.backup.Enabled() {
					return 1
				}
				return 0
			},
		},
		{
			Name: "corvo_backup_last_success_timestamp_seconds",
			Help: "Unix timestamp of the last successful backup, or 0 if none.",
			Value: func() float64 {
				if s.backup == nil {
					return 0
				}
				ts := s.backup.Stats().LastSuccess
				if ts.IsZero() {
					return 0
				}
				return float64(ts.Unix())
			},
		},
		{
			Name: "corvo_backup_last_attempt_timestamp_seconds",
			Help: "Unix timestamp of the last completed backup attempt, or 0 if none.",
			Value: func() float64 {
				if s.backup == nil {
					return 0
				}
				ts := s.backup.Stats().LastAttempt
				if ts.IsZero() {
					return 0
				}
				return float64(ts.Unix())
			},
		},
		{
			Name: "corvo_backup_last_size_bytes",
			Help: "Size in bytes of the last successful backup archive.",
			Value: func() float64 {
				if s.backup == nil {
					return 0
				}
				return float64(s.backup.Stats().LastBytes)
			},
		},
	}
	counterCollectors := []httpapi.CounterCollector{
		{
			Name: "corvo_backup_runs_total",
			Help: "Total backup attempts by result.",
			Samples: func() []httpapi.CounterSample {
				var success, failure uint64
				if s.backup != nil {
					stats := s.backup.Stats()
					success = stats.RunsSuccess
					failure = stats.RunsFailure
				}
				return []httpapi.CounterSample{
					{Labels: map[string]string{"result": "success"}, Value: success},
					{Labels: map[string]string{"result": "failure"}, Value: failure},
				}
			},
		},
	}
	return httpapi.New(httpapi.Options{
		Pinger:            opts.Pinger,
		Logger:            opts.Logger,
		ReadinessTimeout:  opts.ReadinessTimeout,
		RateLimitRPS:      opts.RateLimitRPS,
		RateLimitBurst:    opts.RateLimitBurst,
		Metrics:           s.metrics,
		GaugeCollectors:   gaugeCollectors,
		CounterCollectors: counterCollectors,
		RegisterRoutes:    s.registerRoutes,
	})
}

func (s *server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /metrics", s.authenticated(s.handleMetrics))
	mux.HandleFunc("POST /v1/bootstrap", s.handleBootstrap)
	mux.HandleFunc("POST /v1/session", s.handleCreateSession)
	mux.HandleFunc("GET /v1/session", s.authenticated(s.handleGetSession))
	mux.HandleFunc("DELETE /v1/session", s.authenticated(s.handleDeleteSession))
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
	mux.HandleFunc("PUT /v1/tokens/{token_id}/scopes", s.authenticated(s.handleUpdateTokenScopes))

	// Memory, graph, retrieval.
	mux.HandleFunc("POST /v1/projects/{project_id}/memories", s.authenticated(s.scopedProjectWrite(s.handleStoreMemory)))
	mux.HandleFunc("GET /v1/projects/{project_id}/memories", s.authenticated(s.scopedProjectRead(s.handleListMemories)))
	mux.HandleFunc("GET /v1/projects/{project_id}/memories/by-key", s.authenticated(s.scopedProjectRead(s.handleGetMemory)))
	mux.HandleFunc("GET /v1/projects/{project_id}/memories/history", s.authenticated(s.scopedProjectRead(s.handleMemoryHistory)))
	mux.HandleFunc("POST /v1/projects/{project_id}/memories/archive", s.authenticated(s.scopedProjectWrite(s.handleArchiveMemory)))
	mux.HandleFunc("POST /v1/projects/{project_id}/memories/restore", s.authenticated(s.scopedProjectWrite(s.handleRestoreMemory)))
	mux.HandleFunc("POST /v1/projects/{project_id}/memories/index", s.authenticated(s.scopedProjectWrite(s.handleIndexMemory)))
	mux.HandleFunc("POST /v1/projects/{project_id}/graph/edges", s.authenticated(s.scopedProjectWrite(s.handleLinkEdge)))
	mux.HandleFunc("DELETE /v1/projects/{project_id}/graph/edges/{edge_id}", s.authenticated(s.scopedProjectWrite(s.handleRetireEdge)))
	mux.HandleFunc("GET /v1/projects/{project_id}/graph/traverse", s.authenticated(s.scopedProjectRead(s.handleTraverseGraph)))
	mux.HandleFunc("POST /v1/projects/{project_id}/search", s.authenticated(s.scopedProjectRead(s.handleSearch)))
	mux.HandleFunc("POST /v1/projects/{project_id}/context", s.authenticated(s.scopedProjectRead(s.handleContextPack)))

	// Work.
	mux.HandleFunc("PUT /v1/projects/{project_id}/workflow", s.authenticated(s.scopedProjectWrite(s.handleUpsertWorkflow)))
	mux.HandleFunc("GET /v1/projects/{project_id}/workflow", s.authenticated(s.scopedProjectRead(s.handleGetWorkflow)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks", s.authenticated(s.scopedProjectWrite(s.handleCreateTask)))
	mux.HandleFunc("PUT /v1/projects/{project_id}/tasks/order", s.authenticated(s.scopedProjectWrite(s.handleReorderTasks)))
	mux.HandleFunc("PATCH /v1/projects/{project_id}/tasks/{task_id}", s.authenticated(s.scopedProjectWrite(s.handleUpdateTask)))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks/{task_id}/comments", s.authenticated(s.scopedProjectRead(s.handleListTaskComments)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/comments", s.authenticated(s.scopedProjectWrite(s.handleAddTaskComment)))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks/{task_id}/activity", s.authenticated(s.scopedProjectRead(s.handleListTaskActivity)))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks/{task_id}/time-entries", s.authenticated(s.scopedProjectRead(s.handleListTaskTimeEntries)))
	mux.HandleFunc("GET /v1/projects/{project_id}/activity", s.authenticated(s.scopedProjectRead(s.handleProjectActivity)))
	mux.HandleFunc("GET /v1/projects/{project_id}/tags", s.authenticated(s.scopedProjectRead(s.handleListTaskTags)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tags", s.authenticated(s.scopedProjectWrite(s.handleCreateTaskTag)))
	mux.HandleFunc("PATCH /v1/projects/{project_id}/tags/{tag_id}", s.authenticated(s.scopedProjectWrite(s.handleUpdateTaskTag)))
	mux.HandleFunc("DELETE /v1/projects/{project_id}/tags/{tag_id}", s.authenticated(s.scopedProjectWrite(s.handleDeleteTaskTag)))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks", s.authenticated(s.scopedProjectRead(s.handleListTasks)))
	mux.HandleFunc("GET /v1/projects/{project_id}/tasks/{task_id}", s.authenticated(s.scopedProjectRead(s.handleGetTask)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/claim", s.authenticated(s.scopedProjectWrite(s.handleClaimTask)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/lease/renew", s.authenticated(s.scopedProjectWrite(s.handleRenewLease)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/transition", s.authenticated(s.scopedProjectWrite(s.handleTransitionTask)))
	mux.HandleFunc("POST /v1/projects/{project_id}/tasks/{task_id}/handoffs", s.authenticated(s.scopedProjectWrite(s.handleRecordHandoff)))
	mux.HandleFunc("POST /v1/projects/{project_id}/time-entries", s.authenticated(s.scopedProjectWrite(s.handleAddTimeEntry)))
	mux.HandleFunc("POST /v1/projects/{project_id}/timers/start", s.authenticated(s.scopedProjectWrite(s.handleStartTimer)))
	mux.HandleFunc("POST /v1/projects/{project_id}/timers/{entry_id}/stop", s.authenticated(s.scopedProjectWrite(s.handleStopTimer)))
	mux.HandleFunc("GET /v1/projects/{project_id}/stats", s.authenticated(s.scopedProjectRead(s.handleProjectStats)))

	// Context bundles, audit, outbox.
	mux.HandleFunc("POST /v1/projects/{project_id}/context-bundle", s.authenticated(s.scopedProjectRead(s.handleContextBundle)))
	mux.HandleFunc("GET /v1/projects/{project_id}/audit", s.authenticated(s.scopedProjectRead(s.handleListAuditEvents)))
	mux.HandleFunc("POST /v1/projects/{project_id}/audit/verify", s.authenticated(s.scopedProjectRead(s.handleVerifyAuditChain)))
	mux.HandleFunc("GET /v1/outbox", s.authenticated(s.handleListOutboxEvents))
	mux.HandleFunc("GET /v1/outbox/stream", s.authenticated(s.handleStreamOutboxEvents))
	mux.HandleFunc("POST /v1/admin/backups", s.authenticated(s.handleTriggerBackup))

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
	mux.HandleFunc("POST /v1/projects/{project_id}/captures", s.authenticated(s.scopedProjectWrite(s.handleRecordCapture)))
	mux.HandleFunc("GET /v1/projects/{project_id}/captures", s.authenticated(s.scopedProjectRead(s.handleListCaptureEvents)))
	mux.HandleFunc("POST /v1/projects/{project_id}/feedback", s.authenticated(s.scopedProjectWrite(s.handleRecordFeedback)))
	mux.HandleFunc("GET /v1/projects/{project_id}/feedback", s.authenticated(s.scopedProjectRead(s.handleListFeedback)))
	mux.HandleFunc("POST /v1/projects/{project_id}/mistakes", s.authenticated(s.scopedProjectWrite(s.handleRecordMistake)))
	mux.HandleFunc("GET /v1/projects/{project_id}/mistakes", s.authenticated(s.scopedProjectRead(s.handleListMistakes)))
	mux.HandleFunc("PATCH /v1/mistakes/{mistake_id}/status", s.authenticated(s.handleUpdateMistakeStatus))
	mux.HandleFunc("POST /v1/projects/{project_id}/lessons", s.authenticated(s.scopedProjectWrite(s.handleProposeLesson)))
	mux.HandleFunc("POST /v1/lessons/{lesson_id}/review", s.authenticated(s.handleReviewLesson))
	mux.HandleFunc("GET /v1/lessons/active", s.authenticated(s.handleListActiveLessons))
	mux.HandleFunc("GET /v1/lessons/proposed", s.authenticated(s.handleListProposedLessons))
	mux.HandleFunc("POST /v1/lessons/{lesson_id}/retire", s.authenticated(s.handleRetireLesson))

	if s.spa != nil {
		s.registerSPARoutes(mux)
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
