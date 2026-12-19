package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/backup"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/store"
)

func (s *server) handleTriggerBackup(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if !events.IsAdminActor(ac.actor) {
		httpapi.WriteError(w, r, apperr.Forbidden("backup operations require an administrative human principal"))
		return
	}
	if err := requireUnscopedToken(ac, "backup operations"); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if s.backup == nil || !s.backup.Enabled() {
		httpapi.WriteError(w, r, apperr.Unavailable("automated backups are disabled: CORVO_BACKUP_DIR is not configured"))
		return
	}
	result, err := s.backup.BackupOnce(r.Context())
	if err != nil {
		httpapi.WriteError(w, r, apperr.Internal("backup failed").WithCause(err))
		return
	}
	if err := s.recordBackupAudit(r.Context(), ac, result); err != nil {
		if s.logger != nil {
			s.logger.Error("backup audit recording failed", "filename", result.Filename, "error", err)
		}
		httpapi.WriteError(w, r, apperr.Internal("backup completed but audit recording failed").WithCause(err))
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, result)
}

func (s *server) recordBackupAudit(ctx context.Context, ac authContext, result backup.Result) error {
	if s.store == nil {
		return errors.New("audit store unavailable")
	}
	timestamp := result.Timestamp.UTC().Format(time.RFC3339Nano)
	metadata := map[string]any{
		"filename":  result.Filename,
		"bytes":     result.Bytes,
		"timestamp": timestamp,
	}
	payload := map[string]any{
		"filename":  result.Filename,
		"bytes":     result.Bytes,
		"timestamp": timestamp,
	}
	writer := events.NewWriter()
	return s.store.Tx(ctx, func(tx *store.Tx) error {
		_, err := writer.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            ac.actor.OrgID,
			ActorPrincipalID: ac.actor.PrincipalID,
			ActorKind:        ac.actor.Kind,
			Action:           "backup.created",
			ResourceType:     "backup",
			ResourceID:       result.Filename,
			Outcome:          "success",
			RequestID:        ac.meta.RequestID,
			TraceID:          ac.meta.TraceID,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "backup.created",
				EntityType: "backup",
				EntityID:   result.Filename,
				Payload:    payload,
			},
		})
		return err
	})
}
