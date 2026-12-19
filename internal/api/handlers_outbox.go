package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
)

type outboxEvent struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Sequence    int    `json:"sequence"`
	EventType   string `json:"event_type"`
	EntityType  string `json:"entity_type"`
	EntityID    string `json:"entity_id"`
	PayloadJSON string `json:"payload_json"`
	CreatedAt   string `json:"created_at"`
}

type listOutboxEventsResponse struct {
	Events            []outboxEvent `json:"events"`
	NextAfterSequence int           `json:"next_after_sequence"`
}

const outboxEventColumns = `record::id(id) AS id, org_id, workspace_id, project_id, sequence,
			event_type, entity_type, entity_id, payload_json, type::string(created_at) AS created_at`

func decodeOutboxEventRow(row map[string]any) (outboxEvent, error) {
	sequence, ok := intRowValue(row["sequence"])
	if !ok {
		return outboxEvent{}, fmt.Errorf("unexpected sequence type %T", row["sequence"])
	}
	return outboxEvent{
		ID:          stringRowValue(row["id"]),
		OrgID:       stringRowValue(row["org_id"]),
		WorkspaceID: stringRowValue(row["workspace_id"]),
		ProjectID:   stringRowValue(row["project_id"]),
		Sequence:    sequence,
		EventType:   stringRowValue(row["event_type"]),
		EntityType:  stringRowValue(row["entity_type"]),
		EntityID:    stringRowValue(row["entity_id"]),
		PayloadJSON: stringRowValue(row["payload_json"]),
		CreatedAt:   stringRowValue(row["created_at"]),
	}, nil
}

func (s *server) handleListOutboxEvents(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.store == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("outbox store unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit", "after_sequence", "project_id")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseAuditPageLimit(query["limit"])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	afterSequence, err := parseAfterSequence("after_sequence", query["after_sequence"])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	projectID := strings.TrimSpace(query["project_id"])
	if err := requireScopedProjectFilter(ac, projectID); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if projectID != "" {
		project, err := s.resolveProject(r.Context(), ac.actor, projectID)
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		projectID = project.ID
	}

	records, err := s.queryOutboxEvents(r.Context(), ac.actor.OrgID, projectID, afterSequence, limit)
	if err != nil {
		httpapi.WriteError(w, r, apperr.Internal("failed to read outbox events").WithCause(err))
		return
	}
	nextAfterSequence := afterSequence
	for _, record := range records {
		nextAfterSequence = record.Sequence
	}
	httpapi.WriteJSON(w, http.StatusOK, listOutboxEventsResponse{
		Events:            records,
		NextAfterSequence: nextAfterSequence,
	})
}
