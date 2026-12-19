package identity

import (
	"fmt"
	"testing"

	"github.com/ivangsm/corvo/internal/agentmeta"
)

func TestListPrincipalsWithAgentProfilesConsistentSnapshot(t *testing.T) {
	svc, _ := newTestService(t, 6)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Snapshot Org", "snapshot@example.com")
	orgID := boot.Organization.ID
	actor := actorFor(boot.Owner, "owner")

	done := make(chan struct{})
	createErr := make(chan error, 1)
	go func() {
		defer close(done)
		for i := 0; i < 8; i++ {
			_, _, err := svc.CreateAgentPrincipal(ctx, actor, metaFor(fmt.Sprintf("snapshot_agent_%d", i)), orgID,
				fmt.Sprintf("Snapshot Agent %d", i), "", agentmeta.AgentParameters{
					Provider: "anthropic", Model: "claude", ExecutionMode: agentmeta.ModeAuto,
				})
			if err != nil {
				createErr <- err
				return
			}
		}
	}()

	lists := 0
	for {
		principalByID := make(map[string]Principal)
		profileByPrincipal := make(map[string]AgentProfile)
		principals, profiles, err := svc.ListPrincipalsWithAgentProfiles(ctx, actor, orgID)
		if err != nil {
			t.Fatalf("ListPrincipalsWithAgentProfiles: %v", err)
		}
		if principals == nil || profiles == nil {
			t.Fatalf("nil slice from transactional list: principals=%v profiles=%v", principals == nil, profiles == nil)
		}
		for _, p := range principals {
			principalByID[p.ID] = p
		}
		for _, profile := range profiles {
			if _, ok := principalByID[profile.PrincipalID]; !ok {
				t.Fatalf("orphan agent profile %s for missing principal %s (list %d)", profile.ID, profile.PrincipalID, lists)
			}
			profileByPrincipal[profile.PrincipalID] = profile
		}
		for _, p := range principals {
			if p.Kind == "agent" {
				if _, ok := profileByPrincipal[p.ID]; !ok {
					t.Fatalf("agent principal %s missing agent profile (list %d)", p.ID, lists)
				}
			}
		}
		lists++
		select {
		case <-done:
			goto finished
		default:
		}
	}
finished:
	select {
	case err := <-createErr:
		t.Fatalf("concurrent CreateAgentPrincipal: %v", err)
	default:
	}
	if lists == 0 {
		t.Fatalf("no transactional list iterations executed")
	}

	// Explicit limit applies to principals, and profiles are returned only for
	// the principals in that page (no orphan profiles from another offset).
	principals, profiles, err := svc.ListPrincipalsWithAgentProfiles(ctx, actor, orgID, 2)
	if err != nil {
		t.Fatalf("limited ListPrincipalsWithAgentProfiles: %v", err)
	}
	wantProfiles := 0
	pagePrincipals := make(map[string]bool, len(principals))
	for _, p := range principals {
		pagePrincipals[p.ID] = true
		if p.Kind == "agent" {
			wantProfiles++
		}
	}
	if len(principals) != 2 || len(profiles) != wantProfiles {
		t.Fatalf("limited principals/profiles = %d/%d, want 2/%d", len(principals), len(profiles), wantProfiles)
	}
	for _, profile := range profiles {
		if !pagePrincipals[profile.PrincipalID] {
			t.Fatalf("limited profiles leaked profile for principal %s outside page", profile.PrincipalID)
		}
	}
}
