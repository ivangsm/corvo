package learning

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestMistakeLifecycleScopesValidationAndRollback(t *testing.T) {
	f := newFixture(t)

	baseCreate := RecordMistakeInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		RootCause: "root cause", Correction: "correction",
		RecurrenceTrigger: "trigger", Verification: "verification",
	}

	projectMistake, err := f.svc.RecordMistake(f.ctx, f.human, metaFor("mst_project"), RecordMistakeInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		TaskID: "tsk_mistake_1", RunID: "run_mistake_1",
		RootCause:         "root cause password=mistakesecret123",
		Correction:        "fix <private>secret correction</private>",
		RecurrenceTrigger: "when api_key=triggerkey99",
		Verification:      "verify sk-verify12345 equals",
	})
	if err != nil {
		t.Fatalf("RecordMistake project: %v", err)
	}
	if !id.Valid(id.PrefixMistake, projectMistake.ID) {
		t.Fatalf("mistake id %q is not valid", projectMistake.ID)
	}
	if projectMistake.Scope != "project" || projectMistake.Status != "open" {
		t.Fatalf("project mistake defaults = %+v", projectMistake)
	}
	if projectMistake.WorkspaceID == nil || *projectMistake.WorkspaceID != f.wsID ||
		projectMistake.ProjectID == nil || *projectMistake.ProjectID != f.projectID ||
		projectMistake.TaskID == nil || *projectMistake.TaskID != "tsk_mistake_1" ||
		projectMistake.RunID == nil || *projectMistake.RunID != "run_mistake_1" {
		t.Fatalf("project mistake scope refs = %+v", projectMistake)
	}
	if projectMistake.ReportedByPrincipalID != f.human.PrincipalID || projectMistake.ReportedByKind != "human" {
		t.Fatalf("project mistake reporter = %+v", projectMistake)
	}
	requireTimestamp(t, projectMistake.CreatedAt, "mistake.created_at")
	requireTimestamp(t, projectMistake.UpdatedAt, "mistake.updated_at")
	secrets := []string{"mistakesecret123", "secret correction", "triggerkey99", "sk-verify12345"}
	for _, text := range []string{projectMistake.RootCause, projectMistake.Correction, projectMistake.RecurrenceTrigger, projectMistake.Verification} {
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Fatalf("mistake text %q leaked secret %q", text, secret)
			}
		}
	}
	if !strings.Contains(projectMistake.Correction, "[REDACTED]") {
		t.Fatalf("mistake correction not redacted: %q", projectMistake.Correction)
	}

	workspaceMistake, err := f.svc.RecordMistake(f.ctx, f.agent, metaFor("mst_workspace"), RecordMistakeInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, Scope: "workspace",
		RootCause: "workspace root", Correction: "workspace fix",
		RecurrenceTrigger: "workspace trigger", Verification: "workspace verify",
	})
	if err != nil {
		t.Fatalf("RecordMistake workspace: %v", err)
	}
	if workspaceMistake.Scope != "workspace" || workspaceMistake.WorkspaceID == nil ||
		*workspaceMistake.WorkspaceID != f.wsID || workspaceMistake.ProjectID != nil ||
		workspaceMistake.TaskID != nil || workspaceMistake.RunID != nil ||
		workspaceMistake.ReportedByPrincipalID != f.agent.PrincipalID || workspaceMistake.ReportedByKind != "agent" {
		t.Fatalf("workspace mistake = %+v", workspaceMistake)
	}

	orgMistake, err := f.svc.RecordMistake(f.ctx, f.human, metaFor("mst_org"), RecordMistakeInput{
		OrgID: f.orgID, Scope: "org",
		RootCause: "org root", Correction: "org fix",
		RecurrenceTrigger: "org trigger", Verification: "org verify",
	})
	if err != nil {
		t.Fatalf("RecordMistake org: %v", err)
	}
	if orgMistake.Scope != "org" || orgMistake.WorkspaceID != nil || orgMistake.ProjectID != nil {
		t.Fatalf("org mistake = %+v", orgMistake)
	}

	if n := countRows(t, f.s, "audit_event", "action = 'mistake.record'", nil); n != 3 {
		t.Fatalf("mistake.record audit rows = %d, want 3", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'mistake.recorded'", nil); n != 3 {
		t.Fatalf("mistake.recorded outbox rows = %d, want 3", n)
	}
	assertAuditAndOutboxClean(t, f.s, secrets)

	// Invalid creation inputs and tenant scope checks.
	creationCases := []struct {
		name  string
		actor events.Actor
		meta  events.Meta
		in    RecordMistakeInput
		code  apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("mst_v_org"), in: func() RecordMistakeInput { in := baseCreate; in.OrgID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("mst_v_actor"), in: baseCreate, code: apperr.CodeForbidden},
		{name: "invalid scope", actor: f.human, meta: metaFor("mst_v_scope"), in: func() RecordMistakeInput { in := baseCreate; in.Scope = "global"; return in }(), code: apperr.CodeInvalidArgument},
		{name: "default project scope missing project", actor: f.human, meta: metaFor("mst_v_proj0"), in: func() RecordMistakeInput { in := baseCreate; in.ProjectID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "workspace scope missing workspace", actor: f.human, meta: metaFor("mst_v_ws0"), in: func() RecordMistakeInput {
			in := baseCreate
			in.Scope = "workspace"
			in.WorkspaceID = ""
			in.ProjectID = ""
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "blank root cause", actor: f.human, meta: metaFor("mst_v_root"), in: func() RecordMistakeInput { in := baseCreate; in.RootCause = " "; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank correction", actor: f.human, meta: metaFor("mst_v_fix"), in: func() RecordMistakeInput { in := baseCreate; in.Correction = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank recurrence trigger", actor: f.human, meta: metaFor("mst_v_trig"), in: func() RecordMistakeInput { in := baseCreate; in.RecurrenceTrigger = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank verification", actor: f.human, meta: metaFor("mst_v_verify"), in: func() RecordMistakeInput { in := baseCreate; in.Verification = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "long root cause", actor: f.human, meta: metaFor("mst_v_long"), in: func() RecordMistakeInput {
			in := baseCreate
			in.RootCause = strings.Repeat("r", maxMistakeTextLength+1)
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "cross-org project", actor: f.human, meta: metaFor("mst_v_proj"), in: func() RecordMistakeInput { in := baseCreate; in.ProjectID = f.otherProj; return in }(), code: apperr.CodeNotFound},
		{name: "cross-org workspace", actor: f.human, meta: metaFor("mst_v_ws"), in: func() RecordMistakeInput { in := baseCreate; in.WorkspaceID = f.otherWSID; return in }(), code: apperr.CodeNotFound},
		{name: "workspace project mismatch", actor: f.human, meta: metaFor("mst_v_mismatch"), in: func() RecordMistakeInput {
			in := baseCreate
			in.Scope = "workspace"
			in.WorkspaceID = f.ws2ID
			return in
		}(), code: apperr.CodeNotFound},
		{name: "rollback on audit validation failure", actor: f.human, meta: events.Meta{}, in: func() RecordMistakeInput {
			in := baseCreate
			in.RootCause = "rollback mistake root"
			return in
		}(), code: apperr.CodeInvalidArgument},
	}
	for _, tc := range creationCases {
		t.Run("create_"+tc.name, func(t *testing.T) {
			beforeMistakes := countRows(t, f.s, "mistake_record", "", nil)
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.RecordMistake(f.ctx, tc.actor, tc.meta, tc.in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "mistake_record", "", nil); got != beforeMistakes {
				t.Fatalf("mistake_record rows = %d, want unchanged %d", got, beforeMistakes)
			}
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if n := countRows(t, f.s, "mistake_record", "root_cause = 'rollback mistake root'", nil); n != 0 {
		t.Fatalf("failed transaction left mistake row: %d", n)
	}

	// Lifecycle: open -> resolved -> verified -> retired; same-status calls are
	// idempotent and write no event; disallowed transitions conflict cleanly.
	statusAuditCount := func(t *testing.T) int {
		t.Helper()
		return countRows(t, f.s, "audit_event", "action = 'mistake.status'", nil)
	}
	statusOutboxCount := func(t *testing.T) int {
		t.Helper()
		return countRows(t, f.s, "outbox_event", "event_type = 'mistake.status_changed'", nil)
	}

	sameOpen, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_same_open"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "open",
	})
	if err != nil {
		t.Fatalf("idempotent open->open: %v", err)
	}
	if sameOpen.Status != "open" || sameOpen.UpdatedAt != projectMistake.UpdatedAt {
		t.Fatalf("idempotent open->open changed record: %+v vs %+v", sameOpen, projectMistake)
	}
	if statusAuditCount(t) != 0 || statusOutboxCount(t) != 0 {
		t.Fatalf("idempotent same-status update wrote audit/outbox")
	}

	beforeAudit := statusAuditCount(t)
	beforeOutbox := statusOutboxCount(t)
	resolved, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_resolved"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "resolved",
	})
	if err != nil {
		t.Fatalf("open->resolved: %v", err)
	}
	if resolved.Status != "resolved" || resolved.UpdatedAt < projectMistake.UpdatedAt {
		t.Fatalf("resolved mistake = %+v", resolved)
	}
	if statusAuditCount(t) != beforeAudit+1 || statusOutboxCount(t) != beforeOutbox+1 {
		t.Fatalf("open->resolved audit/outbox counts = %d/%d, want %d/%d",
			statusAuditCount(t), statusOutboxCount(t), beforeAudit+1, beforeOutbox+1)
	}

	sameResolved, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_same_resolved"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "resolved",
	})
	if err != nil || sameResolved.Status != "resolved" || sameResolved.UpdatedAt != resolved.UpdatedAt {
		t.Fatalf("idempotent resolved->resolved = (%+v, %v)", sameResolved, err)
	}
	if statusAuditCount(t) != beforeAudit+1 || statusOutboxCount(t) != beforeOutbox+1 {
		t.Fatalf("idempotent resolved->resolved wrote audit/outbox")
	}

	verified, err := f.svc.UpdateMistakeStatus(f.ctx, f.agent, metaFor("mst_verified"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "verified",
	})
	if err != nil || verified.Status != "verified" {
		t.Fatalf("resolved->verified = (%+v, %v)", verified, err)
	}
	if statusAuditCount(t) != beforeAudit+2 || statusOutboxCount(t) != beforeOutbox+2 {
		t.Fatalf("resolved->verified audit/outbox counts = %d/%d, want %d/%d",
			statusAuditCount(t), statusOutboxCount(t), beforeAudit+2, beforeOutbox+2)
	}

	// verified -> open is disallowed.
	_, err = f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_bad"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "open",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	if rows := requireRows(t, f.s, `SELECT status, type::string(updated_at) AS updated_at FROM mistake_record WHERE record::id(id) = $id;`,
		map[string]any{"id": projectMistake.ID}); len(rows) != 1 || rows[0]["status"] != "verified" || rows[0]["updated_at"] != verified.UpdatedAt {
		t.Fatalf("conflicting transition mutated mistake: %#v", rows)
	}
	if statusAuditCount(t) != beforeAudit+2 || statusOutboxCount(t) != beforeOutbox+2 {
		t.Fatalf("conflicting transition wrote audit/outbox")
	}

	retired, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_retired"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "retired",
	})
	if err != nil || retired.Status != "retired" {
		t.Fatalf("verified->retired = (%+v, %v)", retired, err)
	}
	if statusAuditCount(t) != beforeAudit+3 || statusOutboxCount(t) != beforeOutbox+3 {
		t.Fatalf("verified->retired audit/outbox counts = %d/%d, want %d/%d",
			statusAuditCount(t), statusOutboxCount(t), beforeAudit+3, beforeOutbox+3)
	}

	// retired is terminal for different statuses and same-status is idempotent.
	_, err = f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_retired_bad"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "open",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	sameRetired, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_retired_same"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "retired",
	})
	if err != nil || sameRetired.Status != "retired" || sameRetired.UpdatedAt != retired.UpdatedAt {
		t.Fatalf("idempotent retired->retired = (%+v, %v)", sameRetired, err)
	}
	if statusAuditCount(t) != beforeAudit+3 || statusOutboxCount(t) != beforeOutbox+3 {
		t.Fatalf("terminal transitions wrote audit/outbox")
	}

	// Workspace mistake: open -> verified conflicts; open -> resolved -> open ->
	// retired is allowed.
	_, err = f.svc.UpdateMistakeStatus(f.ctx, f.agent, metaFor("mst_ws_bad"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: workspaceMistake.ID, Status: "verified",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	wsResolved, err := f.svc.UpdateMistakeStatus(f.ctx, f.agent, metaFor("mst_ws_resolved"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: workspaceMistake.ID, Status: "resolved",
	})
	if err != nil || wsResolved.Status != "resolved" {
		t.Fatalf("workspace open->resolved = (%+v, %v)", wsResolved, err)
	}
	wsOpen, err := f.svc.UpdateMistakeStatus(f.ctx, f.agent, metaFor("mst_ws_open"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: workspaceMistake.ID, Status: "open",
	})
	if err != nil || wsOpen.Status != "open" {
		t.Fatalf("workspace resolved->open = (%+v, %v)", wsOpen, err)
	}
	wsRetired, err := f.svc.UpdateMistakeStatus(f.ctx, f.agent, metaFor("mst_ws_retired"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: workspaceMistake.ID, Status: "retired",
	})
	if err != nil || wsRetired.Status != "retired" {
		t.Fatalf("workspace open->retired = (%+v, %v)", wsRetired, err)
	}

	// Org mistake: open -> resolved -> retired is allowed.
	orgResolved, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_org_resolved"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: orgMistake.ID, Status: "resolved",
	})
	if err != nil || orgResolved.Status != "resolved" {
		t.Fatalf("org open->resolved = (%+v, %v)", orgResolved, err)
	}
	orgRetired, err := f.svc.UpdateMistakeStatus(f.ctx, f.human, metaFor("mst_org_retired"), UpdateMistakeStatusInput{
		OrgID: f.orgID, MistakeID: orgMistake.ID, Status: "retired",
	})
	if err != nil || orgRetired.Status != "retired" {
		t.Fatalf("org resolved->retired = (%+v, %v)", orgRetired, err)
	}

	// Validation and isolation for status updates.
	rollbackMistake, err := f.svc.RecordMistake(f.ctx, f.human, metaFor("mst_rollback_create"), RecordMistakeInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		RootCause: "rollback status root", Correction: "fix status",
		RecurrenceTrigger: "status trigger", Verification: "status verify",
	})
	if err != nil {
		t.Fatalf("RecordMistake rollback fixture: %v", err)
	}
	updateCases := []struct {
		name  string
		actor events.Actor
		meta  events.Meta
		in    UpdateMistakeStatusInput
		code  apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("upd_v_org"), in: UpdateMistakeStatusInput{OrgID: "", MistakeID: projectMistake.ID, Status: "resolved"}, code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("upd_v_actor"), in: UpdateMistakeStatusInput{OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "resolved"}, code: apperr.CodeForbidden},
		{name: "cross-org mistake", actor: f.otherActor, meta: metaFor("upd_v_cross"), in: UpdateMistakeStatusInput{OrgID: f.otherOrgID, MistakeID: projectMistake.ID, Status: "open"}, code: apperr.CodeNotFound},
		{name: "unknown mistake", actor: f.human, meta: metaFor("upd_v_missing"), in: UpdateMistakeStatusInput{OrgID: f.orgID, MistakeID: mustID(t, id.PrefixMistake), Status: "resolved"}, code: apperr.CodeNotFound},
		{name: "blank mistake id", actor: f.human, meta: metaFor("upd_v_blank_id"), in: UpdateMistakeStatusInput{OrgID: f.orgID, MistakeID: " ", Status: "resolved"}, code: apperr.CodeInvalidArgument},
		{name: "invalid status", actor: f.human, meta: metaFor("upd_v_status"), in: UpdateMistakeStatusInput{OrgID: f.orgID, MistakeID: projectMistake.ID, Status: "bogus"}, code: apperr.CodeInvalidArgument},
		{name: "rollback on audit validation failure", actor: f.human, meta: events.Meta{}, in: UpdateMistakeStatusInput{OrgID: f.orgID, MistakeID: rollbackMistake.ID, Status: "resolved"}, code: apperr.CodeInvalidArgument},
	}
	for _, tc := range updateCases {
		t.Run("update_"+tc.name, func(t *testing.T) {
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.UpdateMistakeStatus(f.ctx, tc.actor, tc.meta, tc.in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if rows := requireRows(t, f.s, `SELECT status FROM mistake_record WHERE record::id(id) = $id;`,
		map[string]any{"id": rollbackMistake.ID}); len(rows) != 1 || rows[0]["status"] != "open" {
		t.Fatalf("failed status update left wrong state: %#v", rows)
	}

	// Status audit/outbox payloads carry status transitions but no narrative.
	updateOutbox := requireRows(t, f.s,
		`SELECT payload_json FROM outbox_event WHERE event_type = 'mistake.status_changed' ORDER BY sequence ASC LIMIT 1;`, nil)
	if len(updateOutbox) != 1 {
		t.Fatalf("status outbox rows = %#v", updateOutbox)
	}
	payload := stringValue(updateOutbox[0]["payload_json"])
	if !strings.Contains(payload, `"resolved"`) || !strings.Contains(payload, `"open"`) {
		t.Fatalf("status outbox payload missing transition: %s", payload)
	}
	assertAuditAndOutboxClean(t, f.s, secrets)
	for _, chain := range []string{"project:" + f.projectID, "workspace:" + f.wsID, "org:" + f.orgID} {
		if err := events.VerifyChain(f.ctx, f.s, chain); err != nil {
			t.Fatalf("VerifyChain(%s): %v", chain, err)
		}
	}
}
