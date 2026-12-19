package api

import (
	"context"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/identity"
)

// resolveProject loads projectID from the identity service under the actor's
// organization, returning the project (including its workspace) or a mapped
// error. Org IDs always come from the authenticated actor.
func (s *server) resolveProject(ctx context.Context, actor events.Actor, projectID string) (identity.Project, error) {
	if s.identity == nil {
		return identity.Project{}, apperr.Unavailable("identity service unavailable")
	}
	project, err := s.identity.GetProject(ctx, actor, actor.OrgID, projectID)
	if err != nil {
		return identity.Project{}, err
	}
	if project.OrgID != actor.OrgID {
		return identity.Project{}, apperr.Forbidden("actor is not allowed to access this project")
	}
	if ac, ok := authFromContext(ctx); ok && !ac.actor.AllowsProject(project.ID, project.WorkspaceID, false) {
		return identity.Project{}, apperr.Forbidden("token scope does not permit read access to this project")
	}
	return project, nil
}
