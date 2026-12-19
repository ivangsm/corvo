package identity

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/apperr"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/store"
)

const (
	defaultListLimit = 200
	maxListLimit     = 200
)

func normalizeListLimitArg(limit []int) int {
	if len(limit) == 0 || limit[0] <= 0 {
		return defaultListLimit
	}
	if limit[0] > maxListLimit {
		return maxListLimit
	}
	return limit[0]
}

// ListWorkspaces returns workspaces in orgID ordered by created_at ASC then id
// ASC. The returned slice is always non-nil. An optional limit defaults to 200
// and is capped at 200.
func (s *Service) ListWorkspaces(ctx context.Context, actor events.Actor, orgID string, limit ...int) ([]Workspace, error) {
	items, _, err := s.ListWorkspacesPage(ctx, actor, orgID, normalizeListLimitArg(limit), 0)
	return items, err
}

func (s *Service) ListWorkspacesPage(ctx context.Context, actor events.Actor, orgID string, limit, offset int) ([]Workspace, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	if s == nil || s.s == nil {
		return nil, false, fmt.Errorf("identity: store is not configured")
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	query := `SELECT ` + workspaceProjection + ` FROM workspace WHERE org_id = $org_id`
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if actor.TokenScoped() {
		allowed := make(map[string]bool)
		order := make([]string, 0, len(actor.Scopes))
		projectScopeIDs := make([]string, 0)
		for _, scope := range actor.Scopes {
			switch scope.Type {
			case "workspace":
				if scope.ID != "" && !allowed[scope.ID] {
					allowed[scope.ID] = true
					order = append(order, scope.ID)
				}
			case "project":
				if scope.ID != "" {
					projectScopeIDs = append(projectScopeIDs, scope.ID)
				}
			}
		}
		if len(projectScopeIDs) > 0 {
			rows, err := queryRows(ctx, s.s,
				`SELECT workspace_id FROM project WHERE org_id = $org_id AND record::id(id) IN $project_ids;`,
				map[string]any{"org_id": orgID, "project_ids": projectScopeIDs})
			if err != nil {
				return nil, false, fmt.Errorf("identity: resolve scoped project workspaces: %w", err)
			}
			for _, row := range rows {
				workspaceID := stringValue(row["workspace_id"])
				if workspaceID != "" && !allowed[workspaceID] {
					allowed[workspaceID] = true
					order = append(order, workspaceID)
				}
			}
		}
		if len(order) == 0 {
			return []Workspace{}, false, nil
		}
		query += ` AND record::id(id) IN $workspace_ids`
		vars["workspace_ids"] = order
	}
	query += ` ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, s.s, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("identity: list workspaces: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]Workspace, 0, len(rows))
	for _, row := range rows {
		ws, err := decodeWorkspace(row)
		if err != nil {
			return nil, false, err
		}
		out = append(out, ws)
	}
	return out, hasMore, nil
}

// ListPrincipals returns human and agent principals in orgID ordered by
// created_at ASC then id ASC. The returned slice is always non-nil. An optional
// limit defaults to 200 and is capped at 200.
func (s *Service) ListPrincipals(ctx context.Context, actor events.Actor, orgID string, limit ...int) ([]Principal, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+principalProjection+` FROM principal
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC LIMIT $limit;`,
		map[string]any{"org_id": orgID, "limit": normalizeListLimitArg(limit)})
	if err != nil {
		return nil, fmt.Errorf("identity: list principals: %w", err)
	}
	out := make([]Principal, 0, len(rows))
	for _, row := range rows {
		principal, err := decodePrincipal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, principal)
	}
	return out, nil
}

// ListAgentProfiles returns declared agent profiles in orgID ordered by
// principal_id ASC then id ASC. The returned slice is always non-nil. An
// optional limit defaults to 200 and is capped at 200.
func (s *Service) ListAgentProfiles(ctx context.Context, actor events.Actor, orgID string, limit ...int) ([]AgentProfile, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+agentProfileProjection+` FROM agent_profile
			WHERE org_id = $org_id
			ORDER BY principal_id ASC, id ASC LIMIT $limit;`,
		map[string]any{"org_id": orgID, "limit": normalizeListLimitArg(limit)})
	if err != nil {
		return nil, fmt.Errorf("identity: list agent profiles: %w", err)
	}
	out := make([]AgentProfile, 0, len(rows))
	for _, row := range rows {
		profile, err := decodeAgentProfile(row)
		if err != nil {
			return nil, err
		}
		out = append(out, profile)
	}
	return out, nil
}

// ListPrincipalsWithAgentProfiles returns principals and their declared agent
// profiles from one consistent transaction snapshot so concurrent agent
// creation cannot produce orphan principals or profiles in the response.
func (s *Service) ListPrincipalsWithAgentProfiles(ctx context.Context, actor events.Actor, orgID string, limit ...int) ([]Principal, []AgentProfile, error) {
	principals, profiles, _, err := s.ListPrincipalsWithAgentProfilesPage(ctx, actor, orgID, normalizeListLimitArg(limit), 0)
	return principals, profiles, err
}

func (s *Service) ListPrincipalsWithAgentProfilesPage(ctx context.Context, actor events.Actor, orgID string, limit, offset int) ([]Principal, []AgentProfile, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, nil, false, err
	}
	if s == nil || s.s == nil {
		return nil, nil, false, fmt.Errorf("identity: store is not configured")
	}
	if offset < 0 {
		return nil, nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	principals := make([]Principal, 0)
	profiles := make([]AgentProfile, 0)
	hasMore := false
	err := s.s.Tx(ctx, func(tx *store.Tx) error {
		principalRows, err := queryRowsTx(ctx, tx,
			`SELECT `+principalProjection+` FROM principal
				WHERE org_id = $org_id
				ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`,
			map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset})
		if err != nil {
			return fmt.Errorf("list principals: %w", err)
		}
		hasMore = len(principalRows) > limit
		if hasMore {
			principalRows = principalRows[:limit]
		}
		for _, row := range principalRows {
			principal, err := decodePrincipal(row)
			if err != nil {
				return err
			}
			principals = append(principals, principal)
		}
		if len(principals) == 0 {
			return nil
		}
		principalIDs := make([]string, 0, len(principals))
		for i := range principals {
			principalIDs = append(principalIDs, principals[i].ID)
		}
		profileRows, err := queryRowsTx(ctx, tx,
			`SELECT `+agentProfileProjection+` FROM agent_profile
				WHERE org_id = $org_id AND principal_id IN $principal_ids
				ORDER BY principal_id ASC, id ASC;`,
			map[string]any{"org_id": orgID, "principal_ids": principalIDs})
		if err != nil {
			return fmt.Errorf("list agent profiles: %w", err)
		}
		for _, row := range profileRows {
			profile, err := decodeAgentProfile(row)
			if err != nil {
				return err
			}
			profiles = append(profiles, profile)
		}
		return nil
	})
	if err != nil {
		return nil, nil, false, fmt.Errorf("identity: list principals with agent profiles: %w", err)
	}
	return principals, profiles, hasMore, nil
}

// ListTokens returns public token metadata for orgID ordered by created_at ASC
// then id ASC. Plaintext tokens are never stored or returned. The returned
// slice is always non-nil. An optional limit defaults to 200 and is capped at
// 200.
func (s *Service) ListTokens(ctx context.Context, actor events.Actor, orgID string, limit ...int) ([]TokenMetadata, error) {
	items, _, err := s.ListTokensPage(ctx, actor, orgID, normalizeListLimitArg(limit), 0)
	return items, err
}

func (s *Service) ListTokensPage(ctx context.Context, actor events.Actor, orgID string, limit, offset int) ([]TokenMetadata, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	if s == nil || s.s == nil {
		return nil, false, fmt.Errorf("identity: store is not configured")
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	rows, err := queryRows(ctx, s.s,
		`SELECT `+tokenProjection+` FROM api_token
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`,
		map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset})
	if err != nil {
		return nil, false, fmt.Errorf("identity: list tokens: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]TokenMetadata, 0, len(rows))
	for _, row := range rows {
		token, err := decodeToken(row)
		if err != nil {
			return nil, false, err
		}
		out = append(out, token)
	}
	return out, hasMore, nil
}
