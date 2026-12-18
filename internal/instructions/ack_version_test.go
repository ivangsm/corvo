package instructions

import (
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestInstructionAcknowledgeVersionedAndRejectsArchivedExpired(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	instr := f.create(t, CreateInstructionInput{
		Scope: ScopeProject, ProjectID: f.projectID, Title: "versioned ack", Body: "body", Priority: PriorityHigh,
	})

	ackV1, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack_v1"), f.orgID, instr.ID)
	if err != nil {
		t.Fatalf("Acknowledge v1: %v", err)
	}
	if ackV1.Version != 1 || ackV1.InstructionID != instr.ID || ackV1.PrincipalID != f.human.PrincipalID {
		t.Fatalf("ack v1 = %+v", ackV1)
	}
	ackV1Again, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack_v1_again"), f.orgID, instr.ID)
	if err != nil || ackV1Again != ackV1 {
		t.Fatalf("idempotent ack v1 = %+v err=%v, want %+v", ackV1Again, err, ackV1)
	}

	updated, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("update_v2"), f.orgID, instr.ID, 1,
		"versioned ack v2", "body v2", "critical", "active", nil)
	if err != nil {
		t.Fatalf("UpdateInstruction v2: %v", err)
	}
	if updated.Version != 2 {
		t.Fatalf("updated version = %d, want 2", updated.Version)
	}
	ackV2, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack_v2"), f.orgID, instr.ID)
	if err != nil {
		t.Fatalf("Acknowledge v2: %v", err)
	}
	if ackV2.Version != 2 || ackV2.ID == ackV1.ID || ackV2.PrincipalID != f.human.PrincipalID {
		t.Fatalf("ack v2 = %+v, want new row for version 2", ackV2)
	}
	ackV2Again, err := f.svc.Acknowledge(ctx, f.human, metaFor("ack_v2_again"), f.orgID, instr.ID)
	if err != nil || ackV2Again != ackV2 {
		t.Fatalf("idempotent ack v2 = %+v err=%v, want %+v", ackV2Again, err, ackV2)
	}
	rows := requireRows(t, f.s,
		`SELECT version, record::id(id) AS id FROM instruction_ack
			WHERE org_id = $org_id AND instruction_id = $instruction_id AND principal_id = $principal_id
			ORDER BY version ASC;`,
		map[string]any{"org_id": f.orgID, "instruction_id": instr.ID, "principal_id": f.human.PrincipalID})
	if len(rows) != 2 {
		t.Fatalf("ack rows = %d, want 2: %#v", len(rows), rows)
	}
	v0, _ := intValue(rows[0]["version"])
	v1, _ := intValue(rows[1]["version"])
	if v0 != 1 || v1 != 2 || rows[0]["id"] != ackV1.ID || rows[1]["id"] != ackV2.ID {
		t.Fatalf("ack history rows = %#v", rows)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'instruction.acknowledge'", nil); n != 2 {
		t.Fatalf("ack audit rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'instruction.acknowledged'", nil); n != 2 {
		t.Fatalf("ack outbox rows = %d, want 2", n)
	}

	archived, err := f.svc.UpdateInstruction(ctx, f.human, metaFor("archive_v3"), f.orgID, instr.ID, 2,
		"versioned ack v3", "body v3", "low", "archived", nil)
	if err != nil {
		t.Fatalf("archive v3: %v", err)
	}
	if archived.Status != "archived" {
		t.Fatalf("archived status = %q", archived.Status)
	}
	_, err = f.svc.Acknowledge(ctx, f.agent, metaFor("ack_archived"), f.orgID, instr.ID)
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "instruction_ack", "principal_id = $principal_id", map[string]any{"principal_id": f.agent.PrincipalID}); n != 0 {
		t.Fatalf("archived ack wrote rows: %d", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'instruction.acknowledge'", nil); n != 2 {
		t.Fatalf("archived ack wrote audit rows: %d, want 2", n)
	}

	past := time.Now().UTC().Add(-time.Minute)
	expiredInstr := f.create(t, CreateInstructionInput{
		Scope: ScopeOrg, Title: "expired ack", Body: "body", Priority: PriorityNormal, ExpiresAt: &past,
	})
	_, err = f.svc.Acknowledge(ctx, f.human, metaFor("ack_expired"), f.orgID, expiredInstr.ID)
	requireAppCode(t, err, apperr.CodeConflict)
	if n := countRows(t, f.s, "instruction_ack", "instruction_id = $id", map[string]any{"id": expiredInstr.ID}); n != 0 {
		t.Fatalf("expired ack wrote rows: %d", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
