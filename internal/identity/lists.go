package identity

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/events"
)

// ListWorkspaces returns workspaces in orgID ordered by created_at ASC then id
// ASC. The returned slice is always non-nil.
func (s *Service) ListWorkspaces(ctx context.Context, actor events.Actor, orgID string) ([]Workspace, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+workspaceProjection+` FROM workspace
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org_id": orgID})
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
// created_at ASC then id ASC. The returned slice is always non-nil.
func (s *Service) ListPrincipals(ctx context.Context, actor events.Actor, orgID string) ([]Principal, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+principalProjection+` FROM principal
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org_id": orgID})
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
// principal_id ASC then id ASC. The returned slice is always non-nil.
func (s *Service) ListAgentProfiles(ctx context.Context, actor events.Actor, orgID string) ([]AgentProfile, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+agentProfileProjection+` FROM agent_profile
			WHERE org_id = $org_id
			ORDER BY principal_id ASC, id ASC;`,
		map[string]any{"org_id": orgID})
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

// ListTokens returns public token metadata for orgID ordered by created_at ASC
// then id ASC. Plaintext tokens are never stored or returned. The returned
// slice is always non-nil.
func (s *Service) ListTokens(ctx context.Context, actor events.Actor, orgID string) ([]TokenMetadata, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if s == nil || s.s == nil {
		return nil, fmt.Errorf("identity: store is not configured")
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+tokenProjection+` FROM api_token
			WHERE org_id = $org_id
			ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org_id": orgID})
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
