package api

import (
	"net/http"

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
}

type listConfirmationsResponse struct {
	Confirmations []governance.ConfirmationRecord `json:"confirmations"`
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
	requesterPrincipalID := req.RequesterPrincipalID
	if requesterPrincipalID == "" {
		requesterPrincipalID = ac.actor.PrincipalID
	}
	requesterKind := req.RequesterKind
	if requesterKind == "" {
		requesterKind = ac.actor.Kind
	}
	record, err := s.governance.OpenConflict(r.Context(), ac.actor, ac.meta, governance.OpenConflictInput{
		OrgID:                ac.actor.OrgID,
		WorkspaceID:          req.WorkspaceID,
		ProjectID:            req.ProjectID,
		Kind:                 req.Kind,
		Scope:                req.Scope,
		Contenders:           req.Contenders,
		RequesterPrincipalID: requesterPrincipalID,
		RequesterKind:        requesterKind,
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
	conflicts, err := s.governance.ListPendingConflicts(r.Context(), ac.actor, ac.actor.OrgID,
		r.URL.Query().Get("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if conflicts == nil {
		conflicts = []governance.ConflictRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listConflictsResponse{Conflicts: conflicts})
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
	records, err := s.governance.ListReviewQueue(r.Context(), ac.actor, ac.actor.OrgID,
		r.URL.Query().Get("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if records == nil {
		records = []governance.ConfirmationRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listConfirmationsResponse{Confirmations: records})
}
