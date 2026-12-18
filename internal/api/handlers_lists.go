package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
)

const (
	defaultListLimit = 200
	maxListLimit     = 200
)

// parseOptionalListLimit parses the optional limit query parameter for list
// endpoints. Omitted values use defaultListLimit; explicit values must be an
// integer between 1 and maxListLimit.
func parseOptionalListLimit(query map[string]string) (int, error) {
	raw := strings.TrimSpace(query["limit"])
	if raw == "" {
		return defaultListLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, apperr.Invalid("limit must be an integer")
	}
	if limit < 1 || limit > maxListLimit {
		return 0, apperr.Invalid(fmt.Sprintf("limit must be between 1 and %d", maxListLimit))
	}
	return limit, nil
}

type listWorkspacesResponse struct {
	Workspaces []identity.Workspace `json:"workspaces"`
}

type listPrincipalsResponse struct {
	Principals    []identity.Principal    `json:"principals"`
	AgentProfiles []identity.AgentProfile `json:"agent_profiles"`
}

type listTokensResponse struct {
	Tokens []identity.TokenMetadata `json:"tokens"`
}

// parseListQuery strictly validates a list endpoint's raw query string. It
// rejects malformed escapes, semicolon separators, repeated parameters, and
// parameters not listed in allowed. Empty values are returned as-is so callers
// can treat them as absent optional filters.
func parseListQuery(r *http.Request, allowed ...string) (map[string]string, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, apperr.Invalid("malformed query string")
	}
	allowSet := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allowSet[key] = struct{}{}
	}
	out := make(map[string]string, len(values))
	for key, vals := range values {
		if _, ok := allowSet[key]; !ok {
			return nil, apperr.Invalid("unknown query parameter: " + key)
		}
		if len(vals) != 1 {
			return nil, apperr.Invalid("query parameter " + key + " must be supplied at most once")
		}
		out[key] = vals[0]
	}
	return out, nil
}

func (s *server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	workspaces, err := s.identity.ListWorkspaces(r.Context(), ac.actor, ac.actor.OrgID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if workspaces == nil {
		workspaces = []identity.Workspace{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listWorkspacesResponse{Workspaces: workspaces})
}

func (s *server) handleListPrincipals(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	principals, agentProfiles, err := s.identity.ListPrincipalsWithAgentProfiles(r.Context(), ac.actor, ac.actor.OrgID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if principals == nil {
		principals = []identity.Principal{}
	}
	if agentProfiles == nil {
		agentProfiles = []identity.AgentProfile{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listPrincipalsResponse{
		Principals:    principals,
		AgentProfiles: agentProfiles,
	})
}

func (s *server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	tokens, err := s.identity.ListTokens(r.Context(), ac.actor, ac.actor.OrgID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if tokens == nil {
		tokens = []identity.TokenMetadata{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listTokensResponse{Tokens: tokens})
}

func (s *server) handleListPendingConfirmations(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.governance == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("governance service unavailable"))
		return
	}
	query, err := parseListQuery(r, "project_id", "limit")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	projectID := strings.TrimSpace(query["project_id"])
	if projectID != "" {
		project, err := s.resolveProject(r.Context(), ac.actor, projectID)
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		projectID = project.ID
	}
	records, err := s.governance.ListAwaitingConfirmations(r.Context(), ac.actor, ac.actor.OrgID, projectID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if records == nil {
		records = []governance.ConfirmationRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listConfirmationsResponse{Confirmations: records})
}

func (s *server) handleListProposedLessons(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	// The learning service supports an optional project filter only; reject
	// other query parameters rather than silently ignoring them.
	query, err := parseListQuery(r, "project_id", "limit")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	projectID := strings.TrimSpace(query["project_id"])
	if projectID != "" {
		project, err := s.resolveProject(r.Context(), ac.actor, projectID)
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		projectID = project.ID
	}
	lessons, err := s.learning.ListProposedLessons(r.Context(), ac.actor, ac.actor.OrgID, projectID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if lessons == nil {
		lessons = []learning.Lesson{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listLessonsResponse{Lessons: lessons})
}
