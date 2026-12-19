package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auth"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

var errBootstrapLockRace = errors.New("identity: bootstrap lock transaction conflict")

func isBootstrapLockRace(err error) bool {
	if err == nil {
		return false
	}
	if store.IsConflict(err) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{"already exists", "already contains", "unique"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

const (
	organizationProjection = `record::id(id) AS id, name,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	workspaceProjection = `record::id(id) AS id, org_id, name,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	projectProjection = `record::id(id) AS id, org_id, workspace_id, name, description,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	principalProjection = `record::id(id) AS id, org_id, kind, display_name, email, role, status,
		type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`
	tokenProjection = `record::id(id) AS id, org_id, principal_id, token_hint, label, status,
		IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at,
		type::string(created_at) AS created_at,
		IF last_used_at = NONE THEN NONE ELSE type::string(last_used_at) END AS last_used_at,
		IF revoked_at = NONE THEN NONE ELSE type::string(revoked_at) END AS revoked_at,
		IF scopes_json = NONE THEN "[]" ELSE scopes_json END AS scopes_json,
		(expires_at != NONE AND expires_at <= time::now()) AS expired`
)

// Bootstrap creates the first organization, its owner human principal, and an
// initial API token in one transaction together with the audit and outbox
// events. Bootstrap is single-use: a fixed-id system_lock row is created in the
// same transaction so concurrent or subsequent attempts return apperr.Conflict
// without creating any organization, principal, token, or event. The synthetic
// audit actor is PrincipalID "bootstrap", Kind "system". The service does not
// verify the bootstrap secret; the HTTP layer does.
func (s *Service) Bootstrap(ctx context.Context, meta events.Meta, in BootstrapInput) (BootstrapResult, error) {
	orgName, err := cleanRequired("organization_name", in.OrganizationName, maxNameLength)
	if err != nil {
		return BootstrapResult{}, err
	}
	ownerName, err := cleanRequired("owner_display_name", in.OwnerDisplayName, maxNameLength)
	if err != nil {
		return BootstrapResult{}, err
	}
	email, err := cleanOptional("owner_email", in.OwnerEmail, maxEmailLength)
	if err != nil {
		return BootstrapResult{}, err
	}

	var result BootstrapResult
	err = s.withTx(ctx, "", func(tx *store.Tx) error {
		lockRows, err := queryRowsTx(ctx, tx,
			`SELECT record::id(id) AS id FROM system_lock WHERE id = type::record('system_lock', 'bootstrap') LIMIT 1;`, nil)
		if err != nil {
			return fmt.Errorf("identity: read bootstrap lock: %w", err)
		}
		if len(lockRows) > 0 {
			return apperr.Conflict("bootstrap has already been completed")
		}
		orgRows, err := queryRowsTx(ctx, tx,
			`SELECT record::id(id) AS id FROM organization LIMIT 1;`, nil)
		if err != nil {
			return fmt.Errorf("identity: check existing organizations: %w", err)
		}
		if len(orgRows) > 0 {
			return apperr.Conflict("bootstrap has already been completed")
		}
		if err := tx.Exec(ctx, `CREATE system_lock SET id = 'bootstrap';`, nil); err != nil {
			if isBootstrapLockRace(err) {
				return errBootstrapLockRace
			}
			return fmt.Errorf("identity: acquire bootstrap lock: %w", err)
		}

		orgID, err := newID(id.PrefixOrganization)
		if err != nil {
			return err
		}
		ownerID, err := newID(id.PrefixPrincipal)
		if err != nil {
			return err
		}
		tokenID, err := newID(id.PrefixAPIToken)
		if err != nil {
			return err
		}
		plain, tokenHash, tokenHint, err := auth.GenerateToken()
		if err != nil {
			return fmt.Errorf("identity: generate bootstrap token: %w", err)
		}

		if err := tx.Exec(ctx,
			`CREATE organization SET id = $id, name = $name;`,
			map[string]any{"id": orgID, "name": orgName}); err != nil {
			return fmt.Errorf("identity: create organization: %w", err)
		}
		orgRows, err = queryRowsTx(ctx, tx,
			`SELECT `+organizationProjection+` FROM organization WHERE id = type::record('organization', $id) LIMIT 1;`,
			map[string]any{"id": orgID})
		if err != nil {
			return fmt.Errorf("identity: read organization: %w", err)
		}
		if len(orgRows) != 1 {
			return fmt.Errorf("identity: organization %s not found after create", orgID)
		}
		org, err := decodeOrganization(orgRows[0])
		if err != nil {
			return err
		}

		if err := tx.Exec(ctx,
			`CREATE principal SET id = $id, org_id = $org_id, kind = 'human',
				display_name = $display_name, email = IF $email = '' THEN NONE ELSE $email END,
				role = 'owner', status = 'active';`,
			map[string]any{
				"id":           ownerID,
				"org_id":       orgID,
				"display_name": ownerName,
				"email":        email,
			}); err != nil {
			return fmt.Errorf("identity: create owner principal: %w", err)
		}
		principalRows, err := queryRowsTx(ctx, tx,
			`SELECT `+principalProjection+` FROM principal WHERE id = type::record('principal', $id) LIMIT 1;`,
			map[string]any{"id": ownerID})
		if err != nil {
			return fmt.Errorf("identity: read owner principal: %w", err)
		}
		if len(principalRows) != 1 {
			return fmt.Errorf("identity: owner principal %s not found after create", ownerID)
		}
		owner, err := decodePrincipal(principalRows[0])
		if err != nil {
			return err
		}

		if err := tx.Exec(ctx,
			`CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id,
				token_hash = $token_hash, token_hint = $token_hint, label = 'bootstrap', status = 'active';`,
			map[string]any{
				"id":           tokenID,
				"org_id":       orgID,
				"principal_id": ownerID,
				"token_hash":   tokenHash,
				"token_hint":   tokenHint,
			}); err != nil {
			return fmt.Errorf("identity: create bootstrap token: %w", err)
		}
		tokenRows, err := queryRowsTx(ctx, tx,
			`SELECT `+tokenProjection+` FROM api_token WHERE id = type::record('api_token', $id) LIMIT 1;`,
			map[string]any{"id": tokenID})
		if err != nil {
			return fmt.Errorf("identity: read bootstrap token: %w", err)
		}
		if len(tokenRows) != 1 {
			return fmt.Errorf("identity: bootstrap token %s not found after create", tokenID)
		}
		tokenMeta, err := decodeToken(tokenRows[0])
		if err != nil {
			return err
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: "bootstrap",
			ActorKind:        "system",
			Action:           "organization.bootstrap",
			ResourceType:     "organization",
			ResourceID:       orgID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id":    orgID,
				"organization_name":  orgName,
				"owner_principal_id": ownerID,
				"owner_kind":         "human",
				"owner_role":         "owner",
			},
			Outbox: &events.OutboxInput{
				EventType:  "organization.bootstrap",
				EntityType: "organization",
				EntityID:   orgID,
				Payload: map[string]any{
					"organization_id":    orgID,
					"owner_principal_id": ownerID,
				},
			},
		}); err != nil {
			return err
		}

		result = BootstrapResult{
			Organization: org,
			Owner:        owner,
			Token: IssuedToken{
				Plain: plain,
				Token: tokenMeta,
			},
		}
		return nil
	})
	if err != nil {
		return BootstrapResult{}, err
	}
	return result, nil
}

// CreateWorkspace creates a workspace in orgID. It verifies actor.OrgID == orgID
// and that the organization exists. The audit event is written to the new
// workspace's chain (workspace:<id>).
func (s *Service) CreateWorkspace(ctx context.Context, actor events.Actor, meta events.Meta, orgID, name string) (Workspace, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return Workspace{}, err
	}
	if actor.TokenScoped() {
		return Workspace{}, apperr.Forbidden("workspace creation requires an unscoped administrative token")
	}
	cleanName, err := cleanRequired("name", name, maxNameLength)
	if err != nil {
		return Workspace{}, err
	}

	var result Workspace
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		exists, err := orgExistsTx(ctx, tx, orgID)
		if err != nil {
			return fmt.Errorf("identity: check organization: %w", err)
		}
		if !exists {
			return apperr.NotFound("organization not found")
		}
		wsID, err := newID(id.PrefixWorkspace)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE workspace SET id = $id, org_id = $org_id, name = $name;`,
			map[string]any{"id": wsID, "org_id": orgID, "name": cleanName}); err != nil {
			return fmt.Errorf("identity: create workspace: %w", err)
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+workspaceProjection+` FROM workspace WHERE id = type::record('workspace', $id) LIMIT 1;`,
			map[string]any{"id": wsID})
		if err != nil {
			return fmt.Errorf("identity: read workspace: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("identity: workspace %s not found after create", wsID)
		}
		ws, err := decodeWorkspace(rows[0])
		if err != nil {
			return err
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      wsID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "workspace.create",
			ResourceType:     "workspace",
			ResourceID:       wsID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id": orgID,
				"workspace_id":    wsID,
				"name":            cleanName,
			},
			Outbox: &events.OutboxInput{
				EventType:  "workspace.created",
				EntityType: "workspace",
				EntityID:   wsID,
				Payload: map[string]any{
					"organization_id": orgID,
					"workspace_id":    wsID,
					"name":            cleanName,
				},
			},
		}); err != nil {
			return err
		}
		result = ws
		return nil
	})
	if err != nil {
		return Workspace{}, err
	}
	return result, nil
}

// CreateProject creates a project in workspaceID under orgID. description is
// optional; blank descriptions are stored as NONE and returned as nil.
func (s *Service) CreateProject(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, name, description string) (Project, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return Project{}, err
	}
	if actor.TokenScoped() && !actor.AllowsWorkspace(workspaceID, true) {
		return Project{}, apperr.Forbidden("token scope does not permit creating projects in this workspace")
	}
	cleanName, err := cleanRequired("name", name, maxNameLength)
	if err != nil {
		return Project{}, err
	}
	cleanDescription, err := cleanOptional("description", description, maxDescriptionLength)
	if err != nil {
		return Project{}, err
	}

	var result Project
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		exists, err := orgExistsTx(ctx, tx, orgID)
		if err != nil {
			return fmt.Errorf("identity: check organization: %w", err)
		}
		if !exists {
			return apperr.NotFound("organization not found")
		}
		wsRows, err := queryRowsTx(ctx, tx,
			`SELECT record::id(id) AS id, org_id FROM workspace WHERE id = type::record('workspace', $workspace_id) LIMIT 1;`,
			map[string]any{"workspace_id": workspaceID})
		if err != nil {
			return fmt.Errorf("identity: read workspace: %w", err)
		}
		if len(wsRows) == 0 || stringValue(wsRows[0]["org_id"]) != orgID {
			return apperr.NotFound("workspace not found")
		}

		projectID, err := newID(id.PrefixProject)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
				name = $name, description = IF $description = '' THEN NONE ELSE $description END;`,
			map[string]any{
				"id":           projectID,
				"org_id":       orgID,
				"workspace_id": workspaceID,
				"name":         cleanName,
				"description":  cleanDescription,
			}); err != nil {
			return fmt.Errorf("identity: create project: %w", err)
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+projectProjection+` FROM project WHERE id = type::record('project', $id) LIMIT 1;`,
			map[string]any{"id": projectID})
		if err != nil {
			return fmt.Errorf("identity: read project: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("identity: project %s not found after create", projectID)
		}
		project, err := decodeProject(rows[0])
		if err != nil {
			return err
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "project.create",
			ResourceType:     "project",
			ResourceID:       projectID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id": orgID,
				"workspace_id":    workspaceID,
				"project_id":      projectID,
				"name":            cleanName,
			},
			Outbox: &events.OutboxInput{
				EventType:  "project.created",
				EntityType: "project",
				EntityID:   projectID,
				Payload: map[string]any{
					"organization_id": orgID,
					"workspace_id":    workspaceID,
					"project_id":      projectID,
					"name":            cleanName,
				},
			},
		}); err != nil {
			return err
		}
		result = project
		return nil
	})
	if err != nil {
		return Project{}, err
	}
	return result, nil
}

// ListProjects returns projects in orgID ordered by created_at ASC then id ASC.
// If workspaceID is nonempty, it must exist in orgID and results are filtered
// to that workspace. The returned slice is always non-nil.
func (s *Service) ListProjects(ctx context.Context, actor events.Actor, orgID, workspaceID string, limit ...int) ([]Project, error) {
	items, _, err := s.ListProjectsPage(ctx, actor, orgID, workspaceID, normalizeListLimitArg(limit), 0)
	return items, err
}

func (s *Service) ListProjectsPage(ctx context.Context, actor events.Actor, orgID, workspaceID string, limit, offset int) ([]Project, bool, error) {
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
	var scopeWorkspaceIDs, scopeProjectIDs []string
	if actor.TokenScoped() {
		for _, scope := range actor.Scopes {
			switch scope.Type {
			case "workspace":
				if scope.ID != "" {
					scopeWorkspaceIDs = append(scopeWorkspaceIDs, scope.ID)
				}
			case "project":
				if scope.ID != "" {
					scopeProjectIDs = append(scopeProjectIDs, scope.ID)
				}
			}
		}
	}
	buildQuery := func(workspaceFilter bool) (string, map[string]any) {
		query := `SELECT ` + projectProjection + ` FROM project WHERE org_id = $org_id`
		vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
		if workspaceFilter {
			query += ` AND workspace_id = $workspace_id`
			vars["workspace_id"] = workspaceID
		}
		if actor.TokenScoped() {
			clauses := make([]string, 0, 2)
			if len(scopeWorkspaceIDs) > 0 {
				clauses = append(clauses, `workspace_id IN $workspace_ids`)
				vars["workspace_ids"] = scopeWorkspaceIDs
			}
			if len(scopeProjectIDs) > 0 {
				clauses = append(clauses, `record::id(id) IN $project_ids`)
				vars["project_ids"] = scopeProjectIDs
			}
			if len(clauses) == 0 {
				return "", nil
			}
			query += ` AND (` + strings.Join(clauses, ` OR `) + `)`
		}
		query += ` ORDER BY created_at ASC, id ASC LIMIT $limit START $offset;`
		return query, vars
	}
	if workspaceID != "" {
		wsRows, err := queryRows(ctx, s.s,
			`SELECT record::id(id) AS id, org_id FROM workspace WHERE id = type::record('workspace', $workspace_id) LIMIT 1;`,
			map[string]any{"workspace_id": workspaceID})
		if err != nil {
			return nil, false, fmt.Errorf("identity: read workspace: %w", err)
		}
		if len(wsRows) == 0 || stringValue(wsRows[0]["org_id"]) != orgID {
			return nil, false, apperr.NotFound("workspace not found")
		}
	}
	query, vars := buildQuery(workspaceID != "")
	if query == "" {
		return []Project{}, false, nil
	}
	rows, err := queryRows(ctx, s.s, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("identity: list projects: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items, err := decodeProjects(rows)
	return items, hasMore, err
}

func decodeOrganization(row map[string]any) (Organization, error) {
	return Organization{
		ID:        stringValue(row["id"]),
		Name:      stringValue(row["name"]),
		CreatedAt: stringValue(row["created_at"]),
		UpdatedAt: stringValue(row["updated_at"]),
	}, nil
}

func decodeWorkspace(row map[string]any) (Workspace, error) {
	return Workspace{
		ID:        stringValue(row["id"]),
		OrgID:     stringValue(row["org_id"]),
		Name:      stringValue(row["name"]),
		CreatedAt: stringValue(row["created_at"]),
		UpdatedAt: stringValue(row["updated_at"]),
	}, nil
}

func decodeProject(row map[string]any) (Project, error) {
	return Project{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		WorkspaceID: stringValue(row["workspace_id"]),
		Name:        stringValue(row["name"]),
		Description: optionalString(row, "description"),
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}, nil
}

func decodeProjects(rows []map[string]any) ([]Project, error) {
	out := make([]Project, 0, len(rows))
	for _, row := range rows {
		project, err := decodeProject(row)
		if err != nil {
			return nil, err
		}
		out = append(out, project)
	}
	return out, nil
}

func decodePrincipal(row map[string]any) (Principal, error) {
	return Principal{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		Kind:        stringValue(row["kind"]),
		DisplayName: stringValue(row["display_name"]),
		Email:       optionalString(row, "email"),
		Role:        stringValue(row["role"]),
		Status:      stringValue(row["status"]),
		CreatedAt:   stringValue(row["created_at"]),
		UpdatedAt:   stringValue(row["updated_at"]),
	}, nil
}

func decodeToken(row map[string]any) (TokenMetadata, error) {
	scopes := []events.TokenScope{}
	if rawValue, ok := row["scopes_json"]; ok && rawValue != nil {
		raw := strings.TrimSpace(stringValue(rawValue))
		if raw != "" && raw != "NONE" {
			if raw == "null" {
				return TokenMetadata{}, fmt.Errorf("identity: decode token scopes: null is not a valid scope list")
			}
			var decoded []events.TokenScope
			if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
				return TokenMetadata{}, fmt.Errorf("identity: decode token scopes: %w", err)
			}
			if decoded == nil {
				return TokenMetadata{}, fmt.Errorf("identity: decode token scopes: null is not a valid scope list")
			}
			normalized, err := validateTokenScopeShape(decoded)
			if err != nil {
				return TokenMetadata{}, fmt.Errorf("identity: decode token scopes: %w", err)
			}
			scopes = normalized
		}
	}
	return TokenMetadata{
		ID:          stringValue(row["id"]),
		OrgID:       stringValue(row["org_id"]),
		PrincipalID: stringValue(row["principal_id"]),
		TokenHint:   stringValue(row["token_hint"]),
		Label:       stringValue(row["label"]),
		Status:      stringValue(row["status"]),
		ExpiresAt:   optionalString(row, "expires_at"),
		CreatedAt:   stringValue(row["created_at"]),
		LastUsedAt:  optionalString(row, "last_used_at"),
		RevokedAt:   optionalString(row, "revoked_at"),
		Scopes:      scopes,
	}, nil
}
