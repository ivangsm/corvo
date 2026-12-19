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

func TestListPrincipalsWithAgentProfilesPageAlignsProfilesPerOffset(t *testing.T) {
	svc, _ := newTestService(t, 6)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Paged Profiles Org", "paged-profiles@example.com")
	orgID := boot.Organization.ID
	actor := actorFor(boot.Owner, "owner")

	createdProfiles := make(map[string]AgentProfile, 2)
	for i := 0; i < 2; i++ {
		principal, profile, err := svc.CreateAgentPrincipal(ctx, actor, metaFor(fmt.Sprintf("paged_agent_%d", i)), orgID,
			fmt.Sprintf("Paged Agent %d", i), "", agentmeta.AgentParameters{
				Provider: "anthropic", Model: "claude", ExecutionMode: agentmeta.ModeAuto,
			})
		if err != nil {
			t.Fatalf("CreateAgentPrincipal(%d): %v", i, err)
		}
		createdProfiles[principal.ID] = profile
	}

	allPrincipals, allProfiles, err := svc.ListPrincipalsWithAgentProfiles(ctx, actor, orgID)
	if err != nil {
		t.Fatalf("ListPrincipalsWithAgentProfiles all: %v", err)
	}
	if len(allPrincipals) != 3 || len(allProfiles) != 2 {
		t.Fatalf("full principals/profiles = %d/%d, want 3/2", len(allPrincipals), len(allProfiles))
	}

	seenPrincipals := make(map[string]bool, len(allPrincipals))
	for offset := 0; offset < 3; offset++ {
		principals, profiles, hasMore, err := svc.ListPrincipalsWithAgentProfilesPage(ctx, actor, orgID, 1, offset)
		if err != nil {
			t.Fatalf("ListPrincipalsWithAgentProfilesPage(offset=%d): %v", offset, err)
		}
		if len(principals) != 1 {
			t.Fatalf("offset=%d principals = %d, want 1", offset, len(principals))
		}
		got := principals[0]
		want := allPrincipals[offset]
		if got.ID != want.ID {
			t.Fatalf("offset=%d principal = %s, want %s", offset, got.ID, want.ID)
		}
		if seenPrincipals[got.ID] {
			t.Fatalf("principal %s appeared on multiple pages", got.ID)
		}
		seenPrincipals[got.ID] = true
		wantHasMore := offset < len(allPrincipals)-1
		if hasMore != wantHasMore {
			t.Fatalf("offset=%d hasMore = %v, want %v", offset, hasMore, wantHasMore)
		}

		wantProfiles := 0
		if got.Kind == "agent" {
			if _, ok := createdProfiles[got.ID]; !ok {
				t.Fatalf("agent principal %s missing created profile fixture", got.ID)
			}
			wantProfiles = 1
		}
		if len(profiles) != wantProfiles {
			t.Fatalf("offset=%d profiles = %d (%+v), want %d for principal %s (%s)",
				offset, len(profiles), profiles, wantProfiles, got.ID, got.Kind)
		}
		for _, profile := range profiles {
			if profile.PrincipalID != got.ID {
				t.Fatalf("offset=%d leaked profile %s for principal %s into page for %s",
					offset, profile.ID, profile.PrincipalID, got.ID)
			}
			if createdProfiles[got.ID].ID != profile.ID {
				t.Fatalf("offset=%d profile = %s, want %s", offset, profile.ID, createdProfiles[got.ID].ID)
			}
		}
	}
	if len(seenPrincipals) != len(allPrincipals) {
		t.Fatalf("pages covered %d principals, want %d", len(seenPrincipals), len(allPrincipals))
	}
}
