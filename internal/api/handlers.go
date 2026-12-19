package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
)

type bootstrapRequest struct {
	OrganizationName string `json:"organization_name"`
	OwnerDisplayName string `json:"owner_display_name"`
	OwnerEmail       string `json:"owner_email"`
}

type createWorkspaceRequest struct {
	Name string `json:"name"`
}

type createProjectRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type listProjectsResponse struct {
	Projects []identity.Project `json:"projects"`
	ListPage
}

type createPrincipalRequest struct {
	Kind            string                     `json:"kind"`
	DisplayName     string                     `json:"display_name"`
	Email           string                     `json:"email,omitempty"`
	Role            string                     `json:"role,omitempty"`
	AgentParameters *agentmeta.AgentParameters `json:"agent_parameters,omitempty"`
}

// createPrincipalResponse is used for both human and agent principals. The
// agent_profile field is present only for agents.
type createPrincipalResponse struct {
	Principal    identity.Principal     `json:"principal"`
	AgentProfile *identity.AgentProfile `json:"agent_profile,omitempty"`
}

type issueTokenRequest struct {
	Label     string              `json:"label"`
	ExpiresAt *string             `json:"expires_at,omitempty"`
	Scopes    []events.TokenScope `json:"scopes,omitempty"`
}

type updateTokenScopesRequest struct {
	Scopes *[]events.TokenScope `json:"scopes"`
}

type meResponse struct {
	Principal    identity.Principal     `json:"principal"`
	AgentProfile *identity.AgentProfile `json:"agent_profile,omitempty"`
	Token        identity.TokenMetadata `json:"token"`
}

func (s *server) authenticated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, viaCookie, ok := requestSessionToken(r)
		if !ok {
			httpapi.WriteError(w, r, apperr.Unauthenticated("missing or malformed bearer token"))
			return
		}
		if s.identity == nil {
			httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
			return
		}
		auth, err := s.identity.AuthenticateToken(r.Context(), token)
		if err != nil {
			if viaCookie {
				clearSessionCookies(w, r)
			}
			httpapi.WriteError(w, r, apperr.Unauthenticated("invalid or expired token"))
			return
		}
		if viaCookie && !isSafeSessionMethod(r.Method) {
			if !sameOriginRequest(r) {
				httpapi.WriteError(w, r, apperr.Forbidden("cross-origin request rejected"))
				return
			}
			if !validCSRFRequest(r) {
				httpapi.WriteError(w, r, apperr.Forbidden("invalid or missing CSRF token"))
				return
			}
		}
		ac := authContext{
			auth: auth,
			actor: events.Actor{
				PrincipalID: auth.Principal.ID,
				OrgID:       auth.Principal.OrgID,
				Kind:        auth.Principal.Kind,
				Role:        auth.Principal.Role,
				TokenID:     auth.Token.ID,
				Scopes:      auth.Token.Scopes,
			},
			meta: requestMeta(r),
		}
		next(w, r.WithContext(withAuthContext(r.Context(), ac)))
	}
}

func (s *server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	if !s.bootstrapConfigured {
		httpapi.WriteError(w, r, apperr.Unavailable("bootstrap is disabled"))
		return
	}
	provided, ok := bearerToken(r.Header)
	if !ok || !s.verifyBootstrapToken(provided) {
		httpapi.WriteError(w, r, apperr.Unauthenticated("invalid bootstrap token"))
		return
	}
	if s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	var req bootstrapRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	result, err := s.identity.Bootstrap(r.Context(), requestMeta(r), identity.BootstrapInput{
		OrganizationName: req.OrganizationName,
		OwnerDisplayName: req.OwnerDisplayName,
		OwnerEmail:       req.OwnerEmail,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, result)
}

func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, meResponse{
		Principal:    ac.auth.Principal,
		AgentProfile: ac.auth.AgentProfile,
		Token:        ac.auth.Token,
	})
}

func (s *server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	var req createWorkspaceRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	workspace, err := s.identity.CreateWorkspace(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, req.Name)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, workspace)
}

func (s *server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	var req createProjectRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.identity.CreateProject(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, req.WorkspaceID, req.Name, req.Description)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, project)
}

func (s *server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	query, err := parseListQuery(r, "workspace_id", "limit", "offset")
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
	workspaceID := strings.TrimSpace(query["workspace_id"])
	projects, hasMore, err := s.identity.ListProjectsPage(r.Context(), ac.actor, ac.actor.OrgID, workspaceID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if projects == nil {
		projects = []identity.Project{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listProjectsResponse{Projects: projects, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleCreatePrincipal(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	var req createPrincipalRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	switch req.Kind {
	case "human":
		if req.AgentParameters != nil {
			httpapi.WriteError(w, r, apperr.Invalid("agent_parameters is only valid for agent principals"))
			return
		}
		principal, err := s.identity.CreateHumanPrincipal(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, req.DisplayName, req.Email, req.Role)
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusCreated, createPrincipalResponse{Principal: principal})
	case "agent":
		if req.AgentParameters == nil {
			httpapi.WriteError(w, r, apperr.Invalid("agent_parameters is required for agent principals"))
			return
		}
		principal, profile, err := s.identity.CreateAgentPrincipal(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, req.DisplayName, req.Role, *req.AgentParameters)
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusCreated, createPrincipalResponse{Principal: principal, AgentProfile: &profile})
	default:
		httpapi.WriteError(w, r, apperr.Invalid(`kind must be "human" or "agent"`))
	}
}

func (s *server) handleIssueToken(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	principalID := r.PathValue("principal_id")
	if principalID == "" {
		httpapi.WriteError(w, r, apperr.Invalid("principal_id is required"))
		return
	}
	var req issueTokenRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		if *req.ExpiresAt == "" {
			httpapi.WriteError(w, r, apperr.Invalid("expires_at must not be empty"))
			return
		}
		parsed, err := time.Parse(time.RFC3339Nano, *req.ExpiresAt)
		if err != nil {
			httpapi.WriteError(w, r, apperr.Invalid("expires_at must be an RFC3339 timestamp"))
			return
		}
		expiresAt = &parsed
	}
	if err := requireUnscopedToken(ac, "issuing tokens"); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	issued, err := s.identity.IssueTokenWithScopes(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, principalID, req.Label, expiresAt, req.Scopes)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, issued)
}

func (s *server) handleUpdateTokenScopes(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	var req updateTokenScopesRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if req.Scopes == nil {
		httpapi.WriteError(w, r, apperr.Invalid("scopes is required and must be a JSON array; use [] to clear all scopes"))
		return
	}
	if err := requireUnscopedToken(ac, "updating token scopes"); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	updated, err := s.identity.UpdateTokenScopes(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, r.PathValue("token_id"), *req.Scopes)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, updated)
}

func (s *server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return
	}
	tokenID := r.PathValue("token_id")
	if tokenID == "" {
		httpapi.WriteError(w, r, apperr.Invalid("token_id is required"))
		return
	}
	if err := s.identity.RevokeToken(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, tokenID); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
