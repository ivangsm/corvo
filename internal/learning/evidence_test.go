package learning

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestLessonEvidenceDurabilityMemoryAndRollback(t *testing.T) {
	f := newFixture(t)
	requireExec(t, f.s,
		`CREATE memory_entry SET id = 'mem_lesson_project', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			key = 'lesson/project-key', content = 'project content', digest = 'sha256:lesson-project', head_hash = 'head1',
			revision = 1, archived = false, created_by = $human_id, updated_by = $human_id;`,
		map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.projectID, "human_id": f.human.PrincipalID})
	requireExec(t, f.s,
		`CREATE memory_entry SET id = 'mem_lesson_other_project', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			key = 'lesson/other-project-key', content = 'other project content', digest = 'sha256:lesson-other', head_hash = 'head2',
			revision = 1, archived = false, created_by = $human_id, updated_by = $human_id;`,
		map[string]any{"org_id": f.orgID, "ws_id": f.wsID, "project_id": f.otherProjectID, "human_id": f.human.PrincipalID})
	requireExec(t, f.s,
		`CREATE memory_entry SET id = 'mem_lesson_other_org', org_id = $org_id, workspace_id = $ws_id, project_id = $project_id,
			key = 'lesson/org-key', content = 'other org content', digest = 'sha256:lesson-org', head_hash = 'head3',
			revision = 1, archived = false, created_by = $human_id, updated_by = $human_id;`,
		map[string]any{"org_id": f.otherOrgID, "ws_id": f.otherWSID, "project_id": f.otherProj, "human_id": f.otherActor.PrincipalID})

	base := func() ProposeLessonInput {
		return ProposeLessonInput{
			OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
			Title: "Evidence lesson", Rule: "Use durable evidence", Condition: "Always",
			Evidence: []string{"memory:lesson/project-key"},
		}
	}

	type invalidCase struct {
		name     string
		evidence string
		mod      func(*ProposeLessonInput)
		code     apperr.Code
	}
	invalidCases := []invalidCase{
		{name: "missing memory", evidence: "memory:missing", code: apperr.CodeNotFound},
		{name: "missing memory case insensitive", evidence: "MEMORY:missing", code: apperr.CodeNotFound},
		{name: "memory key in other project", evidence: "memory:lesson/other-project-key", code: apperr.CodeNotFound},
		{name: "memory key in other org", evidence: "memory:lesson/org-key", code: apperr.CodeNotFound},
		{name: "empty memory key", evidence: "memory:", code: apperr.CodeInvalidArgument},
		{name: "blank memory key", evidence: "memory:   ", code: apperr.CodeInvalidArgument},
		{name: "absolute path", evidence: "/tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "user path", evidence: "~/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "file URI absolute", evidence: "file:///tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "file URI local host", evidence: "file://localhost/tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "file absolute path", evidence: "file:/tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "relative tmp path", evidence: "file:../tmp/evidence.txt", code: apperr.CodeInvalidArgument},
		{name: "workspace scope missing memory", evidence: "memory:missing", code: apperr.CodeNotFound, mod: func(in *ProposeLessonInput) {
			in.Scope = "workspace"
			in.ProjectID = ""
		}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			in.Evidence = []string{tc.evidence}
			if tc.mod != nil {
				tc.mod(&in)
			}
			beforeLessons := countRows(t, f.s, "lesson_candidate", "", nil)
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			beforeMemory := countRows(t, f.s, "memory_entry", "", nil)
			_, err := f.svc.ProposeLesson(f.ctx, f.human, metaFor("les_evidence_bad"), in)
			requireAppCode(t, err, tc.code)
			if tc.code == apperr.CodeInvalidArgument && (strings.HasPrefix(tc.evidence, "file:") || tc.name == "absolute path" || tc.name == "user path") {
				if !strings.Contains(err.Error(), "durable references") {
					t.Fatalf("error %q does not mention durable references", err.Error())
				}
			}
			if got := countRows(t, f.s, "lesson_candidate", "", nil); got != beforeLessons {
				t.Fatalf("lesson_candidate rows = %d, want unchanged %d", got, beforeLessons)
			}
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
			if got := countRows(t, f.s, "memory_entry", "", nil); got != beforeMemory {
				t.Fatalf("memory_entry rows = %d, want unchanged %d", got, beforeMemory)
			}
		})
	}

	// Explicit memory:<key> existence, case-insensitive prefix, literal keys,
	// legacy refs, and redaction all remain valid.
	positive := []struct {
		name     string
		evidence []string
		mod      func(*ProposeLessonInput)
		want     []string
	}{
		{name: "memory existing", evidence: []string{"memory:lesson/project-key"}, want: []string{"memory:lesson/project-key"}},
		{name: "memory existing case insensitive", evidence: []string{"MEMORY:lesson/project-key"}, want: []string{"MEMORY:lesson/project-key"}},
		{name: "literal existing key", evidence: []string{"lesson/project-key"}, want: []string{"lesson/project-key"}},
		{name: "workspace scope memory in org", evidence: []string{"memory:lesson/other-project-key"}, want: []string{"memory:lesson/other-project-key"}, mod: func(in *ProposeLessonInput) {
			in.Scope = "workspace"
			in.ProjectID = ""
		}},
		{name: "org scope memory in org", evidence: []string{"memory:lesson/other-project-key"}, want: []string{"memory:lesson/other-project-key"}, mod: func(in *ProposeLessonInput) {
			in.Scope = "org"
			in.ProjectID = ""
			in.WorkspaceID = ""
		}},
		{name: "legacy refs", evidence: []string{
			"git:abc123", "test:ok", "tests:pass", "log", "x", "capture:cap_123",
			"evidence", "notes", "note:progress", "file:docs/design.md", "artifact:ADR-1",
		}, want: []string{
			"git:abc123", "test:ok", "tests:pass", "log", "x", "capture:cap_123",
			"evidence", "notes", "note:progress", "file:docs/design.md", "artifact:ADR-1",
		}},
		{name: "redaction preserved", evidence: []string{"git:abc123", "sk-evidencesecret123"}, want: []string{"git:abc123", "[REDACTED]"}},
	}
	for _, tc := range positive {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			in.Evidence = tc.evidence
			if tc.mod != nil {
				tc.mod(&in)
			}
			lesson, err := f.svc.ProposeLesson(f.ctx, f.human, metaFor("les_evidence_ok"), in)
			if err != nil {
				t.Fatalf("ProposeLesson: %v", err)
			}
			var got []string
			if err := json.Unmarshal([]byte(lesson.EvidenceJSON), &got); err != nil {
				t.Fatalf("decode evidence_json: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("evidence = %#v, want %#v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("evidence[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
			if strings.Contains(lesson.EvidenceJSON, "evidencesecret123") {
				t.Fatalf("evidence leaked secret: %s", lesson.EvidenceJSON)
			}
		})
	}
}
