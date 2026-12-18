package instructions

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestInstructionRedactionAndAdminRBAC(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	base := CreateInstructionInput{
		OrgID: f.orgID, Scope: ScopeProject, ProjectID: f.projectID,
		Title: "Title db_password=titlesecret", Body: "Body Authorization: Bearer bodysecret123", Priority: PriorityHigh,
	}
	if _, err := f.svc.CreateInstruction(ctx, f.agent, metaFor("ins_agent_forbid"), base); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("agent CreateInstruction error = %v, want forbidden", err)
	}
	if _, err := f.svc.CreateInstruction(ctx, f.reviewer, metaFor("ins_reviewer_forbid"), base); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("non-admin reviewer CreateInstruction error = %v, want forbidden", err)
	}

	created, err := f.svc.CreateInstruction(ctx, f.human, metaFor("ins_redact"), base)
	if err != nil {
		t.Fatalf("CreateInstruction: %v", err)
	}
	for _, text := range []string{created.Title, created.Body} {
		for _, secret := range []string{"titlesecret", "bodysecret123"} {
			if strings.Contains(text, secret) {
				t.Fatalf("created instruction leaked %q: %q", secret, text)
			}
		}
	}
	if !strings.Contains(created.Title, "[REDACTED]") || !strings.Contains(created.Body, "[REDACTED]") {
		t.Fatalf("created instruction missing redaction: %+v", created)
	}
	revRows := requireRows(t, f.s,
		`SELECT title, body FROM instruction_revision WHERE instruction_id = $id AND version = 1;`,
		map[string]any{"id": created.ID})
	if len(revRows) != 1 || strings.Contains(stringValue(revRows[0]["title"]), "titlesecret") || strings.Contains(stringValue(revRows[0]["body"]), "bodysecret123") {
		t.Fatalf("instruction_revision leaked secret: %#v", revRows)
	}

	if _, err := f.svc.UpdateInstruction(ctx, f.agent, metaFor("upd_agent_forbid"), f.orgID, created.ID, 1,
		"x", "y", "high", "", nil); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("agent UpdateInstruction error = %v, want forbidden", err)
	}
	updated, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("upd_redact"), f.orgID, created.ID, 1,
		"Updated webhook_secret=updtitlesecret", "Updated bootstrap_token=updbodsecret", "low", "", nil)
	if err != nil {
		t.Fatalf("UpdateInstruction: %v", err)
	}
	for _, text := range []string{updated.Title, updated.Body} {
		for _, secret := range []string{"updtitlesecret", "updbodsecret"} {
			if strings.Contains(text, secret) {
				t.Fatalf("updated instruction leaked %q: %q", secret, text)
			}
		}
	}
	if !strings.Contains(updated.Title, "[REDACTED]") || !strings.Contains(updated.Body, "[REDACTED]") {
		t.Fatalf("updated instruction missing redaction: %+v", updated)
	}
	row := requireRows(t, f.s,
		`SELECT title, body FROM instruction WHERE record::id(id) = $id;`, map[string]any{"id": created.ID})
	if len(row) != 1 || strings.Contains(stringValue(row[0]["title"]), "updtitlesecret") || strings.Contains(stringValue(row[0]["body"]), "updbodsecret") {
		t.Fatalf("stored instruction leaked secret: %#v", row)
	}
}
