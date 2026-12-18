package governance

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestListAwaitingConfirmationsScopeAndLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	first := f.requestAction(t, baseAction(f))

	secondIn := baseAction(f)
	secondIn.ProjectID = f.project2ID
	second := f.requestAction(t, secondIn)

	otherIn := baseAction(f)
	otherIn.OrgID = f.otherOrgID
	otherIn.WorkspaceID = f.otherWSID
	otherIn.ProjectID = f.otherProject
	otherIn.RequesterPrincipalID = f.otherActor.PrincipalID
	otherIn.RequesterKind = "human"
	other, err := f.svc.RequestDestructiveAction(ctx, f.otherActor, metaFor("request_other_awaiting"), otherIn)
	if err != nil {
		t.Fatalf("RequestDestructiveAction other org: %v", err)
	}

	// Autonomous mode actions are recorded for review, never awaiting confirmation.
	reviewIn := baseAction(f)
	reviewIn.ActionType = "cache.purge"
	reviewIn.RequesterPrincipalID = f.agent.PrincipalID
	reviewIn.RequesterKind = "agent"
	if _, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("request_auto_awaiting"), reviewIn); err != nil {
		t.Fatalf("RequestDestructiveAction auto: %v", err)
	}

	all, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("awaiting all = %d, want 2: %+v", len(all), all)
	}
	if all[0].State != "awaiting_confirmation" || !all[0].RequiresBlocking || all[0].OrgID != f.orgID {
		t.Fatalf("awaiting record = %+v", all[0])
	}
	for _, rec := range all {
		if rec.ID != first.ID && rec.ID != second.ID {
			t.Fatalf("unexpected awaiting record: %+v", rec)
		}
	}

	projectOne, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations project: %v", err)
	}
	if len(projectOne) != 1 || projectOne[0].ID != first.ID {
		t.Fatalf("awaiting project = %+v", projectOne)
	}

	projectTwo, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, f.project2ID)
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations project2: %v", err)
	}
	if len(projectTwo) != 1 || projectTwo[0].ID != second.ID {
		t.Fatalf("awaiting project2 = %+v", projectTwo)
	}

	otherOrg, err := f.svc.ListAwaitingConfirmations(ctx, f.otherActor, f.otherOrgID, "")
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations other org: %v", err)
	}
	if len(otherOrg) != 1 || otherOrg[0].ID != other.ID {
		t.Fatalf("awaiting other org = %+v", otherOrg)
	}

	if _, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, f.otherProject); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project filter error = %v, want not_found", err)
	}
	if _, err := f.svc.ListAwaitingConfirmations(ctx, f.otherActor, f.orgID, ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor error = %v, want forbidden", err)
	}

	projectThreeIn := baseAction(f)
	projectThreeIn.ProjectID = f.project3ID
	projectThreeIn.WorkspaceID = f.ws2ID
	createdProjectThree := f.requestAction(t, projectThreeIn)
	listedProjectThree, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, f.project3ID)
	if err != nil || len(listedProjectThree) != 1 || listedProjectThree[0].ID != createdProjectThree.ID {
		t.Fatalf("awaiting project3 = %+v err=%v", listedProjectThree, err)
	}
	// Approving project3's confirmation empties its awaiting queue with a non-nil slice.
	if _, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_project3"), DecideConfirmationInput{
		OrgID:               f.orgID,
		ConfirmationID:      createdProjectThree.ID,
		ApproverPrincipalID: f.reviewer.PrincipalID,
		Approve:             true,
	}); err != nil {
		t.Fatalf("DecideConfirmation project3: %v", err)
	}
	emptyProjectQueue, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, f.project3ID)
	if err != nil || emptyProjectQueue == nil || len(emptyProjectQueue) != 0 {
		t.Fatalf("awaiting empty project3 = %#v err=%v", emptyProjectQueue, err)
	}
	if _, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, mustID(t, "prj")); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing project filter error = %v, want not_found", err)
	}

	// Deciding the confirmation removes it from the awaiting queue.
	if _, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("decide_awaiting"), DecideConfirmationInput{
		OrgID:               f.orgID,
		ConfirmationID:      first.ID,
		ApproverPrincipalID: f.reviewer.PrincipalID,
		Approve:             true,
	}); err != nil {
		t.Fatalf("DecideConfirmation: %v", err)
	}
	afterDecide, err := f.svc.ListAwaitingConfirmations(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListAwaitingConfirmations after decide: %v", err)
	}
	if afterDecide == nil || len(afterDecide) != 0 {
		t.Fatalf("awaiting after decide = %#v, want non-nil empty", afterDecide)
	}
}
