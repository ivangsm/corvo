package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
)

const (
	scopeAccessRead  = "read"
	scopeAccessWrite = "write"
)

func (ac authContext) tokenScoped() bool {
	return ac.actor.TokenScoped()
}

func (s *server) authorizeProjectScope(ctx context.Context, ac authContext, projectID string, write bool) (identity.Project, error) {
	if s.identity == nil {
		return identity.Project{}, apperr.Unavailable("identity service unavailable")
	}
	project, err := s.identity.GetProject(ctx, ac.actor, ac.actor.OrgID, projectID)
	if err != nil {
		return identity.Project{}, err
	}
	if !ac.actor.AllowsProject(project.ID, project.WorkspaceID, write) {
		access := scopeAccessRead
		if write {
			access = scopeAccessWrite
		}
		return identity.Project{}, apperr.Forbidden("token scope does not permit " + access + " access to this project")
	}
	return project, nil
}

func (s *server) scopedProject(access string, next http.HandlerFunc) http.HandlerFunc {
	write := access == scopeAccessWrite
	return func(w http.ResponseWriter, r *http.Request) {
		ac, ok := requireAuthContext(w, r)
		if !ok {
			return
		}
		if !ac.tokenScoped() {
			next(w, r)
			return
		}
		projectID := r.PathValue("project_id")
		if projectID == "" {
			httpapi.WriteError(w, r, apperr.Forbidden("token scope requires a project resource"))
			return
		}
		if _, err := s.authorizeProjectScope(r.Context(), ac, projectID, write); err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		next(w, r)
	}
}

func (s *server) scopedProjectRead(next http.HandlerFunc) http.HandlerFunc {
	return s.scopedProject(scopeAccessRead, next)
}

func (s *server) scopedProjectWrite(next http.HandlerFunc) http.HandlerFunc {
	return s.scopedProject(scopeAccessWrite, next)
}

func requireUnscopedToken(ac authContext, action string) error {
	if ac.tokenScoped() {
		return apperr.Forbidden("token scope does not allow " + action + " (use an unscoped administrative token)")
	}
	return nil
}

func (s *server) checkScopedResourceScope(ctx context.Context, ac authContext, workspaceID, projectID string, write bool) error {
	if !ac.tokenScoped() {
		return nil
	}
	workspaceID = strings.TrimSpace(workspaceID)
	projectID = strings.TrimSpace(projectID)
	if projectID != "" {
		_, err := s.authorizeProjectScope(ctx, ac, projectID, write)
		return err
	}
	if workspaceID != "" {
		if ac.actor.AllowsWorkspace(workspaceID, write) {
			return nil
		}
		return apperr.Forbidden("token scope does not permit access to this workspace")
	}
	return apperr.Forbidden("token scope requires a workspace_id or project_id")
}

func requireScopedProjectFilter(ac authContext, projectID string) error {
	if ac.tokenScoped() && strings.TrimSpace(projectID) == "" {
		return apperr.Forbidden("project_id is required for scoped tokens")
	}
	return nil
}
