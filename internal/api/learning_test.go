package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/learning"
)

func TestLearningAPIFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Learning Alpha")
	base := "/v1/projects/" + fx.Project.ID

	if rec := env.do(http.MethodGet, base+"/captures", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated captures status = %d, want 401", rec.Code)
	}

	var firstCapture learning.RecordCaptureResult
	t.Run("capture redaction dedupe and list", func(t *testing.T) {
		captureBody := map[string]any{
			"source":  "manual",
			"kind":    "deploy_note",
			"summary": "Deploy notes",
			"content": "Use token=corvo_secretvalue123 and password: hunter2 for the canary.",
			"metadata": map[string]any{
				"api_key": "sk-secretxyz",
				"safe":    "visible",
			},
		}
		rec := env.doWithToken(http.MethodPost, base+"/captures", fx.Token, captureBody)
		firstCapture = decodeBodyAt[learning.RecordCaptureResult](t, rec, http.StatusCreated)
		if !firstCapture.Redacted || firstCapture.Deduplicated ||
			firstCapture.Event.WorkspaceID == nil || *firstCapture.Event.WorkspaceID != fx.Workspace.ID ||
			firstCapture.Event.ProjectID == nil || *firstCapture.Event.ProjectID != fx.Project.ID ||
			firstCapture.Event.CreatedBy != fx.Owner.ID || firstCapture.Event.Source != "manual" ||
			!strings.Contains(firstCapture.Event.Content, "[REDACTED]") ||
			strings.Contains(firstCapture.Event.Content, "corvo_secretvalue123") ||
			strings.Contains(firstCapture.Event.Content, "hunter2") {
			t.Fatalf("capture result = %+v", firstCapture)
		}
		if firstCapture.Event.MetadataJSON == nil ||
			!strings.Contains(*firstCapture.Event.MetadataJSON, "[REDACTED]") ||
			strings.Contains(*firstCapture.Event.MetadataJSON, "sk-secretxyz") ||
			!strings.Contains(*firstCapture.Event.MetadataJSON, "visible") {
			t.Fatalf("capture metadata = %v", firstCapture.Event.MetadataJSON)
		}

		rows := env.queryRows(
			`SELECT content, metadata_json FROM capture_event WHERE record::id(id) = $id;`,
			map[string]any{"id": firstCapture.Event.ID})
		if len(rows) != 1 {
			t.Fatalf("capture_event rows = %d, want 1", len(rows))
		}
		storedContent, _ := rows[0]["content"].(string)
		storedMetadata, _ := rows[0]["metadata_json"].(string)
		for _, secret := range []string{"corvo_secretvalue123", "hunter2", "sk-secretxyz"} {
			if strings.Contains(storedContent, secret) || strings.Contains(storedMetadata, secret) {
				t.Fatalf("stored capture leaked secret %q: content=%q metadata=%q", secret, storedContent, storedMetadata)
			}
		}
		if !strings.Contains(storedContent, "[REDACTED]") || !strings.Contains(storedMetadata, "[REDACTED]") {
			t.Fatalf("stored capture missing redaction marker: content=%q metadata=%q", storedContent, storedMetadata)
		}

		dup := decodeBodyAt[learning.RecordCaptureResult](t, env.doWithToken(http.MethodPost, base+"/captures", fx.Token, captureBody), http.StatusOK)
		if !dup.Deduplicated || dup.Event.ID != firstCapture.Event.ID {
			t.Fatalf("duplicate capture = %+v, want same event %s", dup, firstCapture.Event.ID)
		}

		list := decodeBodyAt[struct {
			Events []learning.CaptureEvent `json:"events"`
		}](t, env.doWithToken(http.MethodGet, base+"/captures", fx.Token, nil), http.StatusOK)
		if len(list.Events) != 1 || list.Events[0].ID != firstCapture.Event.ID {
			t.Fatalf("capture list = %+v", list.Events)
		}
		rows = env.queryRows(
			`SELECT record::id(id) AS id FROM capture_event WHERE org_id = $org_id AND project_id = $project_id;`,
			map[string]any{"org_id": fx.Org.ID, "project_id": fx.Project.ID})
		if len(rows) != 1 {
			t.Fatalf("capture_event row count = %d, want 1", len(rows))
		}

		invalidSource := env.doWithToken(http.MethodPost, base+"/captures", fx.Token, map[string]any{
			"source": "unknown", "kind": "k", "summary": "s", "content": "c",
		})
		assertError(t, invalidSource, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("feedback redaction and validation", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, base+"/feedback", fx.Token, map[string]any{
			"target_type": "capture",
			"target_id":   firstCapture.Event.ID,
			"outcome":     "corrected",
			"note":        "password: secret123 was stale",
		})
		fb := decodeBodyAt[learning.FeedbackRecord](t, rec, http.StatusCreated)
		if fb.Outcome != "corrected" || fb.ActorPrincipalID != fx.Owner.ID || fb.ActorKind != "human" ||
			fb.ProjectID == nil || *fb.ProjectID != fx.Project.ID ||
			!strings.Contains(fb.Note, "[REDACTED]") || strings.Contains(fb.Note, "secret123") {
			t.Fatalf("feedback = %+v", fb)
		}
		bad := env.doWithToken(http.MethodPost, base+"/feedback", fx.Token, map[string]any{
			"target_type": "capture", "target_id": firstCapture.Event.ID, "outcome": "maybe", "note": "x",
		})
		assertError(t, bad, http.StatusBadRequest, "invalid_argument", "")
	})

	var mistake learning.MistakeRecord
	t.Run("mistake create and status lifecycle", func(t *testing.T) {
		rec := env.doWithToken(http.MethodPost, base+"/mistakes", fx.Token, map[string]any{
			"root_cause":         "Skipped canary verification",
			"correction":         "Run smoke tests before rollout",
			"recurrence_trigger": "deploy without smoke",
			"verification":       "smoke test job passes",
		})
		mistake = decodeBodyAt[learning.MistakeRecord](t, rec, http.StatusCreated)
		if mistake.Status != "open" || mistake.Scope != "project" ||
			mistake.ProjectID == nil || *mistake.ProjectID != fx.Project.ID ||
			mistake.WorkspaceID == nil || *mistake.WorkspaceID != fx.Workspace.ID ||
			mistake.ReportedByPrincipalID != fx.Owner.ID || mistake.ReportedByKind != "human" {
			t.Fatalf("mistake = %+v", mistake)
		}

		resolved := decodeBodyAt[learning.MistakeRecord](t,
			env.doWithToken(http.MethodPatch, "/v1/mistakes/"+mistake.ID+"/status", fx.Token, map[string]any{"status": "resolved"}),
			http.StatusOK)
		if resolved.Status != "resolved" {
			t.Fatalf("resolved mistake = %+v", resolved)
		}
		verified := decodeBodyAt[learning.MistakeRecord](t,
			env.doWithToken(http.MethodPatch, "/v1/mistakes/"+mistake.ID+"/status", fx.Token, map[string]any{"status": "verified"}),
			http.StatusOK)
		if verified.Status != "verified" {
			t.Fatalf("verified mistake = %+v", verified)
		}
		disallowed := env.doWithToken(http.MethodPatch, "/v1/mistakes/"+mistake.ID+"/status", fx.Token, map[string]any{"status": "open"})
		assertError(t, disallowed, http.StatusConflict, "conflict", "")
		invalid := env.doWithToken(http.MethodPatch, "/v1/mistakes/"+mistake.ID+"/status", fx.Token, map[string]any{"status": "bogus"})
		assertError(t, invalid, http.StatusBadRequest, "invalid_argument", "")
		missing := env.doWithToken(http.MethodPatch, "/v1/mistakes/mst_00000000000000000000000000000000/status", fx.Token, map[string]any{"status": "resolved"})
		assertError(t, missing, http.StatusNotFound, "not_found", "")
	})

	var lesson learning.Lesson
	t.Run("lesson propose review active retire", func(t *testing.T) {
		badEvidence := env.doWithToken(http.MethodPost, base+"/lessons", fx.Token, map[string]any{
			"title": "No evidence", "rule": "r", "condition": "c", "evidence": []string{},
		})
		assertError(t, badEvidence, http.StatusBadRequest, "invalid_argument", "")

		rec := env.doWithToken(http.MethodPost, base+"/lessons", fx.Token, map[string]any{
			"title":     "Always smoke test canary",
			"rule":      "Run smoke tests before full rollout",
			"condition": "before rollout",
			"evidence":  []string{"capture:" + firstCapture.Event.ID},
		})
		lesson = decodeBodyAt[learning.Lesson](t, rec, http.StatusCreated)
		if lesson.Status != "proposed" || lesson.Scope != "project" ||
			lesson.ProjectID == nil || *lesson.ProjectID != fx.Project.ID ||
			lesson.WorkspaceID == nil || *lesson.WorkspaceID != fx.Workspace.ID ||
			lesson.ProposedBy != fx.Owner.ID {
			t.Fatalf("proposed lesson = %+v", lesson)
		}

		badDecision := env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", fx.Token, map[string]any{
			"decision": "maybe", "note": "x",
		})
		assertError(t, badDecision, http.StatusBadRequest, "invalid_argument", "")

		reviewer, reviewerToken := env.createHumanTokenWithRole(fx.Token, "Lesson Reviewer", "admin")
		selfReview := env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", fx.Token, map[string]any{
			"decision": "approve", "note": "self",
		})
		assertError(t, selfReview, http.StatusForbidden, "forbidden", "")
		active := decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", reviewerToken, map[string]any{
			"decision": "approve",
			"note":     "good evidence",
		}), http.StatusOK)
		if active.Status != "active" || active.ReviewedBy == nil || *active.ReviewedBy != reviewer.ID ||
			active.ReviewNote == nil || *active.ReviewNote != "good evidence" {
			t.Fatalf("approved lesson = %+v", active)
		}

		list := decodeBodyAt[struct {
			Lessons []learning.Lesson `json:"lessons"`
		}](t, env.doWithToken(http.MethodGet, "/v1/lessons/active?project_id="+fx.Project.ID, fx.Token, nil), http.StatusOK)
		if len(list.Lessons) != 1 || list.Lessons[0].ID != lesson.ID {
			t.Fatalf("active lessons = %+v", list.Lessons)
		}
		orgList := decodeBodyAt[struct {
			Lessons []learning.Lesson `json:"lessons"`
		}](t, env.doWithToken(http.MethodGet, "/v1/lessons/active", fx.Token, nil), http.StatusOK)
		if orgList.Lessons == nil || len(orgList.Lessons) != 0 {
			t.Fatalf("project lesson leaked into org-only active list: %#v", orgList.Lessons)
		}

		retired := decodeBodyAt[learning.Lesson](t, env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/retire", fx.Token, map[string]any{
			"note": "superseded",
		}), http.StatusOK)
		if retired.Status != "retired" || retired.ReviewNote == nil || *retired.ReviewNote != "superseded" {
			t.Fatalf("retired lesson = %+v", retired)
		}
		listRec := env.doWithToken(http.MethodGet, "/v1/lessons/active?project_id="+fx.Project.ID, fx.Token, nil)
		after := decodeBodyAt[struct {
			Lessons []learning.Lesson `json:"lessons"`
		}](t, listRec, http.StatusOK)
		if after.Lessons == nil || len(after.Lessons) != 0 {
			t.Fatalf("active lessons after retire = %#v", after.Lessons)
		}
		reviewAgain := env.doWithToken(http.MethodPost, "/v1/lessons/"+lesson.ID+"/review", reviewerToken, map[string]any{
			"decision": "reject", "note": "too late",
		})
		assertError(t, reviewAgain, http.StatusConflict, "conflict", "")
	})

	t.Run("scope denial and cross org", func(t *testing.T) {
		fxB := env.newProjectFixture("Learning Beta")
		for _, tc := range []struct {
			method string
			target string
			body   any
		}{
			{http.MethodGet, base + "/captures", nil},
			{http.MethodPost, base + "/captures", map[string]any{"source": "manual", "kind": "k", "summary": "s", "content": "c"}},
			{http.MethodPost, base + "/feedback", map[string]any{"target_type": "m", "target_id": "1", "outcome": "accepted", "note": ""}},
			{http.MethodPost, base + "/mistakes", map[string]any{"root_cause": "r", "correction": "c", "recurrence_trigger": "t", "verification": "v"}},
			{http.MethodPost, base + "/lessons", map[string]any{"title": "t", "rule": "r", "condition": "c", "evidence": []string{"e"}}},
		} {
			rec := env.doWithToken(tc.method, tc.target, fxB.Token, tc.body)
			assertError(t, rec, http.StatusNotFound, "not_found", "")
		}
		foreignStatus := env.doWithToken(http.MethodPatch, "/v1/mistakes/"+mistake.ID+"/status", fxB.Token, map[string]any{"status": "retired"})
		assertError(t, foreignStatus, http.StatusNotFound, "not_found", "")
		foreignActive := env.doWithToken(http.MethodGet, "/v1/lessons/active?project_id="+fx.Project.ID, fxB.Token, nil)
		assertError(t, foreignActive, http.StatusNotFound, "not_found", "")
		foreignWorkspace := env.doWithToken(http.MethodGet, "/v1/lessons/active?workspace_id="+fxB.Workspace.ID, fx.Token, nil)
		assertError(t, foreignWorkspace, http.StatusNotFound, "not_found", "")
	})
}
