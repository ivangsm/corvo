// Command corvod runs the Corvo HTTP daemon.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/auditview"
	"github.com/ivangsm/corvo/internal/config"
	"github.com/ivangsm/corvo/internal/contextpack"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
	"github.com/ivangsm/corvo/internal/web"
	"github.com/ivangsm/corvo/internal/work"
)

const (
	startupTimeout    = 15 * time.Second
	shutdownTimeout   = 10 * time.Second
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 1 << 20
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "corvod: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadEnv()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	startupCtx, cancelStartup := context.WithTimeout(context.Background(), startupTimeout)
	defer cancelStartup()

	st, err := store.Open(startupCtx, store.Config{
		URL:       cfg.SurrealURL,
		Username:  cfg.SurrealUsername,
		Password:  cfg.SurrealPassword,
		Namespace: cfg.SurrealNamespace,
		Database:  cfg.SurrealDatabase,
		PoolSize:  cfg.PoolSize,
	})
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Error("close store failed", "error", err)
		}
	}()

	if err := st.Ping(startupCtx); err != nil {
		return fmt.Errorf("ping store: %w", err)
	}
	if err := st.ApplyMigrations(startupCtx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	writer := events.NewWriter()
	identitySvc := identity.New(st, writer)
	memorySvc := memory.New(st, writer)
	retrievalSvc := retrieval.New(st, writer, nil)
	workSvc := work.New(st, writer)
	instructionsSvc := instructions.New(st, writer)
	governanceSvc := governance.New(st, writer)
	learningSvc := learning.New(st, writer)
	contextSvc := contextpack.New(retrievalSvc, instructionsSvc, learningSvc)
	webHandler := web.New(web.Deps{
		Identity:   identitySvc,
		Memory:     memorySvc,
		Retrieval:  retrievalSvc,
		Work:       workSvc,
		Governance: governanceSvc,
		Learning:   learningSvc,
		Audit:      auditview.New(st),
	})
	handler := api.New(api.Options{
		Identity:       identitySvc,
		Memory:         memorySvc,
		Retrieval:      retrievalSvc,
		Work:           workSvc,
		Instructions:   instructionsSvc,
		Governance:     governanceSvc,
		Learning:       learningSvc,
		Context:        contextSvc,
		Store:          st,
		BootstrapToken: cfg.BootstrapToken,
		Logger:         logger,
		Pinger:         st,
		Web:            webHandler,
	})

	// writeTimeout stays bounded for normal responses; long-lived SSE handlers
	// (GET /v1/outbox/stream) clear their own write deadline through
	// http.ResponseController.SetWriteDeadline(time.Time{}).
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	logger.Info("corvod listening",
		"listen_addr", ln.Addr().String(),
		"surreal_namespace", cfg.SurrealNamespace,
		"surreal_database", cfg.SurrealDatabase,
	)

	select {
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("http server: %w", serveErr)
		}
		return nil
	case <-sigCtx.Done():
	}

	logger.Info("corvod shutting down")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if serveErr := <-errCh; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", serveErr)
	}
	return nil
}
