package api

import (
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/instructions"
)

type createInstructionRequest struct {
	Scope       string  `json:"scope"`
	WorkspaceID string  `json:"workspace_id,omitempty"`
	ProjectID   string  `json:"project_id,omitempty"`
	Title       string  `json:"title"`
	Body        string  `json:"body"`
	Priority    string  `json:"priority,omitempty"`
	ExpiresAt   *string `json:"expires_at,omitempty"`
}

// updateInstructionRequest requires title, body, and priority because the
// instructions service replaces all three on update and exposes no read-by-ID
// lookup to merge omitted fields.
type updateInstructionRequest struct {
	ExpectedVersion int     `json:"expected_version"`
	Title           string  `json:"title"`
	Body            string  `json:"body"`
	Priority        string  `json:"priority"`
	Status          string  `json:"status,omitempty"`
	ExpiresAt       *string `json:"expires_at,omitempty"`
}

type listEffectiveInstructionsResponse struct {
	Instructions []instructions.EffectiveInstruction `json:"instructions"`
}

func (s *server) handleCreateInstruction(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.instructions == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("instructions service unavailable"))
		return
	}
	var req createInstructionRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	expiresAt, err := parseOptionalTimestamp("expires_at", req.ExpiresAt)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if err := s.checkScopedResourceScope(r.Context(), ac, req.WorkspaceID, req.ProjectID, true); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	instruction, err := s.instructions.CreateInstruction(r.Context(), ac.actor, ac.meta, instructions.CreateInstructionInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: req.WorkspaceID,
		ProjectID:   req.ProjectID,
		Scope:       instructions.Scope(req.Scope),
		Title:       req.Title,
		Body:        req.Body,
		Priority:    instructions.Priority(req.Priority),
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, instruction)
}

func (s *server) handleUpdateInstruction(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.instructions == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("instructions service unavailable"))
		return
	}
	var req updateInstructionRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	expiresAt, err := parseOptionalTimestamp("expires_at", req.ExpiresAt)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	instruction, err := s.instructions.UpdateInstruction(r.Context(), ac.actor, ac.meta,
		ac.actor.OrgID, r.PathValue("instruction_id"), req.ExpectedVersion,
		req.Title, req.Body, req.Priority, req.Status, expiresAt)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, instruction)
}

func (s *server) handleListEffectiveInstructions(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.instructions == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("instructions service unavailable"))
		return
	}
	query, err := parseListQuery(r, "workspace_id", "project_id")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	workspaceID := strings.TrimSpace(query["workspace_id"])
	projectID := strings.TrimSpace(query["project_id"])
	if ac.tokenScoped() {
		if err := s.checkScopedResourceScope(r.Context(), ac, workspaceID, projectID, false); err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
	}
	items, err := s.instructions.ListEffective(r.Context(), ac.actor, ac.actor.OrgID,
		workspaceID, projectID)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if items == nil {
		items = []instructions.EffectiveInstruction{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listEffectiveInstructionsResponse{Instructions: items})
}

func (s *server) handleAcknowledgeInstruction(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.instructions == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("instructions service unavailable"))
		return
	}
	ack, err := s.instructions.Acknowledge(r.Context(), ac.actor, ac.meta,
		ac.actor.OrgID, r.PathValue("instruction_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, ack)
}
