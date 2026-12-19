package learning

import (
	"fmt"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestListActiveLessonsPaginationIsStableAndComplete(t *testing.T) {
	f := newFixture(t)

	proposeAndApprove := func(label string, in ProposeLessonInput) Lesson {
		t.Helper()
		proposed, err := f.svc.ProposeLesson(f.ctx, f.human, metaFor(label+"_propose"), in)
		if err != nil {
			t.Fatalf("ProposeLesson(%s): %v", label, err)
		}
		reviewed, err := f.svc.ReviewLesson(f.ctx, f.reviewer, metaFor(label+"_review"), ReviewLessonInput{
			OrgID: in.OrgID, LessonID: proposed.ID, Decision: "approve", Note: "pagination ok",
		})
		if err != nil {
			t.Fatalf("ReviewLesson(%s): %v", label, err)
		}
		if reviewed.Status != "active" {
			t.Fatalf("ReviewLesson(%s) status = %s, want active", label, reviewed.Status)
		}
		return reviewed
	}

	// Seven active lessons across all scopes, more than the page limit used below.
	for i := 0; i < 3; i++ {
		label := fmt.Sprintf("page_project_%d", i)
		proposeAndApprove(label, ProposeLessonInput{
			OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Scope: "project",
			Title:     fmt.Sprintf("Project pagination lesson %d", i),
			Rule:      fmt.Sprintf("Project rule %d", i),
			Condition: fmt.Sprintf("Project condition %d", i),
			Evidence:  []string{fmt.Sprintf("test:project_%d", i)},
		})
	}
	for i := 0; i < 2; i++ {
		label := fmt.Sprintf("page_workspace_%d", i)
		proposeAndApprove(label, ProposeLessonInput{
			OrgID: f.orgID, WorkspaceID: f.wsID, Scope: "workspace",
			Title:     fmt.Sprintf("Workspace pagination lesson %d", i),
			Rule:      fmt.Sprintf("Workspace rule %d", i),
			Condition: fmt.Sprintf("Workspace condition %d", i),
			Evidence:  []string{fmt.Sprintf("test:workspace_%d", i)},
		})
	}
	for i := 0; i < 2; i++ {
		label := fmt.Sprintf("page_org_%d", i)
		proposeAndApprove(label, ProposeLessonInput{
			OrgID: f.orgID, Scope: "org",
			Title:     fmt.Sprintf("Org pagination lesson %d", i),
			Rule:      fmt.Sprintf("Org rule %d", i),
			Condition: fmt.Sprintf("Org condition %d", i),
			Evidence:  []string{fmt.Sprintf("test:org_%d", i)},
		})
	}

	full, err := f.svc.ListActiveLessonsWithLimit(f.ctx, f.human, f.orgID, f.wsID, f.projectID, 200)
	if err != nil {
		t.Fatalf("ListActiveLessonsWithLimit: %v", err)
	}
	if len(full) != 7 {
		t.Fatalf("full active lessons = %d (%v), want 7", len(full), lessonIDs(full))
	}

	// Full list ordering must be stable: scope specificity, created_at ASC, id ASC.
	rank := map[string]int{"project": 0, "workspace": 1, "org": 2}
	seenFull := make(map[string]bool, len(full))
	for i, lesson := range full {
		if seenFull[lesson.ID] {
			t.Fatalf("full list duplicated lesson %s", lesson.ID)
		}
		seenFull[lesson.ID] = true
		if i == 0 {
			continue
		}
		prev := full[i-1]
		if rank[lesson.Scope] < rank[prev.Scope] {
			t.Fatalf("full list scope order: %s (%s) after %s (%s)", lesson.ID, lesson.Scope, prev.ID, prev.Scope)
		}
		if rank[lesson.Scope] == rank[prev.Scope] {
			if lesson.CreatedAt < prev.CreatedAt ||
				(lesson.CreatedAt == prev.CreatedAt && lesson.ID < prev.ID) {
				t.Fatalf("full list order: %s (%s) after %s (%s)", lesson.ID, lesson.CreatedAt, prev.ID, prev.CreatedAt)
			}
		}
	}

	const pageLimit = 2
	seen := make(map[string]bool, len(full))
	combined := make([]string, 0, len(full))
	for offset := 0; offset < len(full); offset += pageLimit {
		page, hasMore, err := f.svc.ListActiveLessonsPage(f.ctx, f.human, f.orgID, f.wsID, f.projectID, pageLimit, offset)
		if err != nil {
			t.Fatalf("ListActiveLessonsPage(offset=%d): %v", offset, err)
		}
		end := offset + pageLimit
		if end > len(full) {
			end = len(full)
		}
		wantIDs := lessonIDs(full[offset:end])
		if gotIDs := lessonIDs(page); !equalStrings(gotIDs, wantIDs) {
			t.Fatalf("page offset=%d ids = %v, want %v", offset, gotIDs, wantIDs)
		}
		wantHasMore := end < len(full)
		if hasMore != wantHasMore {
			t.Fatalf("page offset=%d hasMore = %v, want %v", offset, hasMore, wantHasMore)
		}
		repeat, repeatHasMore, err := f.svc.ListActiveLessonsPage(f.ctx, f.human, f.orgID, f.wsID, f.projectID, pageLimit, offset)
		if err != nil {
			t.Fatalf("repeat ListActiveLessonsPage(offset=%d): %v", offset, err)
		}
		if !equalStrings(lessonIDs(repeat), lessonIDs(page)) || repeatHasMore != hasMore {
			t.Fatalf("page offset=%d is not stable: first=%v (%v) repeat=%v (%v)",
				offset, lessonIDs(page), hasMore, lessonIDs(repeat), repeatHasMore)
		}
		for _, lesson := range page {
			if seen[lesson.ID] {
				t.Fatalf("lesson %s appeared on multiple pages", lesson.ID)
			}
			seen[lesson.ID] = true
			combined = append(combined, lesson.ID)
		}
	}
	if !equalStrings(combined, lessonIDs(full)) {
		t.Fatalf("combined pages = %v, want %v", combined, lessonIDs(full))
	}

	beyond, beyondHasMore, err := f.svc.ListActiveLessonsPage(f.ctx, f.human, f.orgID, f.wsID, f.projectID, pageLimit, len(full))
	if err != nil || beyond == nil || len(beyond) != 0 || beyondHasMore {
		t.Fatalf("page beyond end = (%#v, %v, %v), want non-nil empty with hasMore=false", beyond, beyondHasMore, err)
	}
	_, _, err = f.svc.ListActiveLessonsPage(f.ctx, f.human, f.orgID, f.wsID, f.projectID, pageLimit, -1)
	requireAppCode(t, err, apperr.CodeInvalidArgument)
}
