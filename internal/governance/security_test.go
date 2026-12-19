package governance

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestRequesterSpoofingAndAutoResolutionRules(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	// Service-level requester claims must match the authenticated actor.
	spoofConflict := baseConflict(f)
	spoofConflict.RequesterPrincipalID = f.human.PrincipalID
	if _, err := f.svc.OpenConflict(ctx, f.agent, metaFor("spoof_conflict"), spoofConflict); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("spoofed OpenConflict error = %v, want forbidden", err)
	}
	spoofAction := baseAction(f)
	if _, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("spoof_action"), spoofAction); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("spoofed RequestDestructiveAction error = %v, want forbidden", err)
	}
	missingActor := events.Actor{PrincipalID: "prn_missing_requester", OrgID: f.orgID, Kind: "human", Role: "owner"}
	missingIn := baseConflict(f)
	missingIn.RequesterPrincipalID = missingActor.PrincipalID
	if _, err := f.svc.OpenConflict(ctx, missingActor, metaFor("missing_requester"), missingIn); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing requester principal error = %v, want not_found", err)
	}

	// auto_resolved_requester requires the authenticated actor to be the requester.
	agentConflictIn := baseConflict(f)
	agentConflictIn.RequesterPrincipalID = f.autoAgent.PrincipalID
	agentConflictIn.RequesterKind = "agent"
	agentConflict, err := f.svc.OpenConflict(ctx, f.autoAgent, metaFor("auto_requester_conflict"), agentConflictIn)
	if err != nil {
		t.Fatalf("OpenConflict agent requester: %v", err)
	}
	if _, err := f.svc.ResolveConflict(ctx, f.reviewer, metaFor("auto_by_admin"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: agentConflict.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID,
		ResolutionReason: "admin cannot impersonate requester", State: "auto_resolved_requester",
	}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("admin non-requester auto_resolved_requester error = %v, want forbidden", err)
	}
	// Spoofing resolution_actor_principal_id is also rejected.
	if _, err := f.svc.ResolveConflict(ctx, f.autoAgent, metaFor("auto_actor_spoof"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: agentConflict.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID,
		ResolutionReason: "spoofed actor", State: "expired_blocked",
	}); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("spoofed resolution actor error = %v, want forbidden", err)
	}
	resolved, err := f.svc.ResolveConflict(ctx, f.autoAgent, metaFor("auto_by_requester"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: agentConflict.ID, ResolutionActorPrincipalID: f.autoAgent.PrincipalID,
		ResolutionReason: "requester fallback", State: "auto_resolved_requester",
	})
	if err != nil {
		t.Fatalf("requester auto resolution: %v", err)
	}
	if resolved.State != "auto_resolved_requester" || resolved.ResolutionActorPrincipalID == nil ||
		*resolved.ResolutionActorPrincipalID != f.autoAgent.PrincipalID {
		t.Fatalf("auto resolved conflict = %+v", resolved)
	}
}

func TestConfirmationDecisionReviewAndConflictAdminRestrictions(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	blocking := f.requestAction(t, baseAction(f))
	// Agent, member, and requesting owner cannot decide.
	for _, tc := range []struct {
		name    string
		actor   events.Actor
		claimed string
	}{
		{"agent", f.agent, f.agent.PrincipalID},
		{"member", f.member, f.member.PrincipalID},
		{"owner requester", f.human, f.human.PrincipalID},
		{"admin spoof", f.reviewer, f.human.PrincipalID},
	} {
		t.Run("decide_"+tc.name, func(t *testing.T) {
			_, err := f.svc.DecideConfirmation(ctx, tc.actor, metaFor("forbid_decide_"+tc.name), DecideConfirmationInput{
				OrgID: f.orgID, ConfirmationID: blocking.ID, ApproverPrincipalID: tc.claimed, Approve: true, Reason: "nope",
			})
			requireAppCode(t, err, apperr.CodeForbidden)
		})
	}
	if _, err := f.svc.DecideConfirmation(ctx, f.reviewer, metaFor("admin_decide"), DecideConfirmationInput{
		OrgID: f.orgID, ConfirmationID: blocking.ID, ApproverPrincipalID: f.reviewer.PrincipalID, Approve: true, Reason: "admin approved",
	}); err != nil {
		t.Fatalf("admin DecideConfirmation: %v", err)
	}

	recordedIn := baseAction(f)
	recordedIn.RequesterPrincipalID = f.agent.PrincipalID
	recordedIn.RequesterKind = "agent"
	recorded, err := f.svc.RequestDestructiveAction(ctx, f.agent, metaFor("recorded_for_restrictions"), recordedIn)
	if err != nil {
		t.Fatalf("RequestDestructiveAction agent turbo: %v", err)
	}
	if recorded.State != "recorded_for_review" || recorded.ExecutionMode != "turbo" || recorded.ModeSource != "verified" {
		t.Fatalf("recorded action = %+v", recorded)
	}
	for _, tc := range []struct {
		name    string
		actor   events.Actor
		claimed string
	}{
		{"agent", f.agent, f.agent.PrincipalID},
		{"member", f.member, f.member.PrincipalID},
		{"admin spoof", f.reviewer, f.human.PrincipalID},
	} {
		t.Run("review_"+tc.name, func(t *testing.T) {
			_, err := f.svc.ReviewRecordedAction(ctx, tc.actor, metaFor("forbid_review_"+tc.name), ReviewConfirmationInput{
				OrgID: f.orgID, ConfirmationID: recorded.ID, ReviewerPrincipalID: tc.claimed, Notes: "nope",
			})
			requireAppCode(t, err, apperr.CodeForbidden)
		})
	}
	if _, err := f.svc.ReviewRecordedAction(ctx, f.reviewer, metaFor("admin_review"), ReviewConfirmationInput{
		OrgID: f.orgID, ConfirmationID: recorded.ID, ReviewerPrincipalID: f.reviewer.PrincipalID, Notes: "admin reviewed",
	}); err != nil {
		t.Fatalf("admin ReviewRecordedAction: %v", err)
	}

	conflict := f.openConflict(t, baseConflict(f))
	for _, tc := range []struct {
		name  string
		actor events.Actor
	}{
		{"agent", f.agent},
		{"member", f.member},
		{"owner requester self", f.human},
	} {
		t.Run("resolve_"+tc.name, func(t *testing.T) {
			_, err := f.svc.ResolveConflict(ctx, tc.actor, metaFor("forbid_resolve_"+tc.name), ResolveConflictInput{
				OrgID: f.orgID, ConflictID: conflict.ID, ResolutionActorPrincipalID: tc.actor.PrincipalID,
				ResolutionReason: "not allowed", State: "resolved_by_user",
			})
			requireAppCode(t, err, apperr.CodeForbidden)
		})
	}
	if _, err := f.svc.ResolveConflict(ctx, f.reviewer, metaFor("admin_resolve"), ResolveConflictInput{
		OrgID: f.orgID, ConflictID: conflict.ID, ResolutionActorPrincipalID: f.reviewer.PrincipalID,
		ResolutionReason: "admin resolved", State: "resolved_by_user",
	}); err != nil {
		t.Fatalf("admin ResolveConflict: %v", err)
	}
}

func TestScopedActorDeniedAtGovernanceServiceBoundary(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	scoped := f.human
	scoped.Scopes = []events.TokenScope{{Type: "project", ID: "prj_other", Access: "write"}}
	conflictIn := baseConflict(f)
	if _, err := f.svc.OpenConflict(ctx, scoped, metaFor("scoped_conflict"), conflictIn); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("scoped OpenConflict error = %v, want forbidden", err)
	}
	actionIn := baseAction(f)
	if _, err := f.svc.RequestDestructiveAction(ctx, scoped, metaFor("scoped_action"), actionIn); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("scoped RequestDestructiveAction error = %v, want forbidden", err)
	}
}
