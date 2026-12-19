package identity

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

const agentProfileProjection = `record::id(id) AS id, principal_id, org_id, provider, model,
	model_version, reasoning_mode, reasoning_effort, harness, harness_version, client_version,
	execution_mode, parameters_json,
	type::string(created_at) AS created_at, type::string(updated_at) AS updated_at`

// CreateHumanPrincipal creates an active human principal in orgID. Blank role
// defaults to "member"; blank email is stored as NONE.
func (s *Service) CreateHumanPrincipal(ctx context.Context, actor events.Actor, meta events.Meta, orgID, displayName, email, role string) (Principal, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return Principal{}, err
	}
	if actor.TokenScoped() {
		return Principal{}, apperr.Forbidden("principal management requires an unscoped administrative token")
	}
	cleanDisplayName, err := cleanRequired("display_name", displayName, maxNameLength)
	if err != nil {
		return Principal{}, err
	}
	cleanEmail, err := cleanOptional("email", email, maxEmailLength)
	if err != nil {
		return Principal{}, err
	}
	cleanRoleValue, err := cleanRole(role, "member")
	if err != nil {
		return Principal{}, err
	}

	var result Principal
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		exists, err := orgExistsTx(ctx, tx, orgID)
		if err != nil {
			return fmt.Errorf("identity: check organization: %w", err)
		}
		if !exists {
			return apperr.NotFound("organization not found")
		}
		principalID, err := newID(id.PrefixPrincipal)
		if err != nil {
			return err
		}
		if err := tx.Exec(ctx,
			`CREATE principal SET id = $id, org_id = $org_id, kind = 'human',
				display_name = $display_name, email = IF $email = '' THEN NONE ELSE $email END,
				role = $role, status = 'active';`,
			map[string]any{
				"id":           principalID,
				"org_id":       orgID,
				"display_name": cleanDisplayName,
				"email":        cleanEmail,
				"role":         cleanRoleValue,
			}); err != nil {
			return fmt.Errorf("identity: create human principal: %w", err)
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+principalProjection+` FROM principal WHERE id = type::record('principal', $id) LIMIT 1;`,
			map[string]any{"id": principalID})
		if err != nil {
			return fmt.Errorf("identity: read human principal: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("identity: principal %s not found after create", principalID)
		}
		principal, err := decodePrincipal(rows[0])
		if err != nil {
			return err
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "human.create",
			ResourceType:     "principal",
			ResourceID:       principalID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id": orgID,
				"principal_id":    principalID,
				"kind":            "human",
				"role":            cleanRoleValue,
			},
			Outbox: &events.OutboxInput{
				EventType:  "human.created",
				EntityType: "principal",
				EntityID:   principalID,
				Payload: map[string]any{
					"organization_id": orgID,
					"principal_id":    principalID,
					"kind":            "human",
					"role":            cleanRoleValue,
				},
			},
		}); err != nil {
			return err
		}
		result = principal
		return nil
	})
	if err != nil {
		return Principal{}, err
	}
	return result, nil
}

// CreateAgentPrincipal creates an active agent principal and its agent_profile
// in one transaction. AgentParameters are normalized then validated; blank role
// defaults to "agent". normalized.Metadata is serialized into parameters_json;
// empty optional fields are stored as NONE.
func (s *Service) CreateAgentPrincipal(ctx context.Context, actor events.Actor, meta events.Meta, orgID, displayName, role string, params agentmeta.AgentParameters) (Principal, AgentProfile, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return Principal{}, AgentProfile{}, err
	}
	if actor.TokenScoped() {
		return Principal{}, AgentProfile{}, apperr.Forbidden("principal management requires an unscoped administrative token")
	}
	cleanDisplayName, err := cleanRequired("display_name", displayName, maxNameLength)
	if err != nil {
		return Principal{}, AgentProfile{}, err
	}
	cleanRoleValue, err := cleanRole(role, "agent")
	if err != nil {
		return Principal{}, AgentProfile{}, err
	}
	if err := params.Validate(); err != nil {
		return Principal{}, AgentProfile{}, apperr.Invalid(err.Error())
	}
	normalized := params.Normalize()
	if err := normalized.Validate(); err != nil {
		return Principal{}, AgentProfile{}, apperr.Invalid(err.Error())
	}

	parametersJSON := ""
	if len(normalized.Metadata) > 0 {
		encoded, err := json.Marshal(normalized.Metadata)
		if err != nil {
			return Principal{}, AgentProfile{}, apperr.Invalid(fmt.Sprintf("metadata is not JSON-serializable: %v", err))
		}
		parametersJSON = string(encoded)
	}
	executionMode := string(normalized.ExecutionMode)

	var resultPrincipal Principal
	var resultProfile AgentProfile
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		exists, err := orgExistsTx(ctx, tx, orgID)
		if err != nil {
			return fmt.Errorf("identity: check organization: %w", err)
		}
		if !exists {
			return apperr.NotFound("organization not found")
		}
		principalID, err := newID(id.PrefixPrincipal)
		if err != nil {
			return err
		}
		profileID, err := newID(id.PrefixAgentProfile)
		if err != nil {
			return err
		}

		if err := tx.Exec(ctx,
			`CREATE principal SET id = $id, org_id = $org_id, kind = 'agent',
				display_name = $display_name, email = NONE, role = $role, status = 'active';`,
			map[string]any{
				"id":           principalID,
				"org_id":       orgID,
				"display_name": cleanDisplayName,
				"role":         cleanRoleValue,
			}); err != nil {
			return fmt.Errorf("identity: create agent principal: %w", err)
		}
		if err := tx.Exec(ctx,
			`CREATE agent_profile SET
				id = $id,
				principal_id = $principal_id,
				org_id = $org_id,
				provider = $provider,
				model = $model,
				model_version = IF $model_version = '' THEN NONE ELSE $model_version END,
				reasoning_mode = IF $reasoning_mode = '' THEN NONE ELSE $reasoning_mode END,
				reasoning_effort = IF $reasoning_effort = '' THEN NONE ELSE $reasoning_effort END,
				harness = IF $harness = '' THEN NONE ELSE $harness END,
				harness_version = IF $harness_version = '' THEN NONE ELSE $harness_version END,
				client_version = IF $client_version = '' THEN NONE ELSE $client_version END,
				execution_mode = IF $execution_mode = '' THEN NONE ELSE $execution_mode END,
				parameters_json = IF $parameters_json = '' THEN NONE ELSE $parameters_json END;`,
			map[string]any{
				"id":               profileID,
				"principal_id":     principalID,
				"org_id":           orgID,
				"provider":         normalized.Provider,
				"model":            normalized.Model,
				"model_version":    normalized.ModelVersion,
				"reasoning_mode":   normalized.ReasoningMode,
				"reasoning_effort": normalized.ReasoningEffort,
				"harness":          normalized.Harness,
				"harness_version":  normalized.HarnessVersion,
				"client_version":   normalized.ClientVersion,
				"execution_mode":   executionMode,
				"parameters_json":  parametersJSON,
			}); err != nil {
			return fmt.Errorf("identity: create agent profile: %w", err)
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+principalProjection+` FROM principal WHERE id = type::record('principal', $id) LIMIT 1;`,
			map[string]any{"id": principalID})
		if err != nil {
			return fmt.Errorf("identity: read agent principal: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("identity: principal %s not found after create", principalID)
		}
		principal, err := decodePrincipal(rows[0])
		if err != nil {
			return err
		}
		profileRows, err := queryRowsTx(ctx, tx,
			`SELECT `+agentProfileProjection+` FROM agent_profile WHERE id = type::record('agent_profile', $id) LIMIT 1;`,
			map[string]any{"id": profileID})
		if err != nil {
			return fmt.Errorf("identity: read agent profile: %w", err)
		}
		if len(profileRows) != 1 {
			return fmt.Errorf("identity: agent profile %s not found after create", profileID)
		}
		profile, err := decodeAgentProfile(profileRows[0])
		if err != nil {
			return err
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "agent.create",
			ResourceType:     "principal",
			ResourceID:       principalID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id":  orgID,
				"principal_id":     principalID,
				"agent_profile_id": profileID,
				"kind":             "agent",
				"role":             cleanRoleValue,
				"provider":         normalized.Provider,
				"model":            normalized.Model,
				"execution_mode":   executionMode,
			},
			Outbox: &events.OutboxInput{
				EventType:  "agent.created",
				EntityType: "principal",
				EntityID:   principalID,
				Payload: map[string]any{
					"organization_id":  orgID,
					"principal_id":     principalID,
					"agent_profile_id": profileID,
					"kind":             "agent",
					"role":             cleanRoleValue,
					"provider":         normalized.Provider,
					"model":            normalized.Model,
					"execution_mode":   executionMode,
				},
			},
		}); err != nil {
			return err
		}
		resultPrincipal = principal
		resultProfile = profile
		return nil
	})
	if err != nil {
		return Principal{}, AgentProfile{}, err
	}
	return resultPrincipal, resultProfile, nil
}

func decodeAgentProfile(row map[string]any) (AgentProfile, error) {
	return AgentProfile{
		ID:              stringValue(row["id"]),
		PrincipalID:     stringValue(row["principal_id"]),
		OrgID:           stringValue(row["org_id"]),
		Provider:        stringValue(row["provider"]),
		Model:           stringValue(row["model"]),
		ModelVersion:    optionalString(row, "model_version"),
		ReasoningMode:   optionalString(row, "reasoning_mode"),
		ReasoningEffort: optionalString(row, "reasoning_effort"),
		Harness:         optionalString(row, "harness"),
		HarnessVersion:  optionalString(row, "harness_version"),
		ClientVersion:   optionalString(row, "client_version"),
		ExecutionMode:   optionalString(row, "execution_mode"),
		ParametersJSON:  optionalString(row, "parameters_json"),
		CreatedAt:       stringValue(row["created_at"]),
		UpdatedAt:       stringValue(row["updated_at"]),
	}, nil
}
