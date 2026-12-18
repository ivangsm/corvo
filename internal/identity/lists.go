package identity

import (
	"context"
	"fmt"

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
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+workspaceProjection+` FROM workspace
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC LIMIT $limit;`,
		map[string]any{"org_id": orgID, "limit": normalizeListLimitArg(limit)})
	if err != nil {
		return nil, fmt.Errorf("identity: list workspaces: %w", err)
	}
	out := make([]Workspace, 0, len(rows))
	for _, row := range rows {
		ws, err := decodeWorkspace(row)
		if err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, nil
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
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, nil, err
	}
	if s == nil || s.s == nil {
		return nil, nil, fmt.Errorf("identity: store is not configured")
	}
	maxResults := normalizeListLimitArg(limit)
	principals := make([]Principal, 0)
	profiles := make([]AgentProfile, 0)
	err := s.s.Tx(ctx, func(tx *store.Tx) error {
		principalRows, err := queryRowsTx(ctx, tx,
			`SELECT `+principalProjection+` FROM principal
				WHERE org_id = $org_id
				ORDER BY created_at ASC, id ASC LIMIT $limit;`,
			map[string]any{"org_id": orgID, "limit": maxResults})
		if err != nil {
			return fmt.Errorf("list principals: %w", err)
		}
		for _, row := range principalRows {
			principal, err := decodePrincipal(row)
			if err != nil {
				return err
			}
			principals = append(principals, principal)
		}
		profileRows, err := queryRowsTx(ctx, tx,
			`SELECT `+agentProfileProjection+` FROM agent_profile
				WHERE org_id = $org_id
				ORDER BY principal_id ASC, id ASC LIMIT $limit;`,
			map[string]any{"org_id": orgID, "limit": maxResults})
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
		return nil, nil, fmt.Errorf("identity: list principals with agent profiles: %w", err)
	}
	return principals, profiles, nil
}

// ListTokens returns public token metadata for orgID ordered by created_at ASC
// then id ASC. Plaintext tokens are never stored or returned. The returned
// slice is always non-nil. An optional limit defaults to 200 and is capped at
// 200.
func (s *Service) ListTokens(ctx context.Context, actor events.Actor, orgID string, limit ...int) ([]TokenMetadata, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+tokenProjection+` FROM api_token
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC LIMIT $limit;`,
		map[string]any{"org_id": orgID, "limit": normalizeListLimitArg(limit)})
	if err != nil {
		return nil, fmt.Errorf("identity: list tokens: %w", err)
	}
	out := make([]TokenMetadata, 0, len(rows))
	for _, row := range rows {
		token, err := decodeToken(row)
		if err != nil {
			return nil, err
		}
		out = append(out, token)
	}
	return out, nil
}
