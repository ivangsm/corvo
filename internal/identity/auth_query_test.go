package identity

import (
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/agentmeta"
)

func TestAuthenticateTokenStatusPaths(t *testing.T) {
	svc, _ := newTestService(t, 4)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Auth Query Org", "owner@example.com")
	orgID := boot.Organization.ID
	owner := actorFor(boot.Owner, "owner")

	// Valid human token.
	human, err := svc.AuthenticateToken(ctx, boot.Token.Plain)
	if err != nil {
		t.Fatalf("valid human authenticate: %v", err)
	}
	if human.Principal.ID != boot.Owner.ID || human.Principal.Kind != "human" || human.AgentProfile != nil {
		t.Fatalf("human auth = %+v", human)
	}

	// Invalid shape and unknown token.
	for _, bad := range []string{"", "not-a-token", "corvo_" + "00000000000000000000000000000000"} {
		if _, err := svc.AuthenticateToken(ctx, bad); !isUnauthenticated(err) {
			t.Fatalf("invalid token %q err = %v, want unauthenticated", bad, err)
		}
	}

	// Expired token.
	past := time.Now().UTC().Add(-time.Minute)
	expired, err := svc.IssueToken(ctx, owner, metaFor("expired"), orgID, boot.Owner.ID, "expired", &past)
	if err != nil {
		t.Fatalf("IssueToken expired: %v", err)
	}
	if _, err := svc.AuthenticateToken(ctx, expired.Plain); !isUnauthenticated(err) {
		t.Fatalf("expired token err = %v, want unauthenticated", err)
	}

	// Revoked token.
	revokable, err := svc.IssueToken(ctx, owner, metaFor("revoke"), orgID, boot.Owner.ID, "revoke", nil)
	if err != nil {
		t.Fatalf("IssueToken revoke: %v", err)
	}
	if err := svc.RevokeToken(ctx, owner, metaFor("revoke_action"), orgID, revokable.Token.ID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, err := svc.AuthenticateToken(ctx, revokable.Plain); !isUnauthenticated(err) {
		t.Fatalf("revoked token err = %v, want unauthenticated", err)
	}

	// Agent principal with profile must return the profile in the same auth path.
	agentPrincipal, profile, err := svc.CreateAgentPrincipal(ctx, owner, metaFor("agent"), orgID, "Scout", "agent",
		agentmeta.AgentParameters{Provider: "anthropic", Model: "claude", ExecutionMode: "auto", Metadata: map[string]string{"tier": "fast"}})
	if err != nil {
		t.Fatalf("CreateAgentPrincipal: %v", err)
	}
	agentToken, err := svc.IssueToken(ctx, owner, metaFor("agent_token"), orgID, agentPrincipal.ID, "agent", nil)
	if err != nil {
		t.Fatalf("IssueToken agent: %v", err)
	}
	agentAuth, err := svc.AuthenticateToken(ctx, agentToken.Plain)
	if err != nil {
		t.Fatalf("agent authenticate: %v", err)
	}
	if agentAuth.Principal.ID != agentPrincipal.ID || agentAuth.AgentProfile == nil ||
		agentAuth.AgentProfile.ID != profile.ID || agentAuth.AgentProfile.Provider != "anthropic" || agentAuth.AgentProfile.Model != "claude" {
		t.Fatalf("agent auth = %+v profile=%+v", agentAuth, agentAuth.AgentProfile)
	}
	if agentAuth.Token.ID != agentToken.Token.ID || agentAuth.Token.PrincipalID != agentPrincipal.ID {
		t.Fatalf("agent token metadata = %+v", agentAuth.Token)
	}
}
