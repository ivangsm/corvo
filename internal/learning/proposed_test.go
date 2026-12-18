package learning

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/id"
)

func TestListProposedLessonsScopeReviewAndIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx

	first, err := f.svc.ProposeLesson(ctx, f.human, metaFor("proposed_first"), ProposeLessonInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
		Title:       "First lesson",
		Rule:        "Always verify before deleting.",
		Condition:   "When handling destructive actions.",
		Evidence:    []string{"cap_first"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson first: %v", err)
	}
	second, err := f.svc.ProposeLesson(ctx, f.human, metaFor("proposed_second"), ProposeLessonInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.otherProjectID,
		Title:       "Second lesson",
		Rule:        "Prefer lexical fallback.",
		Condition:   "When embeddings are unavailable.",
		Evidence:    []string{"cap_second"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson second: %v", err)
	}
	other, err := f.svc.ProposeLesson(ctx, f.otherActor, metaFor("proposed_other"), ProposeLessonInput{
		OrgID:       f.otherOrgID,
		WorkspaceID: f.otherWSID,
		ProjectID:   f.otherProj,
		Title:       "Other org lesson",
		Rule:        "Keep org data isolated.",
		Condition:   "Always.",
		Evidence:    []string{"cap_other"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson other org: %v", err)
	}

	all, err := f.svc.ListProposedLessons(ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListProposedLessons all: %v", err)
	}
	if len(all) != 2 || all[0].ID != first.ID || all[1].ID != second.ID {
		t.Fatalf("proposed all = %+v", all)
	}
	for _, lesson := range all {
		if lesson.OrgID != f.orgID || lesson.Status != "proposed" {
			t.Fatalf("proposed lesson scope/status = %+v", lesson)
		}
	}

	projectLessons, err := f.svc.ListProposedLessons(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListProposedLessons project: %v", err)
	}
	if len(projectLessons) != 1 || projectLessons[0].ID != first.ID {
		t.Fatalf("proposed project = %+v", projectLessons)
	}

	emptyProject := mustID(t, id.PrefixProject)
	if _, err := f.svc.ListProposedLessons(ctx, f.human, f.orgID, emptyProject); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing project filter error = %v, want not_found", err)
	}
	if _, err := f.svc.ListProposedLessons(ctx, f.human, f.orgID, f.otherProj); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org project filter error = %v, want not_found", err)
	}

	otherOrg, err := f.svc.ListProposedLessons(ctx, f.otherActor, f.otherOrgID, "")
	if err != nil {
		t.Fatalf("ListProposedLessons other org: %v", err)
	}
	if len(otherOrg) != 1 || otherOrg[0].ID != other.ID {
		t.Fatalf("proposed other org = %+v", otherOrg)
	}
	if _, err := f.svc.ListProposedLessons(ctx, f.otherActor, f.orgID, ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor error = %v, want forbidden", err)
	}

	if _, err := f.svc.ReviewLesson(ctx, f.reviewer, metaFor("proposed_review"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: first.ID, Decision: "approve",
	}); err != nil {
		t.Fatalf("ReviewLesson approve: %v", err)
	}
	afterReview, err := f.svc.ListProposedLessons(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListProposedLessons after review: %v", err)
	}
	if afterReview == nil || len(afterReview) != 0 {
		t.Fatalf("proposed after review = %#v, want non-nil empty", afterReview)
	}
}
