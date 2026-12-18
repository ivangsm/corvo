package identity

import (
	"testing"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestListReadMethodsAndOrgIsolation(t *testing.T) {
	svc, _ := newTestService(t, 2)
	ctx := testContext(t)

	bootA := bootstrapFixture(t, svc, "Lists Alpha", "alpha-lists@example.com")
	orgA := bootA.Organization.ID
	actorA := actorFor(bootA.Owner, "owner")
	wsA, err := svc.CreateWorkspace(ctx, actorA, metaFor("lists_ws_a"), orgA, "Core")
	if err != nil {
		t.Fatalf("CreateWorkspace A: %v", err)
	}
	if _, err := svc.CreateWorkspace(ctx, actorA, metaFor("lists_ws_a2"), orgA, "Labs"); err != nil {
		t.Fatalf("CreateWorkspace A2: %v", err)
	}
	human, err := svc.CreateHumanPrincipal(ctx, actorA, metaFor("lists_human"), orgA, "Grace", "grace@example.com", "reviewer")
	if err != nil {
		t.Fatalf("CreateHumanPrincipal: %v", err)
	}
	agent, profile, err := svc.CreateAgentPrincipal(ctx, actorA, metaFor("lists_agent"), orgA, "Scout", "", agentmeta.AgentParameters{
		Provider:      "anthropic",
		Model:         "claude",
		ExecutionMode: agentmeta.ModeAuto,
	})
	if err != nil {
		t.Fatalf("CreateAgentPrincipal: %v", err)
	}
	issued, err := svc.IssueToken(ctx, actorA, metaFor("lists_token"), orgA, human.ID, "laptop", nil)
	if err != nil {
		t.Fatalf("IssueToken: %v", err)
	}

	workspaces, err := svc.ListWorkspaces(ctx, actorA, orgA)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if len(workspaces) != 2 || workspaces[0].ID != wsA.ID || workspaces[0].Name != "Core" || workspaces[1].OrgID != orgA {
		t.Fatalf("ListWorkspaces = %+v", workspaces)
	}

	principals, err := svc.ListPrincipals(ctx, actorA, orgA)
	if err != nil {
		t.Fatalf("ListPrincipals: %v", err)
	}
	if len(principals) != 3 {
		t.Fatalf("ListPrincipals len = %d, want 3: %+v", len(principals), principals)
	}
	foundHuman, foundAgent := false, false
	for _, p := range principals {
		if p.OrgID != orgA {
			t.Fatalf("principal leaked org: %+v", p)
		}
		if p.ID == human.ID && p.Kind == "human" && p.DisplayName == "Grace" {
			foundHuman = true
		}
		if p.ID == agent.ID && p.Kind == "agent" && p.DisplayName == "Scout" {
			foundAgent = true
		}
	}
	if !foundHuman || !foundAgent {
		t.Fatalf("ListPrincipals missing human=%v agent=%v: %+v", foundHuman, foundAgent, principals)
	}

	profiles, err := svc.ListAgentProfiles(ctx, actorA, orgA)
	if err != nil {
		t.Fatalf("ListAgentProfiles: %v", err)
	}
	if len(profiles) != 1 {
		t.Fatalf("ListAgentProfiles len = %d, want 1: %+v", len(profiles), profiles)
	}
	gotProfile := profiles[0]
	if gotProfile.ID != profile.ID || gotProfile.PrincipalID != agent.ID || gotProfile.OrgID != orgA ||
		gotProfile.Provider != "anthropic" || gotProfile.Model != "claude" ||
		gotProfile.ExecutionMode == nil || *gotProfile.ExecutionMode != "auto" {
		t.Fatalf("ListAgentProfiles = %+v", gotProfile)
	}

	tokens, err := svc.ListTokens(ctx, actorA, orgA)
	if err != nil {
		t.Fatalf("ListTokens: %v", err)
	}
	if len(tokens) != 2 {
		t.Fatalf("ListTokens len = %d, want 2: %+v", len(tokens), tokens)
	}
	foundIssued := false
	for _, tok := range tokens {
		if tok.OrgID != orgA {
			t.Fatalf("token leaked org: %+v", tok)
		}
		if tok.ID == issued.Token.ID && tok.PrincipalID == human.ID && tok.Label == "laptop" && tok.TokenHint == issued.Token.TokenHint {
			foundIssued = true
		}
		if tok.TokenHint == issued.Plain || tok.Label == issued.Plain {
			t.Fatalf("ListTokens leaked plaintext token: %+v", tok)
		}
	}
	if !foundIssued {
		t.Fatalf("ListTokens missing issued token: %+v", tokens)
	}

	bootB := bootstrapFixture(t, svc, "Lists Beta", "beta-lists@example.com")
	orgB := bootB.Organization.ID
	actorB := actorFor(bootB.Owner, "owner")
	wsB, err := svc.ListWorkspaces(ctx, actorB, orgB)
	if err != nil {
		t.Fatalf("ListWorkspaces B: %v", err)
	}
	if wsB == nil || len(wsB) != 0 {
		t.Fatalf("ListWorkspaces B = %#v, want non-nil empty", wsB)
	}
	pB, err := svc.ListPrincipals(ctx, actorB, orgB)
	if err != nil || len(pB) != 1 || pB[0].OrgID != orgB {
		t.Fatalf("ListPrincipals B = %+v err=%v", pB, err)
	}
	profilesB, err := svc.ListAgentProfiles(ctx, actorB, orgB)
	if err != nil || profilesB == nil || len(profilesB) != 0 {
		t.Fatalf("ListAgentProfiles B = %#v err=%v", profilesB, err)
	}
	tokensB, err := svc.ListTokens(ctx, actorB, orgB)
	if err != nil || len(tokensB) != 1 || tokensB[0].OrgID != orgB {
		t.Fatalf("ListTokens B = %+v err=%v", tokensB, err)
	}

	missingOrg := mustID(t, id.PrefixOrganization)
	actorMissing := events.Actor{PrincipalID: bootA.Owner.ID, OrgID: missingOrg, Kind: "human", Role: "owner"}
	emptyWS, err := svc.ListWorkspaces(ctx, actorMissing, missingOrg)
	if err != nil || emptyWS == nil || len(emptyWS) != 0 {
		t.Fatalf("ListWorkspaces missing org = %#v err=%v", emptyWS, err)
	}

	if _, err := svc.ListWorkspaces(ctx, actorB, orgA); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org ListWorkspaces error = %v, want forbidden", err)
	}
	if _, err := svc.ListPrincipals(ctx, actorB, orgA); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org ListPrincipals error = %v, want forbidden", err)
	}
	if _, err := svc.ListAgentProfiles(ctx, actorB, orgA); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org ListAgentProfiles error = %v, want forbidden", err)
	}
	if _, err := svc.ListTokens(ctx, actorB, orgA); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org ListTokens error = %v, want forbidden", err)
	}
}
