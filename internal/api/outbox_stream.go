package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
)

const (
	defaultOutboxStreamPollInterval           = 500 * time.Millisecond
	defaultOutboxStreamHeartbeatInterval      = 15 * time.Second
	defaultOutboxStreamAuthRevalidateInterval = 5 * time.Second
	outboxStreamBatchLimit                    = 100

	outboxStreamConnectedFrame       = ": connected\n\n"
	outboxStreamHeartbeatFrame       = ": heartbeat\n\n"
	outboxStreamErrorFrame           = "event: error\ndata: {\"error\":{\"code\":\"unavailable\",\"message\":\"outbox stream interrupted\",\"retryable\":true}}\n\n"
	outboxStreamUnauthenticatedFrame = "event: error\ndata: {\"error\":{\"code\":\"unauthenticated\",\"message\":\"stream authorization expired or revoked\",\"retryable\":false}}\n\n"
	outboxStreamForbiddenFrame       = "event: error\ndata: {\"error\":{\"code\":\"forbidden\",\"message\":\"stream authorization no longer permits access\",\"retryable\":false}}\n\n"
	outboxStreamAuthUnavailableFrame = "event: error\ndata: {\"error\":{\"code\":\"unavailable\",\"message\":\"stream authorization check failed\",\"retryable\":true}}\n\n"
)

var errOutboxStreamWrite = errors.New("outbox stream write failed")

type outboxStreamParams struct {
	afterSequence int
	projectID     string
}

// parseOutboxStreamParams validates GET /v1/outbox/stream query parameters and
// the optional Last-Event-ID header before any SSE headers are written. The
// effective cursor is the maximum of after_sequence and Last-Event-ID.
func parseOutboxStreamParams(r *http.Request) (outboxStreamParams, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return outboxStreamParams{}, apperr.Invalid("invalid query string")
	}
	for key := range values {
		switch key {
		case "after_sequence", "project_id":
		default:
			return outboxStreamParams{}, apperr.Invalid(fmt.Sprintf("unknown query parameter %q", key))
		}
	}

	afterSequence := 0
	if raws, ok := values["after_sequence"]; ok {
		if len(raws) != 1 {
			return outboxStreamParams{}, apperr.Invalid("after_sequence must be provided at most once")
		}
		parsed, err := parseStreamCursor("after_sequence", raws[0])
		if err != nil {
			return outboxStreamParams{}, err
		}
		afterSequence = parsed
	}

	projectID := ""
	if raws, ok := values["project_id"]; ok {
		if len(raws) != 1 {
			return outboxStreamParams{}, apperr.Invalid("project_id must be provided at most once")
		}
		projectID = strings.TrimSpace(raws[0])
	}

	lastEventID := 0
	lastEventIDValues := r.Header.Values("Last-Event-ID")
	if len(lastEventIDValues) > 1 {
		return outboxStreamParams{}, apperr.Invalid("Last-Event-ID header must be provided at most once")
	}
	if len(lastEventIDValues) == 1 && lastEventIDValues[0] != "" {
		parsed, err := parseStreamCursor("Last-Event-ID", lastEventIDValues[0])
		if err != nil {
			return outboxStreamParams{}, err
		}
		lastEventID = parsed
	}
	if lastEventID > afterSequence {
		afterSequence = lastEventID
	}

	return outboxStreamParams{afterSequence: afterSequence, projectID: projectID}, nil
}

func parseStreamCursor(field, raw string) (int, error) {
	if raw == "" {
		return 0, apperr.Invalid(field + " must be a non-negative integer")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, apperr.Invalid(field + " must be a non-negative integer")
		}
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, apperr.Invalid(field + " must be a non-negative integer")
	}
	return value, nil
}

func (s *server) handleStreamOutboxEvents(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.store == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("outbox store unavailable"))
		return
	}
	params, err := parseOutboxStreamParams(r)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	projectID := params.projectID
	if err := requireScopedProjectFilter(ac, projectID); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	var scopedProject *identity.Project
	if projectID != "" {
		project, err := s.resolveProject(r.Context(), ac.actor, projectID)
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		projectID = project.ID
		scopedProject = &project
	}

	tokenID := ac.auth.Token.ID
	if tokenID == "" || s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unauthenticated("invalid or expired token"))
		return
	}
	baseCtx := r.Context()
	var ctx context.Context
	var cancel context.CancelFunc
	if ac.auth.Token.ExpiresAt != nil {
		expiresAt, err := time.Parse(time.RFC3339Nano, *ac.auth.Token.ExpiresAt)
		if err != nil {
			httpapi.WriteError(w, r, apperr.Unavailable("outbox stream unavailable"))
			return
		}
		ctx, cancel = context.WithDeadline(baseCtx, expiresAt)
	} else {
		ctx, cancel = context.WithCancel(baseCtx)
	}
	defer cancel()
	if s.shutdownCtx != nil {
		stopShutdown := context.AfterFunc(s.shutdownCtx, cancel)
		defer stopShutdown()
	}

	sub, unsubscribe, subErr := s.outboxHub.subscribe(ac.actor.OrgID)
	if subErr != nil {
		httpapi.WriteError(w, r, subErr)
		return
	}
	defer unsubscribe()

	rc := http.NewResponseController(w)
	// Long-lived streams clear the server write deadline; unsupported writers
	// (for example httptest.ResponseRecorder) continue without a deadline.
	_ = rc.SetWriteDeadline(time.Time{})

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(w, outboxStreamConnectedFrame); err != nil {
		return
	}
	if !flushOutboxStream(w, rc) {
		return
	}

	cursor := params.afterSequence
	lastWrite := time.Now()
	pollOnce := func() error {
		for {
			events, err := s.queryOutboxEvents(ctx, ac.actor.OrgID, projectID, cursor, outboxStreamBatchLimit)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				return nil
			}
			for _, event := range events {
				if ctx.Err() != nil {
					return errOutboxStreamWrite
				}
				if event.OrgID != ac.actor.OrgID || (projectID != "" && event.ProjectID != projectID) || event.Sequence <= cursor {
					return fmt.Errorf("outbox stream scope or ordering violation")
				}
				data, err := json.Marshal(event)
				if err != nil {
					return err
				}
				if _, err := fmt.Fprintf(w, "id: %d\nevent: outbox\ndata: %s\n\n", event.Sequence, data); err != nil {
					return errOutboxStreamWrite
				}
				if !flushOutboxStream(w, rc) {
					return errOutboxStreamWrite
				}
				cursor = event.Sequence
				lastWrite = time.Now()
			}
		}
	}

	if err := pollOnce(); err != nil {
		if ctx.Err() != nil {
			return
		}
		s.finishOutboxStream(w, r, rc, err)
		return
	}

	heartbeatTicker := time.NewTicker(s.outboxStreamHeartbeatInterval)
	defer heartbeatTicker.Stop()
	authTicker := time.NewTicker(s.outboxStreamAuthRevalidateInterval)
	defer authTicker.Stop()

	revalidateAuth := func() bool {
		if ctx.Err() != nil {
			return false
		}
		revalidated, err := s.identity.RevalidateToken(ctx, tokenID, ac.auth.Principal.OrgID)
		if err == nil {
			actor := events.Actor{
				PrincipalID: revalidated.Principal.ID,
				OrgID:       revalidated.Principal.OrgID,
				Kind:        revalidated.Principal.Kind,
				Role:        revalidated.Principal.Role,
				TokenID:     revalidated.Token.ID,
				Scopes:      revalidated.Token.Scopes,
			}
			if actor.TokenScoped() && scopedProject == nil {
				s.finishOutboxStreamAuth(w, r, rc, apperr.Forbidden("token scope no longer permits an organization-wide outbox stream"))
				return false
			}
			if scopedProject != nil && !actor.AllowsProject(scopedProject.ID, scopedProject.WorkspaceID, false) {
				s.finishOutboxStreamAuth(w, r, rc, apperr.Forbidden("token scope no longer permits this outbox stream"))
				return false
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			if !apperr.IsCode(err, apperr.CodeUnauthenticated) {
				// Distinguish an auth dependency outage from an outbox store
				// outage: if the outbox read also fails, report the generic
				// interrupted-stream frame before failing closed on auth.
				if pollErr := pollOnce(); pollErr != nil {
					if ctx.Err() != nil {
						return false
					}
					s.finishOutboxStream(w, r, rc, pollErr)
					return false
				}
			}
			s.finishOutboxStreamAuth(w, r, rc, err)
			return false
		}
		return true
	}

	sendHeartbeat := func() bool {
		if _, err := io.WriteString(w, outboxStreamHeartbeatFrame); err != nil {
			return false
		}
		if !flushOutboxStream(w, rc) {
			return false
		}
		lastWrite = time.Now()
		return true
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-authTicker.C:
			if !revalidateAuth() {
				return
			}
		case <-sub.notify:
			if ctx.Err() != nil {
				return
			}
			if err := pollOnce(); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.finishOutboxStream(w, r, rc, err)
				return
			}
		case <-heartbeatTicker.C:
			if ctx.Err() != nil {
				return
			}
			if time.Since(lastWrite) >= s.outboxStreamHeartbeatInterval {
				if !sendHeartbeat() {
					return
				}
			}
		}
	}
}

func (s *server) finishOutboxStreamAuth(w http.ResponseWriter, r *http.Request, rc *http.ResponseController, err error) {
	if r.Context().Err() != nil {
		return
	}
	code := apperr.CodeUnavailable
	frame := outboxStreamAuthUnavailableFrame
	switch {
	case apperr.IsCode(err, apperr.CodeUnauthenticated):
		code = apperr.CodeUnauthenticated
		frame = outboxStreamUnauthenticatedFrame
	case apperr.IsCode(err, apperr.CodeForbidden):
		code = apperr.CodeForbidden
		frame = outboxStreamForbiddenFrame
	}
	if s.logger != nil {
		s.logger.Warn("outbox stream authorization ended",
			"request_id", httpapi.RequestID(r.Context()),
			"code", string(code),
		)
	}
	_, _ = io.WriteString(w, frame)
	_ = flushOutboxStream(w, rc)
}

func (s *server) finishOutboxStream(w http.ResponseWriter, r *http.Request, rc *http.ResponseController, err error) {
	if errors.Is(err, errOutboxStreamWrite) || r.Context().Err() != nil {
		return
	}
	if s.logger != nil {
		s.logger.Warn("outbox stream interrupted",
			"request_id", httpapi.RequestID(r.Context()),
			"code", string(apperr.CodeUnavailable),
		)
	}
	_, _ = io.WriteString(w, outboxStreamErrorFrame)
	_ = flushOutboxStream(w, rc)
}

func flushOutboxStream(_ http.ResponseWriter, rc *http.ResponseController) bool {
	return rc.Flush() == nil
}

func (s *server) queryOutboxEvents(ctx context.Context, orgID, projectID string, afterSequence, limit int) ([]outboxEvent, error) {
	sql := `SELECT ` + outboxEventColumns + `
		FROM outbox_event
		WHERE org_id = $org_id AND sequence > $after_sequence`
	vars := map[string]any{
		"org_id":         orgID,
		"after_sequence": afterSequence,
		"limit":          limit,
	}
	if projectID != "" {
		sql += ` AND project_id = $project_id`
		vars["project_id"] = projectID
	}
	sql += ` ORDER BY sequence ASC LIMIT $limit;`

	res, qerr := s.store.Query(ctx, sql, vars)
	rows, err := decodeStoreRows(res, qerr)
	if err != nil {
		return nil, err
	}
	events := make([]outboxEvent, 0, len(rows))
	for _, row := range rows {
		event, err := decodeOutboxEventRow(row)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func (s *server) queryOutboxMaxSequence(ctx context.Context, orgID string) (int, error) {
	res, err := s.store.Query(ctx,
		`SELECT sequence FROM outbox_event WHERE org_id = $org_id ORDER BY sequence DESC LIMIT 1;`,
		map[string]any{"org_id": orgID})
	rows, decodeErr := decodeStoreRows(res, err)
	if decodeErr != nil {
		return 0, decodeErr
	}
	if len(rows) == 0 {
		return 0, nil
	}
	sequence, ok := intRowValue(rows[0]["sequence"])
	if !ok {
		return 0, fmt.Errorf("unexpected sequence type %T", rows[0]["sequence"])
	}
	return sequence, nil
}
