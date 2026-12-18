package identity

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestGetProjectLookupAndIsolation(t *testing.T) {
	svc, _ := newTestService(t, 2)
	ctx := testContext(t)

	bootA := bootstrapFixture(t, svc, "Lookup Alpha", "alpha@example.com")
	orgA := bootA.Organization.ID
	actorA := actorFor(bootA.Owner, "owner")
	wsA, err := svc.CreateWorkspace(ctx, actorA, metaFor("ws_a"), orgA, "Core")
	if err != nil {
		t.Fatalf("CreateWorkspace A: %v", err)
	}
	projectA, err := svc.CreateProject(ctx, actorA, metaFor("prj_a"), orgA, wsA.ID, "Main", "desc")
	if err != nil {
		t.Fatalf("CreateProject A: %v", err)
	}

	got, err := svc.GetProject(ctx, actorA, orgA, projectA.ID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if got.ID != projectA.ID || got.OrgID != orgA || got.WorkspaceID != wsA.ID ||
		got.Name != "Main" || got.Description == nil || *got.Description != "desc" {
		t.Fatalf("GetProject = %+v, want %+v", got, projectA)
	}

	bootB := bootstrapFixture(t, svc, "Lookup Beta", "beta@example.com")
	orgB := bootB.Organization.ID
	actorB := actorFor(bootB.Owner, "owner")

	if _, err := svc.GetProject(ctx, actorB, orgA, projectA.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor GetProject error = %v, want forbidden", err)
	}
	if _, err := svc.GetProject(ctx, actorA, orgB, projectA.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org target GetProject error = %v, want forbidden", err)
	}
	if _, err := svc.GetProject(ctx, actorB, orgB, projectA.ID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("foreign project GetProject error = %v, want not_found", err)
	}
	if _, err := svc.GetProject(ctx, actorA, orgA, mustID(t, "prj")); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing project GetProject error = %v, want not_found", err)
	}
	if _, err := svc.GetProject(ctx, actorA, orgA, "  "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank project GetProject error = %v, want invalid_argument", err)
	}
	if _, err := svc.GetProject(ctx, events.Actor{}, orgA, projectA.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("empty actor GetProject error = %v, want forbidden", err)
	}
}
