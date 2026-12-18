package identity

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auth"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

const invalidTokenMessage = "invalid or expired token"

const tokenAuthProjection = `record::id(id) AS id, org_id, principal_id, token_hash, token_hint, label, status,
			IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at,
			type::string(created_at) AS created_at,
			IF last_used_at = NONE THEN NONE ELSE type::string(last_used_at) END AS last_used_at,
			IF revoked_at = NONE THEN NONE ELSE type::string(revoked_at) END AS revoked_at,
			(expires_at != NONE AND expires_at <= time::now()) AS expired`

// IssueToken creates an API token for an active principal in orgID. Label is
// required and must be nonblank. expiresAt is optional; when set it is stored
// as a SurrealDB datetime. The plaintext token is returned exactly once and is
// never written to audit metadata or outbox payloads; only its hash is stored.
func (s *Service) IssueToken(ctx context.Context, actor events.Actor, meta events.Meta, orgID, principalID, label string, expiresAt *time.Time) (IssuedToken, error) {
	if err := requireAdminActor(actor, orgID); err != nil {
		return IssuedToken{}, err
	}
	if strings.TrimSpace(principalID) == "" {
		return IssuedToken{}, apperr.Invalid("principal_id is required")
	}
	cleanLabel, err := cleanRequired("label", label, maxLabelLength)
	if err != nil {
		return IssuedToken{}, err
	}
	hasExpires := expiresAt != nil
	var expiresValue time.Time
	expiresText := ""
	if hasExpires {
		expiresValue = expiresAt.UTC()
		expiresText = expiresValue.Format(time.RFC3339Nano)
	}

	var result IssuedToken
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		principalRows, err := queryRowsTx(ctx, tx,
			`SELECT record::id(id) AS id, kind, status FROM principal
				WHERE id = type::record('principal', $principal_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"principal_id": principalID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("identity: read principal: %w", err)
		}
		if len(principalRows) == 0 {
			return apperr.NotFound("principal not found")
		}
		if stringValue(principalRows[0]["status"]) != "active" {
			return apperr.Invalid("principal is not active")
		}

		tokenID, err := newID(id.PrefixAPIToken)
		if err != nil {
			return err
		}
		plain, tokenHash, tokenHint, err := auth.GenerateToken()
		if err != nil {
			return fmt.Errorf("identity: generate token: %w", err)
		}

		if err := tx.Exec(ctx,
			`CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id,
				token_hash = $token_hash, token_hint = $token_hint, label = $label, status = 'active',
				expires_at = IF $has_expires THEN $expires_at ELSE NONE END;`,
			map[string]any{
				"id":           tokenID,
				"org_id":       orgID,
				"principal_id": principalID,
				"token_hash":   tokenHash,
				"token_hint":   tokenHint,
				"label":        cleanLabel,
				"has_expires":  hasExpires,
				"expires_at":   expiresValue,
			}); err != nil {
			return fmt.Errorf("identity: create api token: %w", err)
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+tokenProjection+` FROM api_token WHERE id = type::record('api_token', $id) LIMIT 1;`,
			map[string]any{"id": tokenID})
		if err != nil {
			return fmt.Errorf("identity: read api token: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("identity: token %s not found after create", tokenID)
		}
		tokenMeta, err := decodeToken(rows[0])
		if err != nil {
			return err
		}

		auditMetadata := map[string]any{
			"organization_id": orgID,
			"token_id":        tokenID,
			"token_hint":      tokenHint,
			"principal_id":    principalID,
			"label":           cleanLabel,
		}
		outboxPayload := map[string]any{
			"organization_id": orgID,
			"token_id":        tokenID,
			"token_hint":      tokenHint,
			"principal_id":    principalID,
			"label":           cleanLabel,
		}
		if expiresText != "" {
			auditMetadata["expires_at"] = expiresText
			outboxPayload["expires_at"] = expiresText
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "token.issue",
			ResourceType:     "api_token",
			ResourceID:       tokenID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMetadata,
			Outbox: &events.OutboxInput{
				EventType:  "token.issued",
				EntityType: "api_token",
				EntityID:   tokenID,
				Payload:    outboxPayload,
			},
		}); err != nil {
			return err
		}

		result = IssuedToken{Plain: plain, Token: tokenMeta}
		return nil
	})
	if err != nil {
		return IssuedToken{}, err
	}
	return result, nil
}

// RevokeToken marks a token in orgID as revoked. Administrators (owner/admin)
// may revoke any token in their organization; a non-administrative principal
// may revoke only a token they own (self-revoke on logout). Revocation is
// idempotent: if the token is already revoked, RevokeToken returns nil without
// writing another audit or outbox event.
func (s *Service) RevokeToken(ctx context.Context, actor events.Actor, meta events.Meta, orgID, tokenID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if strings.TrimSpace(tokenID) == "" {
		return apperr.Invalid("token_id is required")
	}
	isAdmin := events.IsAdminActor(actor)
	return s.withTx(ctx, orgID, func(tx *store.Tx) error {
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+tokenProjection+` FROM api_token
				WHERE id = type::record('api_token', $token_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"token_id": tokenID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("identity: read api token: %w", err)
		}
		if len(rows) == 0 {
			if !isAdmin {
				return apperr.Forbidden("administrative human role (owner or admin) is required to revoke another principal's token")
			}
			return apperr.NotFound("token not found")
		}
		tokenMeta, err := decodeToken(rows[0])
		if err != nil {
			return err
		}
		if !isAdmin && tokenMeta.PrincipalID != actor.PrincipalID {
			return apperr.Forbidden("administrative human role (owner or admin) is required to revoke another principal's token")
		}
		if tokenMeta.Status == "revoked" {
			return nil
		}

		if err := tx.Exec(ctx,
			`UPDATE api_token SET status = 'revoked', revoked_at = time::now()
				WHERE id = type::record('api_token', $token_id) AND org_id = $org_id;`,
			map[string]any{"token_id": tokenID, "org_id": orgID}); err != nil {
			return fmt.Errorf("identity: revoke api token: %w", err)
		}
		checkRows, err := queryRowsTx(ctx, tx,
			`SELECT `+tokenProjection+` FROM api_token
				WHERE id = type::record('api_token', $token_id) AND org_id = $org_id LIMIT 1;`,
			map[string]any{"token_id": tokenID, "org_id": orgID})
		if err != nil {
			return fmt.Errorf("identity: verify token revocation: %w", err)
		}
		if len(checkRows) != 1 {
			return fmt.Errorf("identity: token %s not found after revoke", tokenID)
		}
		updated, err := decodeToken(checkRows[0])
		if err != nil {
			return err
		}
		if updated.Status != "revoked" || updated.RevokedAt == nil {
			return fmt.Errorf("identity: token %s revocation did not persist", tokenID)
		}

		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "token.revoke",
			ResourceType:     "api_token",
			ResourceID:       tokenID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata: map[string]any{
				"organization_id": orgID,
				"token_id":        tokenID,
				"principal_id":    tokenMeta.PrincipalID,
				"label":           tokenMeta.Label,
			},
			Outbox: &events.OutboxInput{
				EventType:  "token.revoked",
				EntityType: "api_token",
				EntityID:   tokenID,
				Payload: map[string]any{
					"organization_id": orgID,
					"token_id":        tokenID,
					"principal_id":    tokenMeta.PrincipalID,
					"status":          "revoked",
				},
			},
		}); err != nil {
			return err
		}
		return nil
	})
}

// AuthenticateToken validates a plaintext API token against its stored SHA-256
// hash, status, server-time expiry, and principal status. Malformed, unknown,
// revoked, expired, or principal-inactive cases all return the same
// apperr.Unauthenticated message so callers cannot distinguish them.
//
// AgentProfile is loaded for agent principals when present and left nil for
// humans (or if an agent has no profile row). AuthenticateToken intentionally
// does not update last_used_at to avoid write amplification on every call.
func (s *Service) AuthenticateToken(ctx context.Context, plainToken string) (Authenticated, error) {
	if s == nil || s.s == nil {
		return Authenticated{}, fmt.Errorf("identity: store is not configured")
	}
	if plainToken == "" || !auth.ValidTokenShape(plainToken) {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}
	tokenHash := auth.HashToken(plainToken)

	rows, err := queryRows(ctx, s.s,
		`SELECT `+tokenAuthProjection+` FROM api_token WHERE token_hash = $token_hash LIMIT 1;`,
		map[string]any{"token_hash": tokenHash})
	if err != nil {
		return Authenticated{}, fmt.Errorf("identity: read api token: %w", err)
	}
	if len(rows) == 0 {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}
	row := rows[0]
	storedHash := stringValue(row["token_hash"])
	if !auth.VerifyToken(plainToken, storedHash) {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}
	expired, ok := boolValue(row["expired"])
	if !ok {
		return Authenticated{}, fmt.Errorf("identity: decode token expiry: unexpected %T", row["expired"])
	}
	tokenMeta, err := decodeToken(row)
	if err != nil {
		return Authenticated{}, err
	}
	return s.authenticatedToken(ctx, tokenMeta, expired)
}

// RevalidateToken verifies that tokenID in orgID is still active, unrevoked,
// and unexpired and that its principal is still active. It is the
// server-side revalidation path for sessions and long-lived streams that keep
// only a token identifier rather than the plaintext token.
func (s *Service) RevalidateToken(ctx context.Context, tokenID, orgID string) (Authenticated, error) {
	if s == nil || s.s == nil {
		return Authenticated{}, fmt.Errorf("identity: store is not configured")
	}
	tokenID = strings.TrimSpace(tokenID)
	orgID = strings.TrimSpace(orgID)
	if tokenID == "" || orgID == "" {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}
	rows, err := queryRows(ctx, s.s,
		`SELECT `+tokenAuthProjection+` FROM api_token
			WHERE id = type::record('api_token', $token_id) AND org_id = $org_id LIMIT 1;`,
		map[string]any{"token_id": tokenID, "org_id": orgID})
	if err != nil {
		return Authenticated{}, fmt.Errorf("identity: read api token: %w", err)
	}
	if len(rows) == 0 {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}
	row := rows[0]
	expired, ok := boolValue(row["expired"])
	if !ok {
		return Authenticated{}, fmt.Errorf("identity: decode token expiry: unexpected %T", row["expired"])
	}
	tokenMeta, err := decodeToken(row)
	if err != nil {
		return Authenticated{}, err
	}
	return s.authenticatedToken(ctx, tokenMeta, expired)
}

func (s *Service) authenticatedToken(ctx context.Context, tokenMeta TokenMetadata, expired bool) (Authenticated, error) {
	if tokenMeta.Status != "active" || expired || tokenMeta.RevokedAt != nil {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}

	// Fetch the principal and its optional agent profile in one multi-statement
	// query round-trip while preserving the existing typed decoding and
	// principal-status validation order.
	results, err := queryAllRows(ctx, s.s,
		`SELECT `+principalProjection+` FROM principal
			WHERE id = type::record('principal', $principal_id) AND org_id = $org_id LIMIT 1;
		SELECT `+agentProfileProjection+` FROM agent_profile
			WHERE principal_id = $principal_id AND org_id = $org_id LIMIT 1;`,
		map[string]any{"principal_id": tokenMeta.PrincipalID, "org_id": tokenMeta.OrgID})
	if err != nil {
		return Authenticated{}, fmt.Errorf("identity: read principal: %w", err)
	}
	if len(results) == 0 || len(results[0]) == 0 {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}
	principal, err := decodePrincipal(results[0][0])
	if err != nil {
		return Authenticated{}, err
	}
	if principal.Status != "active" {
		return Authenticated{}, apperr.Unauthenticated(invalidTokenMessage)
	}

	var profile *AgentProfile
	if principal.Kind == "agent" && len(results) > 1 && len(results[1]) > 0 {
		decoded, err := decodeAgentProfile(results[1][0])
		if err != nil {
			return Authenticated{}, err
		}
		profile = &decoded
	}

	return Authenticated{
		Principal:    principal,
		AgentProfile: profile,
		Token:        tokenMeta,
	}, nil
}
