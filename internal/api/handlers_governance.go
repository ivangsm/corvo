package api

import (
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/httpapi"
)

type openConflictRequest struct {
	Kind                 string                         `json:"kind"`
	Scope                string                         `json:"scope"`
	WorkspaceID          string                         `json:"workspace_id,omitempty"`
	ProjectID            string                         `json:"project_id,omitempty"`
	Contenders           []governance.ConflictContender `json:"contenders"`
	RequesterPrincipalID string                         `json:"requester_principal_id,omitempty"`
	RequesterKind        string                         `json:"requester_kind,omitempty"`
	Automated            bool                           `json:"automated,omitempty"`
	PolicyFloorApplied   string                         `json:"policy_floor_applied,omitempty"`
	Deadline             *string                        `json:"deadline,omitempty"`
}

type resolveConflictRequest struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}

type requestConfirmationRequest struct {
	WorkspaceID   string  `json:"workspace_id,omitempty"`
	ProjectID     string  `json:"project_id,omitempty"`
	ActionType    string  `json:"action_type"`
	ActionDigest  string  `json:"action_digest"`
	TargetType    string  `json:"target_type"`
	TargetID      string  `json:"target_id"`
	TargetVersion string  `json:"target_version"`
	ExecutionMode string  `json:"execution_mode"`
	ModeSource    string  `json:"mode_source,omitempty"`
	ExpiresAt     *string `json:"expires_at,omitempty"`
}

type decideConfirmationRequest struct {
	Approve bool   `json:"approve"`
	Reason  string `json:"reason,omitempty"`
}

type reviewConfirmationRequest struct {
	Notes string `json:"notes"`
}

type listConflictsResponse struct {
	Conflicts []governance.ConflictRecord `json:"conflicts"`
	ListPage
}

type listConfirmationsResponse struct {
	Confirmations []governance.ConfirmationRecord `json:"confirmations"`
	ListPage
}

func (s *server) handleOpenConflict(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	var req openConflictRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	deadline, err := parseOptionalTimestamp("deadline", req.Deadline)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if err := s.checkScopedResourceScope(r.Context(), ac, req.WorkspaceID, req.ProjectID, true); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	// requester_principal_id and requester_kind in the request body are
	// ignored for backward compatibility; the requester is always derived from
	// the authenticated actor.
	record, err := s.governance.OpenConflict(r.Context(), ac.actor, ac.meta, governance.OpenConflictInput{
		OrgID:                ac.actor.OrgID,
		WorkspaceID:          req.WorkspaceID,
		ProjectID:            req.ProjectID,
		Kind:                 req.Kind,
		Scope:                req.Scope,
		Contenders:           req.Contenders,
		RequesterPrincipalID: ac.actor.PrincipalID,
		RequesterKind:        ac.actor.Kind,
		Automated:            req.Automated,
		PolicyFloorApplied:   req.PolicyFloorApplied,
		Deadline:             deadline,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, record)
}

func (s *server) handleResolveConflict(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	var req resolveConflictRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	record, err := s.governance.ResolveConflict(r.Context(), ac.actor, ac.meta, governance.ResolveConflictInput{
		OrgID:                      ac.actor.OrgID,
		ConflictID:                 r.PathValue("conflict_id"),
		ResolutionActorPrincipalID: ac.actor.PrincipalID,
		ResolutionReason:           req.Reason,
		State:                      req.State,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, record)
}

func (s *server) handleListPendingConflicts(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	query, err := parseListQuery(r, "project_id", "limit", "offset")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	offset, err := parseOptionalListOffset(query)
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
	conflicts, hasMore, err := s.governance.ListPendingConflictsPage(r.Context(), ac.actor, ac.actor.OrgID, projectID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if conflicts == nil {
		conflicts = []governance.ConflictRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listConflictsResponse{Conflicts: conflicts, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleRequestConfirmation(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	var req requestConfirmationRequest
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
	record, err := s.governance.RequestDestructiveAction(r.Context(), ac.actor, ac.meta, governance.RequestDestructiveInput{
		OrgID:                ac.actor.OrgID,
		WorkspaceID:          req.WorkspaceID,
		ProjectID:            req.ProjectID,
		ActionType:           req.ActionType,
		ActionDigest:         req.ActionDigest,
		TargetType:           req.TargetType,
		TargetID:             req.TargetID,
		TargetVersion:        req.TargetVersion,
		RequesterPrincipalID: ac.actor.PrincipalID,
		RequesterKind:        ac.actor.Kind,
		ExecutionMode:        req.ExecutionMode,
		ModeSource:           req.ModeSource,
		ExpiresAt:            expiresAt,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, record)
}

func (s *server) handleDecideConfirmation(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	var req decideConfirmationRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	record, err := s.governance.DecideConfirmation(r.Context(), ac.actor, ac.meta, governance.DecideConfirmationInput{
		OrgID:               ac.actor.OrgID,
		ConfirmationID:      r.PathValue("confirmation_id"),
		ApproverPrincipalID: ac.actor.PrincipalID,
		Approve:             req.Approve,
		Reason:              req.Reason,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, record)
}

func (s *server) handleReviewConfirmation(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	var req reviewConfirmationRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	record, err := s.governance.ReviewRecordedAction(r.Context(), ac.actor, ac.meta, governance.ReviewConfirmationInput{
		OrgID:               ac.actor.OrgID,
		ConfirmationID:      r.PathValue("confirmation_id"),
		ReviewerPrincipalID: ac.actor.PrincipalID,
		Notes:               req.Notes,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, record)
}

func (s *server) handleListReviewQueue(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	query, err := parseListQuery(r, "project_id", "limit", "offset")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	offset, err := parseOptionalListOffset(query)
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
	records, hasMore, err := s.governance.ListReviewQueuePage(r.Context(), ac.actor, ac.actor.OrgID, projectID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if records == nil {
		records = []governance.ConfirmationRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listConfirmationsResponse{Confirmations: records, ListPage: newListPage(limit, offset, hasMore)})
}
