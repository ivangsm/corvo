package learning

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestLessonLifecycleScopesExpiryAndRetire(t *testing.T) {
	f := newFixture(t)
	expiry := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	secrets := []string{
		"lessonsecret1", "secret rule", "conditionsecret1", "evidencesecret123",
		"reviewsecret123", "retiresecret123",
	}

	projectLesson, err := f.svc.ProposeLesson(f.ctx, f.human, metaFor("les_project"), ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Title:     "Project lesson title password=lessonsecret1",
		Rule:      "Rule for project <private>secret rule</private>",
		Condition: "Condition api_key=conditionsecret1",
		Evidence:  []string{"cap_evidence_1", "sk-evidencesecret123"},
		ExpiresAt: &expiry,
	})
	if err != nil {
		t.Fatalf("ProposeLesson project: %v", err)
	}
	if !id.Valid(id.PrefixLesson, projectLesson.ID) {
		t.Fatalf("lesson id %q is not valid", projectLesson.ID)
	}
	if projectLesson.OrgID != f.orgID || projectLesson.WorkspaceID == nil || *projectLesson.WorkspaceID != f.wsID ||
		projectLesson.ProjectID == nil || *projectLesson.ProjectID != f.projectID {
		t.Fatalf("project lesson scope = %+v", projectLesson)
	}
	if projectLesson.Scope != "project" || projectLesson.Status != "proposed" || projectLesson.ProposedBy != f.human.PrincipalID {
		t.Fatalf("project lesson defaults = %+v", projectLesson)
	}
	if projectLesson.ReviewedBy != nil || projectLesson.ReviewNote != nil {
		t.Fatalf("proposed lesson review fields = %+v", projectLesson)
	}
	if projectLesson.ExpiresAt == nil {
		t.Fatalf("project lesson expires_at is nil")
	}
	if got := requireTimestamp(t, *projectLesson.ExpiresAt, "lesson.expires_at"); !got.Equal(expiry) {
		t.Fatalf("expires_at = %s, want %s", got, expiry)
	}
	requireTimestamp(t, projectLesson.CreatedAt, "lesson.created_at")
	requireTimestamp(t, projectLesson.UpdatedAt, "lesson.updated_at")
	for _, secret := range secrets {
		for _, text := range []string{projectLesson.Title, projectLesson.Rule, projectLesson.Condition, projectLesson.EvidenceJSON} {
			if strings.Contains(text, secret) {
				t.Fatalf("lesson field %q leaked secret %q", text, secret)
			}
		}
	}
	if !strings.Contains(projectLesson.Condition, "[REDACTED]") {
		t.Fatalf("lesson condition not redacted: %q", projectLesson.Condition)
	}
	var evidence []string
	if err := json.Unmarshal([]byte(projectLesson.EvidenceJSON), &evidence); err != nil {
		t.Fatalf("evidence_json is not valid JSON: %v (%q)", err, projectLesson.EvidenceJSON)
	}
	if len(evidence) != 2 || evidence[0] != "cap_evidence_1" || evidence[1] != "[REDACTED]" {
		t.Fatalf("redacted evidence = %#v", evidence)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'lesson.propose'", nil); n != 1 {
		t.Fatalf("lesson.propose audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'lesson.proposed'", nil); n != 1 {
		t.Fatalf("lesson.proposed outbox rows = %d, want 1", n)
	}
	for _, table := range []string{"memory_entry", "memory_revision", "knowledge_edge", "anchor"} {
		if n := countRows(t, f.s, table, "", nil); n != 0 {
			t.Fatalf("canonical/evidence table %s has %d rows, want 0", table, n)
		}
	}

	// Proposed lessons are not returned as active.
	active, err := f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.wsID, f.projectID)
	if err != nil {
		t.Fatalf("ListActiveLessons before review: %v", err)
	}
	if active == nil || len(active) != 0 {
		t.Fatalf("active lessons before review = %#v, want non-nil empty", active)
	}

	approved, err := f.svc.ReviewLesson(f.ctx, f.reviewer, metaFor("les_approve"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: projectLesson.ID, Decision: "approve",
		Note: "looks good password=reviewsecret123",
	})
	if err != nil {
		t.Fatalf("ReviewLesson approve: %v", err)
	}
	if approved.Status != "active" || approved.ReviewedBy == nil || *approved.ReviewedBy != f.reviewer.PrincipalID ||
		approved.ReviewNote == nil || !strings.Contains(*approved.ReviewNote, "[REDACTED]") ||
		strings.Contains(*approved.ReviewNote, "reviewsecret123") {
		t.Fatalf("approved lesson = %+v", approved)
	}
	if approved.EvidenceJSON != projectLesson.EvidenceJSON || approved.ExpiresAt == nil ||
		*approved.ExpiresAt != *projectLesson.ExpiresAt {
		t.Fatalf("approval changed immutable lesson fields: %+v", approved)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'lesson.review'", nil); n != 1 {
		t.Fatalf("lesson.review audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'lesson.reviewed'", nil); n != 1 {
		t.Fatalf("lesson.reviewed outbox rows = %d, want 1", n)
	}

	// Re-review is a conflict and does not mutate state or write events.
	beforeReviewAudit := countRows(t, f.s, "audit_event", "action = 'lesson.review'", nil)
	_, err = f.svc.ReviewLesson(f.ctx, f.human, metaFor("les_approve_again"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: projectLesson.ID, Decision: "approve",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "audit_event", "action = 'lesson.review'", nil); n != beforeReviewAudit {
		t.Fatalf("conflicting review wrote audit row: %d -> %d", beforeReviewAudit, n)
	}

	// Create active org, workspace, workspace2, second project, rejected, and
	// expired lessons to exercise scope, ordering, and expiry filtering.
	proposeAndApprove := func(label string, actor events.Actor, input ProposeLessonInput, reviewer events.Actor, note string) Lesson {
		t.Helper()
		proposed, err := f.svc.ProposeLesson(f.ctx, actor, metaFor(label+"_propose"), input)
		if err != nil {
			t.Fatalf("ProposeLesson(%s): %v", label, err)
		}
		if proposed.Status != "proposed" {
			t.Fatalf("ProposeLesson(%s) status = %s", label, proposed.Status)
		}
		reviewed, err := f.svc.ReviewLesson(f.ctx, reviewer, metaFor(label+"_review"), ReviewLessonInput{
			OrgID: input.OrgID, LessonID: proposed.ID, Decision: "approve", Note: note,
		})
		if err != nil {
			t.Fatalf("ReviewLesson(%s): %v", label, err)
		}
		if reviewed.Status != "active" {
			t.Fatalf("ReviewLesson(%s) status = %s", label, reviewed.Status)
		}
		return reviewed
	}

	orgLesson := proposeAndApprove("org_lesson", f.human, ProposeLessonInput{
		OrgID: f.orgID, Scope: "org",
		Title: "Org lesson title", Rule: "Rule for org", Condition: "Condition for org",
		Evidence: []string{"cap_org_evidence"},
	}, f.reviewer, "org ok")
	if orgLesson.WorkspaceID != nil || orgLesson.ProjectID != nil || orgLesson.Scope != "org" {
		t.Fatalf("org lesson = %+v", orgLesson)
	}

	wsLesson := proposeAndApprove("ws_lesson", f.agent, ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, Scope: "workspace",
		Title: "Workspace lesson title", Rule: "Rule for workspace", Condition: "Condition for workspace",
		Evidence: []string{"cap_ws_evidence"},
	}, f.human, "")
	if wsLesson.ProjectID != nil || wsLesson.ReviewNote != nil || wsLesson.ExpiresAt != nil {
		t.Fatalf("workspace lesson = %+v", wsLesson)
	}

	rejectedLesson, err := f.svc.ProposeLesson(f.ctx, f.agent, metaFor("les_rejected_propose"), ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, Scope: "workspace",
		Title: "Rejected lesson title", Rule: "Rejected rule", Condition: "Rejected condition",
		Evidence: []string{"cap_rej_evidence"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson rejected: %v", err)
	}
	rejectedReviewed, err := f.svc.ReviewLesson(f.ctx, f.human, metaFor("les_reject"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: rejectedLesson.ID, Decision: "reject", Note: "not useful",
	})
	if err != nil {
		t.Fatalf("ReviewLesson reject: %v", err)
	}
	if rejectedReviewed.Status != "rejected" || rejectedReviewed.ReviewedBy == nil ||
		*rejectedReviewed.ReviewedBy != f.human.PrincipalID || rejectedReviewed.ReviewNote == nil ||
		*rejectedReviewed.ReviewNote != "not useful" {
		t.Fatalf("rejected lesson = %+v", rejectedReviewed)
	}
	_, err = f.svc.ReviewLesson(f.ctx, f.human, metaFor("les_reject_again"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: rejectedLesson.ID, Decision: "approve",
	})
	requireAppCode(t, err, apperr.CodeConflict)

	ws2Lesson := proposeAndApprove("ws2_lesson", f.human, ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.ws2ID, Scope: "workspace",
		Title: "WS2 lesson title", Rule: "Rule for ws2", Condition: "Condition for ws2",
		Evidence: []string{"cap_ws2_evidence"},
	}, f.reviewer, "ws2 ok")
	projectLesson2 := proposeAndApprove("project_lesson_2", f.agent, ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Scope: "project",
		Title: "Second project lesson title", Rule: "Second project rule", Condition: "Second project condition",
		Evidence: []string{"cap_project2_evidence"},
	}, f.human, "project2 ok")
	past := time.Now().UTC().Add(-time.Hour)
	expiredLesson := proposeAndApprove("expired_lesson", f.human, ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Scope: "project",
		Title: "Expired lesson title", Rule: "Expired rule", Condition: "Expired condition",
		Evidence: []string{"cap_expired_evidence"}, ExpiresAt: &past,
	}, f.reviewer, "approved but expired")
	if expiredLesson.ExpiresAt == nil {
		t.Fatalf("expired lesson expires_at is nil")
	}
	expiredRows := requireRows(t, f.s,
		`SELECT status, IF expires_at = NONE THEN NONE ELSE type::string(expires_at) END AS expires_at
			FROM lesson_candidate WHERE record::id(id) = $id;`, map[string]any{"id": expiredLesson.ID})
	if len(expiredRows) != 1 || expiredRows[0]["status"] != "active" || expiredRows[0]["expires_at"] == nil {
		t.Fatalf("expired lesson stored row = %#v", expiredRows)
	}

	// Full applicability list: project (created ASC), workspace, org; excludes
	// proposed, rejected, expired, and other-scope lessons.
	active, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.wsID, f.projectID)
	if err != nil {
		t.Fatalf("ListActiveLessons full scope: %v", err)
	}
	wantIDs := []string{projectLesson.ID, projectLesson2.ID, wsLesson.ID, orgLesson.ID}
	if len(active) != len(wantIDs) {
		t.Fatalf("active lessons = %d (%v), want %d (%v)", len(active), lessonIDs(active), len(wantIDs), wantIDs)
	}
	for i, want := range wantIDs {
		if active[i].ID != want || active[i].Status != "active" {
			t.Fatalf("active[%d] = (%s, %s), want (%s, active)", i, active[i].ID, active[i].Status, want)
		}
	}

	projectOnly, err := f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, "", f.projectID)
	if err != nil {
		t.Fatalf("ListActiveLessons project only: %v", err)
	}
	if got, want := lessonIDs(projectOnly), []string{projectLesson.ID, projectLesson2.ID, orgLesson.ID}; !equalStrings(got, want) {
		t.Fatalf("project-only active = %v, want %v", got, want)
	}
	workspaceOnly, err := f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.wsID, "")
	if err != nil {
		t.Fatalf("ListActiveLessons workspace only: %v", err)
	}
	if got, want := lessonIDs(workspaceOnly), []string{wsLesson.ID, orgLesson.ID}; !equalStrings(got, want) {
		t.Fatalf("workspace-only active = %v, want %v", got, want)
	}
	orgOnly, err := f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, "", "")
	if err != nil {
		t.Fatalf("ListActiveLessons org only: %v", err)
	}
	if got, want := lessonIDs(orgOnly), []string{orgLesson.ID}; !equalStrings(got, want) {
		t.Fatalf("org-only active = %v, want %v", got, want)
	}
	ws2Active, err := f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.ws2ID, f.ws2ProjectID)
	if err != nil {
		t.Fatalf("ListActiveLessons ws2: %v", err)
	}
	if got, want := lessonIDs(ws2Active), []string{ws2Lesson.ID, orgLesson.ID}; !equalStrings(got, want) {
		t.Fatalf("ws2 active = %v, want %v", got, want)
	}

	// Retire an active project lesson: note replaced, reviewer updated, and it
	// disappears from active listings.
	retired, err := f.svc.RetireLesson(f.ctx, f.human, metaFor("les_retire"), f.orgID, projectLesson.ID, "obsolete password=retiresecret123")
	if err != nil {
		t.Fatalf("RetireLesson: %v", err)
	}
	if retired.Status != "retired" || retired.ReviewedBy == nil || *retired.ReviewedBy != f.human.PrincipalID ||
		retired.ReviewNote == nil || !strings.Contains(*retired.ReviewNote, "[REDACTED]") ||
		strings.Contains(*retired.ReviewNote, "retiresecret123") {
		t.Fatalf("retired lesson = %+v", retired)
	}
	if retired.EvidenceJSON != projectLesson.EvidenceJSON || retired.ExpiresAt == nil ||
		*retired.ExpiresAt != *projectLesson.ExpiresAt {
		t.Fatalf("retire changed immutable fields: %+v", retired)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'lesson.retire'", nil); n != 1 {
		t.Fatalf("lesson.retire audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'lesson.retired'", nil); n != 1 {
		t.Fatalf("lesson.retired outbox rows = %d, want 1", n)
	}
	active, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.wsID, f.projectID)
	if err != nil {
		t.Fatalf("ListActiveLessons after retire: %v", err)
	}
	if got, want := lessonIDs(active), []string{projectLesson2.ID, wsLesson.ID, orgLesson.ID}; !equalStrings(got, want) {
		t.Fatalf("active after retire = %v, want %v", got, want)
	}
	_, err = f.svc.RetireLesson(f.ctx, f.human, metaFor("les_retire_again"), f.orgID, projectLesson.ID, "again")
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "audit_event", "action = 'lesson.retire'", nil); n != 1 {
		t.Fatalf("conflicting retire wrote audit row: %d", n)
	}

	// Scope validation and cross-tenant isolation for active lesson listing.
	_, err = f.svc.ListActiveLessons(f.ctx, f.otherActor, f.orgID, f.wsID, f.projectID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.ListActiveLessons(f.ctx, f.otherActor, f.otherOrgID, f.otherWSID, f.projectID)
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.ws2ID, f.projectID)
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.otherWSID, f.projectID)
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.wsID, f.otherProj)
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, "", mustID(t, id.PrefixProject))
	requireAppCode(t, err, apperr.CodeNotFound)
	_, err = f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, mustID(t, id.PrefixWorkspace), "")
	requireAppCode(t, err, apperr.CodeNotFound)

	// Canonical memory remains untouched and no audit/outbox row leaks text.
	for _, table := range []string{"memory_entry", "memory_revision", "knowledge_edge", "anchor"} {
		if n := countRows(t, f.s, table, "", nil); n != 0 {
			t.Fatalf("canonical/evidence table %s has %d rows, want 0", table, n)
		}
	}
	leakChecks := append([]string{}, secrets...)
	leakChecks = append(leakChecks,
		"Project lesson title", "Rule for project", "Condition for project", "looks good",
		"not useful", "obsolete", "Org lesson title", "Rule for org", "Condition for org",
		"Workspace lesson title", "Rule for workspace", "Condition for workspace",
		"Second project lesson title", "Second project rule", "Second project condition",
		"Expired lesson title", "Expired rule", "Expired condition", "WS2 lesson title",
	)
	assertAuditAndOutboxClean(t, f.s, leakChecks)
	for _, chain := range []string{"project:" + f.projectID, "workspace:" + f.wsID, "org:" + f.orgID} {
		if err := events.VerifyChain(f.ctx, f.s, chain); err != nil {
			t.Fatalf("VerifyChain(%s): %v", chain, err)
		}
	}
}

func TestLessonValidationRollbackAndIsolation(t *testing.T) {
	f := newFixture(t)
	basePropose := ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Title: "Validation title", Rule: "Validation rule", Condition: "Validation condition",
		Evidence: []string{"cap_validation_evidence"},
	}

	creationCases := []struct {
		name  string
		actor events.Actor
		meta  events.Meta
		in    ProposeLessonInput
		code  apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("les_v_org"), in: func() ProposeLessonInput { in := basePropose; in.OrgID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("les_v_actor"), in: basePropose, code: apperr.CodeForbidden},
		{name: "invalid scope", actor: f.human, meta: metaFor("les_v_scope"), in: func() ProposeLessonInput { in := basePropose; in.Scope = "global"; return in }(), code: apperr.CodeInvalidArgument},
		{name: "default project scope missing project", actor: f.human, meta: metaFor("les_v_proj0"), in: func() ProposeLessonInput { in := basePropose; in.ProjectID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "workspace scope missing workspace", actor: f.human, meta: metaFor("les_v_ws0"), in: func() ProposeLessonInput {
			in := basePropose
			in.Scope = "workspace"
			in.WorkspaceID = ""
			in.ProjectID = ""
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "blank title", actor: f.human, meta: metaFor("les_v_title"), in: func() ProposeLessonInput { in := basePropose; in.Title = " "; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank rule", actor: f.human, meta: metaFor("les_v_rule"), in: func() ProposeLessonInput { in := basePropose; in.Rule = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank condition", actor: f.human, meta: metaFor("les_v_cond"), in: func() ProposeLessonInput { in := basePropose; in.Condition = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "long title", actor: f.human, meta: metaFor("les_v_long"), in: func() ProposeLessonInput {
			in := basePropose
			in.Title = strings.Repeat("t", maxLessonTitleLength+1)
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "missing evidence", actor: f.human, meta: metaFor("les_v_ev0"), in: func() ProposeLessonInput { in := basePropose; in.Evidence = nil; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank evidence item", actor: f.human, meta: metaFor("les_v_ev1"), in: func() ProposeLessonInput {
			in := basePropose
			in.Evidence = []string{"cap_ok", "  "}
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "too many evidence items", actor: f.human, meta: metaFor("les_v_evmany"), in: func() ProposeLessonInput {
			in := basePropose
			items := make([]string, maxEvidenceItems+1)
			for i := range items {
				items[i] = "cap_item"
			}
			in.Evidence = items
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "cross-org project", actor: f.human, meta: metaFor("les_v_proj"), in: func() ProposeLessonInput { in := basePropose; in.ProjectID = f.otherProj; return in }(), code: apperr.CodeNotFound},
		{name: "cross-org workspace", actor: f.human, meta: metaFor("les_v_ws"), in: func() ProposeLessonInput { in := basePropose; in.WorkspaceID = f.otherWSID; return in }(), code: apperr.CodeNotFound},
		{name: "workspace project mismatch", actor: f.human, meta: metaFor("les_v_mismatch"), in: func() ProposeLessonInput {
			in := basePropose
			in.WorkspaceID = f.ws2ID
			return in
		}(), code: apperr.CodeNotFound},
		{name: "rollback on audit validation failure", actor: f.human, meta: events.Meta{}, in: func() ProposeLessonInput {
			in := basePropose
			in.Title = "Rollback propose title"
			return in
		}(), code: apperr.CodeInvalidArgument},
	}
	for _, tc := range creationCases {
		t.Run("propose_"+tc.name, func(t *testing.T) {
			beforeLessons := countRows(t, f.s, "lesson_candidate", "", nil)
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.ProposeLesson(f.ctx, tc.actor, tc.meta, tc.in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "lesson_candidate", "", nil); got != beforeLessons {
				t.Fatalf("lesson_candidate rows = %d, want unchanged %d", got, beforeLessons)
			}
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if n := countRows(t, f.s, "lesson_candidate", "title = 'Rollback propose title'", nil); n != 0 {
		t.Fatalf("failed transaction left lesson row: %d", n)
	}

	proposed, err := f.svc.ProposeLesson(f.ctx, f.human, metaFor("les_val_proposed"), basePropose)
	if err != nil {
		t.Fatalf("ProposeLesson proposed fixture: %v", err)
	}

	reviewCases := []struct {
		name  string
		actor events.Actor
		meta  events.Meta
		in    ReviewLessonInput
		code  apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("rev_v_org"), in: ReviewLessonInput{OrgID: "", LessonID: proposed.ID, Decision: "approve"}, code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("rev_v_actor"), in: ReviewLessonInput{OrgID: f.orgID, LessonID: proposed.ID, Decision: "approve"}, code: apperr.CodeForbidden},
		{name: "cross-org lesson", actor: f.otherActor, meta: metaFor("rev_v_cross"), in: ReviewLessonInput{OrgID: f.otherOrgID, LessonID: proposed.ID, Decision: "approve"}, code: apperr.CodeNotFound},
		{name: "unknown lesson", actor: f.human, meta: metaFor("rev_v_missing"), in: ReviewLessonInput{OrgID: f.orgID, LessonID: mustID(t, id.PrefixLesson), Decision: "approve"}, code: apperr.CodeNotFound},
		{name: "blank lesson id", actor: f.human, meta: metaFor("rev_v_blank_id"), in: ReviewLessonInput{OrgID: f.orgID, LessonID: " ", Decision: "approve"}, code: apperr.CodeInvalidArgument},
		{name: "invalid decision", actor: f.human, meta: metaFor("rev_v_decision"), in: ReviewLessonInput{OrgID: f.orgID, LessonID: proposed.ID, Decision: "maybe"}, code: apperr.CodeInvalidArgument},
		{name: "blank decision", actor: f.human, meta: metaFor("rev_v_decision0"), in: ReviewLessonInput{OrgID: f.orgID, LessonID: proposed.ID, Decision: ""}, code: apperr.CodeInvalidArgument},
		{name: "long note", actor: f.human, meta: metaFor("rev_v_note"), in: ReviewLessonInput{
			OrgID: f.orgID, LessonID: proposed.ID, Decision: "approve", Note: strings.Repeat("n", maxReviewNoteLength+1),
		}, code: apperr.CodeInvalidArgument},
		{name: "rollback on audit validation failure", actor: f.reviewer, meta: events.Meta{}, in: ReviewLessonInput{OrgID: f.orgID, LessonID: proposed.ID, Decision: "approve"}, code: apperr.CodeInvalidArgument},
	}
	for _, tc := range reviewCases {
		t.Run("review_"+tc.name, func(t *testing.T) {
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.ReviewLesson(f.ctx, tc.actor, tc.meta, tc.in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if rows := requireRows(t, f.s, `SELECT status FROM lesson_candidate WHERE record::id(id) = $id;`, map[string]any{"id": proposed.ID}); len(rows) != 1 || rows[0]["status"] != "proposed" {
		t.Fatalf("failed review left status = %#v, want proposed", rows)
	}

	// Proposed and rejected lessons cannot be retired.
	_, err = f.svc.RetireLesson(f.ctx, f.human, metaFor("les_retire_proposed"), f.orgID, proposed.ID, "cannot retire proposed")
	requireAppCode(t, err, apperr.CodeConflict)
	rejected, err := f.svc.ReviewLesson(f.ctx, f.reviewer, metaFor("les_reject_val"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: proposed.ID, Decision: "reject", Note: "no",
	})
	if err != nil || rejected.Status != "rejected" {
		t.Fatalf("reject proposed = (%+v, %v)", rejected, err)
	}
	_, err = f.svc.RetireLesson(f.ctx, f.human, metaFor("les_retire_rejected"), f.orgID, proposed.ID, "cannot retire rejected")
	requireAppCode(t, err, apperr.CodeConflict)
	beforeRetireAudit := countRows(t, f.s, "audit_event", "action = 'lesson.retire'", nil)
	if beforeRetireAudit != 0 {
		t.Fatalf("failed retire wrote audit rows: %d", beforeRetireAudit)
	}

	// Active lesson for retire validation and rollback.
	activeProposal, err := f.svc.ProposeLesson(f.ctx, f.agent, metaFor("les_val_active"), ProposeLessonInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Title: "Active validation lesson", Rule: "Active rule", Condition: "Active condition",
		Evidence: []string{"cap_active_evidence"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson active: %v", err)
	}
	activeLesson, err := f.svc.ReviewLesson(f.ctx, f.human, metaFor("les_val_active_review"), ReviewLessonInput{
		OrgID: f.orgID, LessonID: activeProposal.ID, Decision: "approve", Note: "approved",
	})
	if err != nil || activeLesson.Status != "active" {
		t.Fatalf("ReviewLesson active = (%+v, %v)", activeLesson, err)
	}

	retireCases := []struct {
		name     string
		actor    events.Actor
		meta     events.Meta
		orgID    string
		lessonID string
		note     string
		code     apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("ret_v_org"), orgID: "", lessonID: activeLesson.ID, note: "note", code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("ret_v_actor"), orgID: f.orgID, lessonID: activeLesson.ID, note: "note", code: apperr.CodeForbidden},
		{name: "cross-org lesson", actor: f.otherActor, meta: metaFor("ret_v_cross"), orgID: f.otherOrgID, lessonID: activeLesson.ID, note: "note", code: apperr.CodeNotFound},
		{name: "unknown lesson", actor: f.human, meta: metaFor("ret_v_missing"), orgID: f.orgID, lessonID: mustID(t, id.PrefixLesson), note: "note", code: apperr.CodeNotFound},
		{name: "blank lesson id", actor: f.human, meta: metaFor("ret_v_blank_id"), orgID: f.orgID, lessonID: " ", note: "note", code: apperr.CodeInvalidArgument},
		{name: "long note", actor: f.human, meta: metaFor("ret_v_note"), orgID: f.orgID, lessonID: activeLesson.ID, note: strings.Repeat("n", maxReviewNoteLength+1), code: apperr.CodeInvalidArgument},
		{name: "rollback on audit validation failure", actor: f.human, meta: events.Meta{}, orgID: f.orgID, lessonID: activeLesson.ID, note: "rollback", code: apperr.CodeInvalidArgument},
	}
	for _, tc := range retireCases {
		t.Run("retire_"+tc.name, func(t *testing.T) {
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.RetireLesson(f.ctx, tc.actor, tc.meta, tc.orgID, tc.lessonID, tc.note)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if rows := requireRows(t, f.s, `SELECT status FROM lesson_candidate WHERE record::id(id) = $id;`, map[string]any{"id": activeLesson.ID}); len(rows) != 1 || rows[0]["status"] != "active" {
		t.Fatalf("failed retire changed lesson status: %#v", rows)
	}

	// Retire with a blank note stores NONE for review_note and overwrites the
	// reviewer with the retiring principal.
	retiredEmpty, err := f.svc.RetireLesson(f.ctx, f.agent, metaFor("les_retire_empty"), f.orgID, activeLesson.ID, "  ")
	if err != nil {
		t.Fatalf("RetireLesson blank note: %v", err)
	}
	if retiredEmpty.Status != "retired" || retiredEmpty.ReviewedBy == nil || *retiredEmpty.ReviewedBy != f.agent.PrincipalID || retiredEmpty.ReviewNote != nil {
		t.Fatalf("retired with blank note = %+v", retiredEmpty)
	}
	_, err = f.svc.RetireLesson(f.ctx, f.agent, metaFor("les_retire_empty_again"), f.orgID, activeLesson.ID, "once more")
	requireAppCode(t, err, apperr.CodeConflict)

	// Org isolation for listing: an active lesson in another org is never shown
	// to this org.
	otherProposal, err := f.svc.ProposeLesson(f.ctx, f.otherActor, metaFor("les_other_propose"), ProposeLessonInput{
		OrgID: f.otherOrgID, WorkspaceID: f.otherWSID, ProjectID: f.otherProj,
		Title: "Other org lesson", Rule: "Other org rule", Condition: "Other org condition",
		Evidence: []string{"cap_other_evidence"},
	})
	if err != nil {
		t.Fatalf("ProposeLesson other org: %v", err)
	}
	otherActive, err := f.svc.ReviewLesson(f.ctx, f.otherReviewer, metaFor("les_other_review"), ReviewLessonInput{
		OrgID: f.otherOrgID, LessonID: otherProposal.ID, Decision: "approve", Note: "other ok",
	})
	if err != nil || otherActive.Status != "active" {
		t.Fatalf("ReviewLesson other org = (%+v, %v)", otherActive, err)
	}
	orgAList, err := f.svc.ListActiveLessons(f.ctx, f.human, f.orgID, f.wsID, f.projectID)
	if err != nil {
		t.Fatalf("ListActiveLessons org A: %v", err)
	}
	for _, item := range orgAList {
		if item.OrgID != f.orgID || item.ID == otherActive.ID {
			t.Fatalf("org A list leaked other-org lesson: %+v", item)
		}
	}
	orgBList, err := f.svc.ListActiveLessons(f.ctx, f.otherActor, f.otherOrgID, f.otherWSID, f.otherProj)
	if err != nil || len(orgBList) != 1 || orgBList[0].ID != otherActive.ID {
		t.Fatalf("org B active list = (%#v, %v)", orgBList, err)
	}
	for _, chain := range []string{"project:" + f.projectID, "project:" + f.otherProj} {
		if err := events.VerifyChain(f.ctx, f.s, chain); err != nil {
			t.Fatalf("VerifyChain(%s): %v", chain, err)
		}
	}
}

func lessonIDs(lessons []Lesson) []string {
	ids := make([]string, len(lessons))
	for i, lesson := range lessons {
		ids[i] = lesson.ID
	}
	return ids
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
