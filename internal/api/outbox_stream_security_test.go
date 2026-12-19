package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/identity"
)

func TestOutboxStreamRevokedTokenClosesStream(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Revoke")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	meRec := env.doWithToken(http.MethodGet, "/v1/me", fx.Token, nil)
	me := decodeBodyAt[struct {
		Token identity.TokenMetadata `json:"token"`
	}](t, meRec, http.StatusOK)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)

	revoke := env.doWithToken(http.MethodDelete, "/v1/tokens/"+me.Token.ID, fx.Token, nil)
	assertStatus(t, revoke, http.StatusNoContent)

	frame := stream.next(t, 2*time.Second)
	if frame.Event != "error" || !strings.Contains(frame.Data, `"code":"unauthenticated"`) {
		t.Fatalf("revoked stream frame = %+v, want unauthenticated error event", frame)
	}
	stream.expectClosed(t, 2*time.Second)
}

func TestOutboxStreamClosesAtTokenExpiry(t *testing.T) {
	env := newTestEnv(t, func(opts *api.Options) {
		opts.OutboxStreamPollInterval = 10 * time.Millisecond
		opts.OutboxStreamHeartbeatInterval = 10 * time.Second
		opts.OutboxStreamAuthRevalidateInterval = 10 * time.Second
	})
	fx := env.newProjectFixture("Stream Expiry")
	expiresAt := time.Now().UTC().Add(700 * time.Millisecond).Format(time.RFC3339Nano)
	issueRec := env.doWithToken(http.MethodPost, "/v1/principals/"+fx.Owner.ID+"/tokens", fx.Token, map[string]any{
		"label":      "short-lived stream",
		"expires_at": expiresAt,
	})
	issued := decodeBodyAt[identity.IssuedToken](t, issueRec, http.StatusCreated)

	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)
	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", issued.Plain, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)
	stream.expectClosed(t, 3*time.Second)
}

func TestOutboxStreamClosesOnShutdown(t *testing.T) {
	shutdownCtx, cancelShutdown := context.WithCancel(context.Background())
	defer cancelShutdown()

	env := newTestEnv(t, func(opts *api.Options) {
		opts.OutboxStreamPollInterval = 10 * time.Millisecond
		opts.OutboxStreamHeartbeatInterval = 10 * time.Second
		opts.OutboxStreamAuthRevalidateInterval = 10 * time.Second
		opts.ShutdownCtx = shutdownCtx
	})
	fx := env.newProjectFixture("Stream Shutdown")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)

	start := time.Now()
	cancelShutdown()
	stream.expectClosed(t, 2*time.Second)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("shutdown stream close took %s", elapsed)
	}
	shutdownHTTPCtx, cancelHTTP := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelHTTP()
	if err := srv.Config.Shutdown(shutdownHTTPCtx); err != nil {
		t.Fatalf("http server shutdown blocked on SSE stream: %v", err)
	}
}

func TestOutboxStreamUnscopedTokenClosesWhenScopesAreRestricted(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Scope Restrict")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	issueRec := env.doWithToken(http.MethodPost, "/v1/principals/"+fx.Owner.ID+"/tokens", fx.Token, map[string]any{
		"label": "org-stream",
	})
	issued := decodeBodyAt[identity.IssuedToken](t, issueRec, http.StatusCreated)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", issued.Plain, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)

	updateRec := env.doWithToken(http.MethodPut, "/v1/tokens/"+issued.Token.ID+"/scopes", fx.Token, map[string]any{
		"scopes": []map[string]any{
			{"type": "project", "id": fx.Project.ID, "access": "read"},
		},
	})
	assertStatus(t, updateRec, http.StatusOK)

	frame := stream.next(t, 2*time.Second)
	if frame.Event != "error" || !strings.Contains(frame.Data, `"code":"forbidden"`) || !strings.Contains(frame.Data, `"retryable":false`) {
		t.Fatalf("restricted stream frame = %+v, want non-retryable forbidden error event", frame)
	}
	stream.expectClosed(t, 2*time.Second)
	if logs := env.logBuf.String(); !strings.Contains(logs, `"code":"forbidden"`) || !strings.Contains(logs, "outbox stream authorization ended") {
		t.Fatalf("stream auth logs = %q, want forbidden authorization log", logs)
	}
}
