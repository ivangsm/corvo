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

// ListPage is embedded in list responses so callers can detect and traverse
// truncated pages without guessing from array length.
type ListPage struct {
	Limit      int  `json:"limit"`
	Offset     int  `json:"offset"`
	Truncated  bool `json:"truncated"`
	NextOffset *int `json:"next_offset,omitempty"`
}

func newListPage(limit, offset int, hasMore bool) ListPage {
	page := ListPage{Limit: limit, Offset: offset, Truncated: hasMore}
	if hasMore {
		next := offset + limit
		page.NextOffset = &next
	}
	return page
}

// parseOptionalListOffset parses the optional offset query parameter for list
// endpoints. Omitted values default to zero; negative or non-integer values are
// rejected.
func parseOptionalListOffset(query map[string]string) (int, error) {
	raw := strings.TrimSpace(query["offset"])
	if raw == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(raw)
	if err != nil {
		return 0, apperr.Invalid("offset must be an integer")
	}
	if offset < 0 {
		return 0, apperr.Invalid("offset must not be negative")
	}
	return offset, nil
}

type listWorkspacesResponse struct {
	Workspaces []identity.Workspace `json:"workspaces"`
	ListPage
}

type listPrincipalsResponse struct {
	Principals    []identity.Principal    `json:"principals"`
	AgentProfiles []identity.AgentProfile `json:"agent_profiles"`
	ListPage
}

type listTokensResponse struct {
	Tokens []identity.TokenMetadata `json:"tokens"`
	ListPage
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
	query, err := parseListQuery(r, "limit", "offset")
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
	workspaces, hasMore, err := s.identity.ListWorkspacesPage(r.Context(), ac.actor, ac.actor.OrgID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if workspaces == nil {
		workspaces = []identity.Workspace{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listWorkspacesResponse{Workspaces: workspaces, ListPage: newListPage(limit, offset, hasMore)})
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
	if err := requireUnscopedToken(ac, "listing principals"); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	query, err := parseListQuery(r, "limit", "offset")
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
	principals, agentProfiles, hasMore, err := s.identity.ListPrincipalsWithAgentProfilesPage(r.Context(), ac.actor, ac.actor.OrgID, limit, offset)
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
		ListPage:      newListPage(limit, offset, hasMore),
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
	query, err := parseListQuery(r, "limit", "offset")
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
	if ac.tokenScoped() {
		tokens := []identity.TokenMetadata{}
		if offset == 0 {
			tokens = append(tokens, ac.auth.Token)
		}
		httpapi.WriteJSON(w, http.StatusOK, listTokensResponse{Tokens: tokens, ListPage: newListPage(limit, offset, false)})
		return
	}
	tokens, hasMore, err := s.identity.ListTokensPage(r.Context(), ac.actor, ac.actor.OrgID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if tokens == nil {
		tokens = []identity.TokenMetadata{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listTokensResponse{Tokens: tokens, ListPage: newListPage(limit, offset, hasMore)})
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
	records, hasMore, err := s.governance.ListAwaitingConfirmationsPage(r.Context(), ac.actor, ac.actor.OrgID, projectID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if records == nil {
		records = []governance.ConfirmationRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listConfirmationsResponse{Confirmations: records, ListPage: newListPage(limit, offset, hasMore)})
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
	lessons, hasMore, err := s.learning.ListProposedLessonsPage(r.Context(), ac.actor, ac.actor.OrgID, projectID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if lessons == nil {
		lessons = []learning.Lesson{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listLessonsResponse{Lessons: lessons, ListPage: newListPage(limit, offset, hasMore)})
}
