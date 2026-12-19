package identity

import "github.com/ivangsm/corvo/internal/events"

// Organization is an isolation boundary (tenant).
type Organization struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Workspace groups members, agents, and projects within an organization.
type Workspace struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Project belongs to one organization and workspace.
type Project struct {
	ID          string  `json:"id"`
	OrgID       string  `json:"org_id"`
	WorkspaceID string  `json:"workspace_id"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

// Principal is a human or agent identity scoped to an organization.
type Principal struct {
	ID          string  `json:"id"`
	OrgID       string  `json:"org_id"`
	Kind        string  `json:"kind"`
	DisplayName string  `json:"display_name"`
	Email       *string `json:"email,omitempty"`
	Role        string  `json:"role"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

// AgentProfile stores declared agent metadata for an agent principal.
type AgentProfile struct {
	ID              string  `json:"id"`
	PrincipalID     string  `json:"principal_id"`
	OrgID           string  `json:"org_id"`
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	ModelVersion    *string `json:"model_version,omitempty"`
	ReasoningMode   *string `json:"reasoning_mode,omitempty"`
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
	Harness         *string `json:"harness,omitempty"`
	HarnessVersion  *string `json:"harness_version,omitempty"`
	ClientVersion   *string `json:"client_version,omitempty"`
	ExecutionMode   *string `json:"execution_mode,omitempty"`
	ParametersJSON  *string `json:"parameters_json,omitempty"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}

// TokenMetadata is the public, non-secret metadata of an API token.
type TokenMetadata struct {
	ID          string              `json:"id"`
	OrgID       string              `json:"org_id"`
	PrincipalID string              `json:"principal_id"`
	TokenHint   string              `json:"token_hint"`
	Label       string              `json:"label"`
	Status      string              `json:"status"`
	ExpiresAt   *string             `json:"expires_at,omitempty"`
	CreatedAt   string              `json:"created_at"`
	LastUsedAt  *string             `json:"last_used_at,omitempty"`
	RevokedAt   *string             `json:"revoked_at,omitempty"`
	Scopes      []events.TokenScope `json:"scopes"`
}

// IssuedToken returns a plaintext token exactly once alongside its metadata.
type IssuedToken struct {
	Plain string        `json:"plain"`
	Token TokenMetadata `json:"token"`
}

// Authenticated is the result of authenticating an API token.
type Authenticated struct {
	Principal    Principal     `json:"principal"`
	AgentProfile *AgentProfile `json:"agent_profile,omitempty"`
	Token        TokenMetadata `json:"token"`
}

// BootstrapInput describes the first organization and owner to create.
type BootstrapInput struct {
	OrganizationName string `json:"organization_name"`
	OwnerDisplayName string `json:"owner_display_name"`
	OwnerEmail       string `json:"owner_email"`
}

// BootstrapResult returns the bootstrapped organization, owner, and token.
type BootstrapResult struct {
	Organization Organization `json:"organization"`
	Owner        Principal    `json:"owner"`
	Token        IssuedToken  `json:"token"`
}
