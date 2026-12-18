package identity

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

// GetProject returns the project projectID scoped to orgID. It verifies
// actor.OrgID == orgID and returns apperr.NotFound when the project does not
// exist in orgID, avoiding cross-tenant existence disclosure.
func (s *Service) GetProject(ctx context.Context, actor events.Actor, orgID, projectID string) (Project, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Project{}, err
	}
	if s == nil || s.s == nil {
		return Project{}, fmt.Errorf("identity: store is not configured")
	}
	cleanProjectID, err := cleanRequired("project_id", projectID, maxLabelLength)
	if err != nil {
		return Project{}, err
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+projectProjection+` FROM project
			WHERE id = type::record('project', $project_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"project_id": cleanProjectID, "org_id": orgID})
	if err != nil {
		return Project{}, fmt.Errorf("identity: read project: %w", err)
	}
	if len(rows) == 0 {
		return Project{}, apperr.NotFound("project not found")
	}
	return decodeProject(rows[0])
}
