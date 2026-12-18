package identity

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auth"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/store"
)

func assertNoSecretsInAuditAndOutbox(t *testing.T, s *store.Store, orgID string, secrets ...string) {
	t.Helper()
	auditRows := requireRows(t, s, `SELECT metadata_json FROM audit_event WHERE org_id = $org;`, map[string]any{"org": orgID})
	outboxRows := requireRows(t, s, `SELECT payload_json FROM outbox_event WHERE org_id = $org;`, map[string]any{"org": orgID})
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		for _, row := range auditRows {
			if text := stringValue(row["metadata_json"]); strings.Contains(text, secret) {
				t.Fatalf("audit metadata leaked secret %q: %s", secret, text)
			}
		}
		for _, row := range outboxRows {
			if text := stringValue(row["payload_json"]); strings.Contains(text, secret) {
				t.Fatalf("outbox payload leaked secret %q: %s", secret, text)
			}
		}
	}
}

func TestBootstrapAndAuthenticateToken(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)

	res, err := svc.Bootstrap(ctx, events.Meta{RequestID: "req_boot", TraceID: "trace_boot"}, BootstrapInput{
		OrganizationName: "  Acme Corp  ",
		OwnerDisplayName: "  Ada Lovelace  ",
		OwnerEmail:       "  ada@example.com  ",
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	if !strings.HasPrefix(res.Organization.ID, "org_") || res.Organization.Name != "Acme Corp" {
		t.Fatalf("organization = %+v", res.Organization)
	}
	createdAt := requireTimestamp(t, res.Organization.CreatedAt, "organization.created_at")
	updatedAt := requireTimestamp(t, res.Organization.UpdatedAt, "organization.updated_at")
	if updatedAt.Before(createdAt) {
		t.Fatalf("organization updated_at %s before created_at %s", updatedAt, createdAt)
	}
	if res.Owner.Kind != "human" || res.Owner.Role != "owner" || res.Owner.Status != "active" ||
		res.Owner.OrgID != res.Organization.ID || res.Owner.DisplayName != "Ada Lovelace" ||
		res.Owner.Email == nil || *res.Owner.Email != "ada@example.com" {
		t.Fatalf("owner = %+v", res.Owner)
	}
	requireTimestamp(t, res.Owner.CreatedAt, "owner.created_at")
	requireTimestamp(t, res.Owner.UpdatedAt, "owner.updated_at")

	if !strings.HasPrefix(res.Token.Plain, auth.TokenPrefix) || !auth.ValidTokenShape(res.Token.Plain) {
		t.Fatalf("bootstrap token plaintext has invalid shape")
	}
	if res.Token.Token.Label != "bootstrap" || res.Token.Token.Status != "active" ||
		res.Token.Token.OrgID != res.Organization.ID || res.Token.Token.PrincipalID != res.Owner.ID ||
		res.Token.Token.TokenHint == "" || res.Token.Token.ExpiresAt != nil ||
		res.Token.Token.LastUsedAt != nil || res.Token.Token.RevokedAt != nil {
		t.Fatalf("bootstrap token metadata = %+v", res.Token.Token)
	}
	requireTimestamp(t, res.Token.Token.CreatedAt, "bootstrap_token.created_at")

	// Stored hash matches the returned plaintext and no plaintext is stored.
	hash := auth.HashToken(res.Token.Plain)
	tokenRows := requireRows(t, s, `SELECT token_hash, token_hint, last_used_at, expires_at, revoked_at FROM api_token WHERE record::id(id) = $id;`,
		map[string]any{"id": res.Token.Token.ID})
	if len(tokenRows) != 1 || tokenRows[0]["token_hash"] != hash || tokenRows[0]["token_hint"] != res.Token.Token.TokenHint ||
		tokenRows[0]["last_used_at"] != nil || tokenRows[0]["expires_at"] != nil || tokenRows[0]["revoked_at"] != nil {
		t.Fatalf("stored token row = %#v", tokenRows)
	}

	authRes, err := svc.AuthenticateToken(ctx, res.Token.Plain)
	if err != nil {
		t.Fatalf("AuthenticateToken: %v", err)
	}
	if authRes.Principal.ID != res.Owner.ID || authRes.Principal.OrgID != res.Organization.ID ||
		authRes.Principal.Kind != "human" || authRes.Principal.Role != "owner" {
		t.Fatalf("authenticated principal = %+v", authRes.Principal)
	}
	if authRes.AgentProfile != nil {
		t.Fatalf("human authenticated with unexpected agent profile: %+v", authRes.AgentProfile)
	}
	if authRes.Token.ID != res.Token.Token.ID || authRes.Token.LastUsedAt != nil || authRes.Token.TokenHint != res.Token.Token.TokenHint {
		t.Fatalf("authenticated token = %+v", authRes.Token)
	}
	// Authentication must not write last_used_at.
	afterRows := requireRows(t, s, `SELECT last_used_at FROM api_token WHERE record::id(id) = $id;`,
		map[string]any{"id": res.Token.Token.ID})
	if len(afterRows) != 1 || afterRows[0]["last_used_at"] != nil {
		t.Fatalf("last_used_at changed after AuthenticateToken: %#v", afterRows)
	}

	// Audit and outbox rows: chain valid, outbox genesis, no token secret/hash.
	chainID := "org:" + res.Organization.ID
	if err := events.VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain(org): %v", err)
	}
	auditRows := requireRows(t, s,
		`SELECT record::id(id) AS id, action, resource_type, resource_id, outcome, actor_principal_id, actor_kind, metadata_json
		FROM audit_event WHERE org_id = $org;`, map[string]any{"org": res.Organization.ID})
	if len(auditRows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(auditRows))
	}
	row := auditRows[0]
	if row["action"] != "organization.bootstrap" || row["resource_type"] != "organization" ||
		row["resource_id"] != res.Organization.ID || row["outcome"] != "success" ||
		row["actor_principal_id"] != "bootstrap" || row["actor_kind"] != "system" {
		t.Fatalf("bootstrap audit row = %#v", row)
	}
	if meta := stringValue(row["metadata_json"]); !strings.Contains(meta, res.Organization.ID) || !strings.Contains(meta, res.Owner.ID) {
		t.Fatalf("bootstrap audit metadata missing ids: %s", meta)
	}
	outboxRows := requireRows(t, s,
		`SELECT sequence, event_type, entity_type, entity_id, payload_json FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": res.Organization.ID})
	if len(outboxRows) != 1 {
		t.Fatalf("outbox rows = %d, want 1", len(outboxRows))
	}
	if seq, _ := intValue(outboxRows[0]["sequence"]); seq != 1 || outboxRows[0]["event_type"] != "organization.bootstrap" ||
		outboxRows[0]["entity_type"] != "organization" || outboxRows[0]["entity_id"] != res.Organization.ID {
		t.Fatalf("bootstrap outbox row = %#v", outboxRows[0])
	}
	payload := stringValue(outboxRows[0]["payload_json"])
	if !strings.Contains(payload, res.Organization.ID) || !strings.Contains(payload, res.Owner.ID) {
		t.Fatalf("bootstrap outbox payload missing ids: %s", payload)
	}
	if strings.Contains(payload, res.Token.Plain) || strings.Contains(payload, hash) {
		t.Fatalf("bootstrap outbox payload leaked token: %s", payload)
	}
	assertNoSecretsInAuditAndOutbox(t, s, res.Organization.ID, res.Token.Plain, hash)
}

func TestBootstrapValidationAndRollback(t *testing.T) {
	svc, s := newTestService(t, 2)
	ctx := testContext(t)

	invalidInputs := []BootstrapInput{
		{OrganizationName: "  ", OwnerDisplayName: "Owner"},
		{OrganizationName: "Org", OwnerDisplayName: "  "},
		{OrganizationName: "Bad\nOrg", OwnerDisplayName: "Owner"},
		{OrganizationName: "Org", OwnerDisplayName: "Bad\tOwner"},
		{OrganizationName: strings.Repeat("a", maxNameLength+1), OwnerDisplayName: "Owner"},
		{OrganizationName: "Org", OwnerDisplayName: "Owner", OwnerEmail: "bad\x00email"},
		{OrganizationName: "Org", OwnerDisplayName: "Owner", OwnerEmail: strings.Repeat("e", maxEmailLength+1)},
	}
	for i, in := range invalidInputs {
		_, err := svc.Bootstrap(ctx, events.Meta{RequestID: "req_bad"}, in)
		if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
			t.Fatalf("case %d: err = %v, want invalid_argument", i, err)
		}
	}
	for _, table := range []string{"organization", "principal", "api_token", "audit_event", "outbox_event"} {
		if n := countRows(t, s, table); n != 0 {
			t.Fatalf("%s rows after invalid bootstrap = %d, want 0", table, n)
		}
	}

	// A failure in RecordTx (missing request_id) happens after domain inserts and
	// must roll the whole bootstrap transaction back.
	_, err := svc.Bootstrap(ctx, events.Meta{}, BootstrapInput{
		OrganizationName: "Rollback Org",
		OwnerDisplayName: "Owner",
	})
	if err == nil {
		t.Fatalf("Bootstrap without request_id: expected error")
	}
	for _, table := range []string{"organization", "principal", "api_token", "audit_event", "outbox_event"} {
		if n := countRows(t, s, table); n != 0 {
			t.Fatalf("%s rows after rolled-back bootstrap = %d, want 0", table, n)
		}
	}
}

func TestWorkspaceProjectLifecycleAndIsolation(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	bootA := bootstrapFixture(t, svc, "Alpha", "alpha@example.com")
	orgA := bootA.Organization.ID
	actorA := actorFor(bootA.Owner, "owner")

	// Validation and actor scoping.
	if _, err := svc.CreateWorkspace(ctx, actorA, metaFor("ws_bad"), orgA, "  "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank workspace name error = %v, want invalid_argument", err)
	}
	if _, err := svc.CreateWorkspace(ctx, actorA, metaFor("ws_bad"), orgA, "Bad\nName"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("control workspace name error = %v, want invalid_argument", err)
	}
	if _, err := svc.CreateWorkspace(ctx, events.Actor{PrincipalID: "prn_x", OrgID: "org_other", Kind: "human"}, metaFor("ws_forbid"), orgA, "Nope"); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org CreateWorkspace error = %v, want forbidden", err)
	}
	missingOrg := mustID(t, "org")
	if _, err := svc.CreateWorkspace(ctx, events.Actor{PrincipalID: "prn_x", OrgID: missingOrg, Kind: "human", Role: "owner"}, metaFor("ws_missing"), missingOrg, "Nope"); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing org CreateWorkspace error = %v, want not_found", err)
	}

	wsA, err := svc.CreateWorkspace(ctx, actorA, metaFor("ws_a"), orgA, "  Core  ")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if !strings.HasPrefix(wsA.ID, "wsp_") || wsA.OrgID != orgA || wsA.Name != "Core" {
		t.Fatalf("workspace = %+v", wsA)
	}
	requireTimestamp(t, wsA.CreatedAt, "workspace.created_at")
	requireTimestamp(t, wsA.UpdatedAt, "workspace.updated_at")

	// Empty list is non-nil.
	empty, err := svc.ListProjects(ctx, actorA, orgA, "")
	if err != nil {
		t.Fatalf("ListProjects empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListProjects = %#v, want non-nil empty slice", empty)
	}

	p1, err := svc.CreateProject(ctx, actorA, metaFor("prj_1"), orgA, wsA.ID, "  First  ", "   ")
	if err != nil {
		t.Fatalf("CreateProject p1: %v", err)
	}
	if !strings.HasPrefix(p1.ID, "prj_") || p1.OrgID != orgA || p1.WorkspaceID != wsA.ID || p1.Name != "First" || p1.Description != nil {
		t.Fatalf("project p1 = %+v", p1)
	}
	requireTimestamp(t, p1.CreatedAt, "project.created_at")
	requireTimestamp(t, p1.UpdatedAt, "project.updated_at")

	p2, err := svc.CreateProject(ctx, actorA, metaFor("prj_2"), orgA, wsA.ID, "Second", "  described  ")
	if err != nil {
		t.Fatalf("CreateProject p2: %v", err)
	}
	if p2.Description == nil || *p2.Description != "described" {
		t.Fatalf("project p2 description = %v", p2.Description)
	}

	wsA2, err := svc.CreateWorkspace(ctx, actorA, metaFor("ws_a2"), orgA, "Second WS")
	if err != nil {
		t.Fatalf("CreateWorkspace wsA2: %v", err)
	}
	p3, err := svc.CreateProject(ctx, actorA, metaFor("prj_3"), orgA, wsA2.ID, "Third", "third desc")
	if err != nil {
		t.Fatalf("CreateProject p3: %v", err)
	}

	// Cross-org fixtures.
	bootB := bootstrapFixture(t, svc, "Beta", "beta@example.com")
	orgB := bootB.Organization.ID
	actorB := actorFor(bootB.Owner, "owner")
	wsB, err := svc.CreateWorkspace(ctx, actorB, metaFor("ws_b"), orgB, "Beta WS")
	if err != nil {
		t.Fatalf("CreateWorkspace B: %v", err)
	}
	emptyB, err := svc.ListProjects(ctx, actorB, orgB, "")
	if err != nil || emptyB == nil || len(emptyB) != 0 {
		t.Fatalf("ListProjects B empty = %#v, %v", emptyB, err)
	}
	pB, err := svc.CreateProject(ctx, actorB, metaFor("prj_b"), orgB, wsB.ID, "Beta Project", "")
	if err != nil {
		t.Fatalf("CreateProject B: %v", err)
	}

	// Project creation scoping failures.
	if _, err := svc.CreateProject(ctx, actorA, metaFor("bad_ws"), orgA, wsB.ID, "Stolen", ""); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org workspace CreateProject error = %v, want not_found", err)
	}
	if _, err := svc.CreateProject(ctx, actorA, metaFor("bad_ws"), orgA, mustID(t, "wsp"), "Ghost", ""); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing workspace CreateProject error = %v, want not_found", err)
	}
	if _, err := svc.CreateProject(ctx, actorA, metaFor("forbid"), orgB, wsB.ID, "Forbidden", ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org CreateProject error = %v, want forbidden", err)
	}
	if _, err := svc.ListProjects(ctx, actorA, orgB, ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org ListProjects error = %v, want forbidden", err)
	}
	if _, err := svc.ListProjects(ctx, actorA, orgA, wsB.ID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("cross-org workspace filter error = %v, want not_found", err)
	}

	// Listing: ordered by created_at ASC, id ASC; no cross-org rows.
	allA, err := svc.ListProjects(ctx, actorA, orgA, "")
	if err != nil {
		t.Fatalf("ListProjects A: %v", err)
	}
	if len(allA) != 3 {
		t.Fatalf("ListProjects A len = %d, want 3", len(allA))
	}
	expectedOrder := requireRows(t, s,
		`SELECT record::id(id) AS id FROM project WHERE org_id = $org ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org": orgA})
	wantIDs := []string{p1.ID, p2.ID, p3.ID}
	// Compare against both DB order and the known fixture set.
	seen := map[string]bool{}
	for i, row := range expectedOrder {
		seen[stringValue(row["id"])] = true
		if allA[i].ID != stringValue(row["id"]) {
			t.Fatalf("ListProjects order[%d] = %s, DB order = %v", i, allA[i].ID, row["id"])
		}
	}
	for _, id := range wantIDs {
		if !seen[id] {
			t.Fatalf("ListProjects A missing project %s", id)
		}
	}
	for _, p := range allA {
		if p.OrgID != orgA || p.ID == pB.ID {
			t.Fatalf("ListProjects A leaked row: %+v", p)
		}
		requireTimestamp(t, p.CreatedAt, "listed.created_at")
		requireTimestamp(t, p.UpdatedAt, "listed.updated_at")
	}

	wsAFiltered, err := svc.ListProjects(ctx, actorA, orgA, wsA.ID)
	if err != nil {
		t.Fatalf("ListProjects filtered: %v", err)
	}
	if len(wsAFiltered) != 2 {
		t.Fatalf("workspace filtered len = %d, want 2", len(wsAFiltered))
	}
	for _, p := range wsAFiltered {
		if p.WorkspaceID != wsA.ID || p.OrgID != orgA {
			t.Fatalf("workspace filtered row = %+v", p)
		}
	}
	wsAFiltered2, err := svc.ListProjects(ctx, actorA, orgA, wsA2.ID)
	if err != nil || len(wsAFiltered2) != 1 || wsAFiltered2[0].ID != p3.ID {
		t.Fatalf("wsA2 filtered = %#v, %v", wsAFiltered2, err)
	}
	listB, err := svc.ListProjects(ctx, actorB, orgB, "")
	if err != nil || len(listB) != 1 || listB[0].ID != pB.ID {
		t.Fatalf("ListProjects B = %#v, %v", listB, err)
	}

	// Chains: workspace chain (1 event), each project chain (1 event).
	for _, chainID := range []string{"workspace:" + wsA.ID, "workspace:" + wsA2.ID, "project:" + p1.ID, "project:" + p2.ID, "project:" + p3.ID, "org:" + orgA} {
		if err := events.VerifyChain(ctx, s, chainID); err != nil {
			t.Fatalf("VerifyChain(%s): %v", chainID, err)
		}
	}
	// Org A outbox: bootstrap + 2 workspaces + 3 projects = 6 contiguous rows.
	outboxRows := requireRows(t, s,
		`SELECT sequence, event_type, entity_id FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": orgA})
	if len(outboxRows) != 6 {
		t.Fatalf("org A outbox rows = %d, want 6", len(outboxRows))
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox row %d seq = %v, want %d", i, row["sequence"], i+1)
		}
	}

	// Audit actions and resource IDs.
	auditRows := requireRows(t, s,
		`SELECT action, resource_type, resource_id, outcome FROM audit_event WHERE org_id = $org;`,
		map[string]any{"org": orgA})
	if len(auditRows) != 6 {
		t.Fatalf("org A audit rows = %d, want 6", len(auditRows))
	}
	byAction := map[string][]string{}
	for _, row := range auditRows {
		if row["outcome"] != "success" {
			t.Fatalf("audit outcome = %v, want success", row["outcome"])
		}
		byAction[stringValue(row["action"])] = append(byAction[stringValue(row["action"])], stringValue(row["resource_id"]))
	}
	if len(byAction["organization.bootstrap"]) != 1 || len(byAction["workspace.create"]) != 2 || len(byAction["project.create"]) != 3 {
		t.Fatalf("unexpected audit actions: %#v", byAction)
	}
	for _, row := range auditRows {
		if row["action"] == "project.create" && row["resource_type"] != "project" {
			t.Fatalf("project audit resource_type = %v", row["resource_type"])
		}
		if row["action"] == "workspace.create" && row["resource_type"] != "workspace" {
			t.Fatalf("workspace audit resource_type = %v", row["resource_type"])
		}
	}
}

func TestCreateHumanAndAgentPrincipals(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Principals", "owner@example.com")
	orgID := boot.Organization.ID
	actor := actorFor(boot.Owner, "owner")

	human, err := svc.CreateHumanPrincipal(ctx, actor, metaFor("human_1"), orgID, "  Grace Hopper  ", "  ", "")
	if err != nil {
		t.Fatalf("CreateHumanPrincipal: %v", err)
	}
	if human.Kind != "human" || human.Status != "active" || human.Role != "member" ||
		human.DisplayName != "Grace Hopper" || human.Email != nil || human.OrgID != orgID {
		t.Fatalf("human = %+v", human)
	}
	requireTimestamp(t, human.CreatedAt, "human.created_at")
	requireTimestamp(t, human.UpdatedAt, "human.updated_at")

	human2, err := svc.CreateHumanPrincipal(ctx, actor, metaFor("human_2"), orgID, "Alan Turing", "  alan@example.com ", "  admin  ")
	if err != nil {
		t.Fatalf("CreateHumanPrincipal 2: %v", err)
	}
	if human2.Role != "admin" || human2.Email == nil || *human2.Email != "alan@example.com" {
		t.Fatalf("human2 = %+v", human2)
	}

	params := agentmeta.AgentParameters{
		Provider:        "  anthropic  ",
		Model:           "  claude-sonnet  ",
		ModelVersion:    "  v4  ",
		ReasoningMode:   "  extended  ",
		ReasoningEffort: "  high  ",
		Harness:         "  claude-code  ",
		HarnessVersion:  "  1.2  ",
		ClientVersion:   "  0.9  ",
		ExecutionMode:   "  AUTO  ",
		Metadata: map[string]string{
			"zeta":        "1",
			"team":        "core",
			"secret_note": "super-secret-value",
			"alpha":       "2",
		},
	}
	agent, profile, err := svc.CreateAgentPrincipal(ctx, actor, metaFor("agent_1"), orgID, "  Scout  ", "", params)
	if err != nil {
		t.Fatalf("CreateAgentPrincipal: %v", err)
	}
	if agent.Kind != "agent" || agent.Status != "active" || agent.Role != "agent" ||
		agent.DisplayName != "Scout" || agent.Email != nil || agent.OrgID != orgID {
		t.Fatalf("agent = %+v", agent)
	}
	requireTimestamp(t, agent.CreatedAt, "agent.created_at")
	requireTimestamp(t, agent.UpdatedAt, "agent.updated_at")

	if profile.PrincipalID != agent.ID || profile.OrgID != orgID || profile.Provider != "anthropic" ||
		profile.Model != "claude-sonnet" || profile.ModelVersion == nil || *profile.ModelVersion != "v4" ||
		profile.ReasoningMode == nil || *profile.ReasoningMode != "extended" ||
		profile.ReasoningEffort == nil || *profile.ReasoningEffort != "high" ||
		profile.Harness == nil || *profile.Harness != "claude-code" ||
		profile.HarnessVersion == nil || *profile.HarnessVersion != "1.2" ||
		profile.ClientVersion == nil || *profile.ClientVersion != "0.9" ||
		profile.ExecutionMode == nil || *profile.ExecutionMode != "auto" {
		t.Fatalf("agent profile = %+v", profile)
	}
	if profile.ParametersJSON == nil {
		t.Fatalf("profile ParametersJSON is nil")
	}
	wantParamsJSON := `{"alpha":"2","secret_note":"super-secret-value","team":"core","zeta":"1"}`
	if *profile.ParametersJSON != wantParamsJSON {
		t.Fatalf("ParametersJSON = %s, want %s", *profile.ParametersJSON, wantParamsJSON)
	}
	requireTimestamp(t, profile.CreatedAt, "profile.created_at")
	requireTimestamp(t, profile.UpdatedAt, "profile.updated_at")

	// Minimal agent parameters: optional fields NONE -> nil, mode unknown.
	minimal, minProfile, err := svc.CreateAgentPrincipal(ctx, actor, metaFor("agent_2"), orgID, "Minimal", "  worker  ",
		agentmeta.AgentParameters{Provider: "openai", Model: "gpt-x"})
	if err != nil {
		t.Fatalf("CreateAgentPrincipal minimal: %v", err)
	}
	if minimal.Role != "worker" {
		t.Fatalf("minimal role = %q, want worker", minimal.Role)
	}
	if minProfile.ModelVersion != nil || minProfile.ReasoningMode != nil || minProfile.ReasoningEffort != nil ||
		minProfile.Harness != nil || minProfile.HarnessVersion != nil || minProfile.ClientVersion != nil ||
		minProfile.ParametersJSON != nil {
		t.Fatalf("minimal profile optional fields not nil: %+v", minProfile)
	}
	if minProfile.ExecutionMode == nil || *minProfile.ExecutionMode != "unknown" {
		t.Fatalf("minimal execution_mode = %v, want unknown", minProfile.ExecutionMode)
	}

	// Invalid params and invalid display names return invalid_argument and write nothing.
	countsBefore := map[string]int{}
	for _, table := range []string{"principal", "agent_profile", "audit_event", "outbox_event"} {
		countsBefore[table] = countRows(t, s, table)
	}
	if _, _, err := svc.CreateAgentPrincipal(ctx, actor, metaFor("agent_bad"), orgID, "Bad Agent", "", agentmeta.AgentParameters{Model: "m"}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("invalid agent params error = %v, want invalid_argument", err)
	}
	if _, _, err := svc.CreateAgentPrincipal(ctx, actor, metaFor("agent_bad"), orgID, "  ", "", agentmeta.AgentParameters{Provider: "p", Model: "m"}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank agent display name error = %v, want invalid_argument", err)
	}
	if _, err := svc.CreateHumanPrincipal(ctx, actor, metaFor("human_bad"), orgID, "Bad\nHuman", "", ""); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("control human display name error = %v, want invalid_argument", err)
	}
	if _, err := svc.CreateHumanPrincipal(ctx, events.Actor{PrincipalID: "prn_x", OrgID: "org_other", Kind: "human"}, metaFor("human_bad"), orgID, "Nope", "", ""); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org CreateHumanPrincipal error = %v, want forbidden", err)
	}
	missingOrg := mustID(t, "org")
	if _, _, err := svc.CreateAgentPrincipal(ctx, events.Actor{PrincipalID: "prn_x", OrgID: missingOrg, Kind: "human", Role: "owner"}, metaFor("agent_bad"), missingOrg, "Nope", "", agentmeta.AgentParameters{Provider: "p", Model: "m"}); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing org CreateAgentPrincipal error = %v, want not_found", err)
	}
	for table, before := range countsBefore {
		if after := countRows(t, s, table); after != before {
			t.Fatalf("%s rows changed after invalid calls: before=%d after=%d", table, before, after)
		}
	}

	if err := events.VerifyChain(ctx, s, "org:"+orgID); err != nil {
		t.Fatalf("VerifyChain(org): %v", err)
	}
	// Outbox rows contiguous, and agent metadata (including arbitrary declared
	// metadata) is not copied into audit/outbox payloads.
	outboxRows := requireRows(t, s, `SELECT sequence, payload_json FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`, map[string]any{"org": orgID})
	if len(outboxRows) != 5 { // bootstrap + 2 humans + 2 agents
		t.Fatalf("outbox rows = %d, want 5", len(outboxRows))
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox seq[%d] = %v", i, row["sequence"])
		}
	}
	assertNoSecretsInAuditAndOutbox(t, s, orgID, "super-secret-value")

	agentAudit := requireRows(t, s,
		`SELECT metadata_json FROM audit_event WHERE org_id = $org AND action = 'agent.create';`,
		map[string]any{"org": orgID})
	if len(agentAudit) != 2 {
		t.Fatalf("agent.create audit rows = %d, want 2", len(agentAudit))
	}
	foundProvider := false
	for _, row := range agentAudit {
		meta := stringValue(row["metadata_json"])
		if strings.Contains(meta, `"provider":"anthropic"`) && strings.Contains(meta, `"execution_mode":"auto"`) && strings.Contains(meta, agent.ID) {
			foundProvider = true
		}
	}
	if !foundProvider {
		t.Fatalf("agent.create audit metadata missing provider/model ids: %#v", agentAudit)
	}
}

func TestTokensAuthenticateRevokeAndExpiry(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	bootA := bootstrapFixture(t, svc, "Tokens Org", "owner@example.com")
	orgA := bootA.Organization.ID
	actorA := actorFor(bootA.Owner, "owner")

	bootB := bootstrapFixture(t, svc, "Other Org", "other@example.com")
	orgB := bootB.Organization.ID
	actorB := actorFor(bootB.Owner, "owner")

	agent, profile, err := svc.CreateAgentPrincipal(ctx, actorA, metaFor("agent"), orgA, "Agent", "", agentmeta.AgentParameters{
		Provider:      "anthropic",
		Model:         "claude",
		ExecutionMode: "auto",
		Metadata:      map[string]string{"team": "core"},
	})
	if err != nil {
		t.Fatalf("CreateAgentPrincipal: %v", err)
	}

	issued, err := svc.IssueToken(ctx, actorA, metaFor("tok_owner"), orgA, bootA.Owner.ID, "  CI  ", nil)
	if err != nil {
		t.Fatalf("IssueToken owner: %v", err)
	}
	if !strings.HasPrefix(issued.Token.ID, "tok_") || issued.Token.Label != "CI" ||
		issued.Token.OrgID != orgA || issued.Token.PrincipalID != bootA.Owner.ID ||
		issued.Token.Status != "active" || issued.Token.TokenHint == "" ||
		issued.Token.ExpiresAt != nil || issued.Token.LastUsedAt != nil || issued.Token.RevokedAt != nil {
		t.Fatalf("issued owner token = %+v", issued)
	}
	if !auth.ValidTokenShape(issued.Plain) || !strings.HasPrefix(issued.Plain, auth.TokenPrefix) {
		t.Fatalf("issued plain token invalid: %q", issued.Plain)
	}
	requireTimestamp(t, issued.Token.CreatedAt, "issued_token.created_at")
	ownerHash := auth.HashToken(issued.Plain)

	authOwner, err := svc.AuthenticateToken(ctx, issued.Plain)
	if err != nil {
		t.Fatalf("AuthenticateToken owner: %v", err)
	}
	if authOwner.Principal.ID != bootA.Owner.ID || authOwner.Principal.Kind != "human" || authOwner.AgentProfile != nil ||
		authOwner.Token.ID != issued.Token.ID || authOwner.Token.LastUsedAt != nil {
		t.Fatalf("authenticated owner = %+v", authOwner)
	}

	future := time.Now().Add(time.Hour)
	agentIssued, err := svc.IssueToken(ctx, actorA, metaFor("tok_agent"), orgA, agent.ID, "agent-run", &future)
	if err != nil {
		t.Fatalf("IssueToken agent: %v", err)
	}
	if agentIssued.Token.ExpiresAt == nil {
		t.Fatalf("agent token ExpiresAt is nil")
	}
	parsedExpiry := requireOptionalTimestamp(t, agentIssued.Token.ExpiresAt, "agent_token.expires_at")
	delta := parsedExpiry.Sub(future)
	if delta < -time.Millisecond || delta > time.Millisecond {
		t.Fatalf("stored expiry %s differs from %s too much", parsedExpiry, future)
	}
	agentHash := auth.HashToken(agentIssued.Plain)

	authAgent, err := svc.AuthenticateToken(ctx, agentIssued.Plain)
	if err != nil {
		t.Fatalf("AuthenticateToken agent: %v", err)
	}
	if authAgent.Principal.ID != agent.ID || authAgent.Principal.Kind != "agent" {
		t.Fatalf("authenticated agent principal = %+v", authAgent.Principal)
	}
	if authAgent.AgentProfile == nil {
		t.Fatalf("agent profile is nil after agent authentication")
	}
	if authAgent.AgentProfile.ID != profile.ID || authAgent.AgentProfile.Provider != "anthropic" ||
		authAgent.AgentProfile.Model != "claude" || authAgent.AgentProfile.ExecutionMode == nil ||
		*authAgent.AgentProfile.ExecutionMode != "auto" || authAgent.AgentProfile.ParametersJSON == nil {
		t.Fatalf("authenticated agent profile = %+v", authAgent.AgentProfile)
	}
	// last_used_at still nil in DB for both tokens.
	for _, tokenID := range []string{issued.Token.ID, agentIssued.Token.ID} {
		rows := requireRows(t, s, `SELECT last_used_at FROM api_token WHERE record::id(id) = $id;`, map[string]any{"id": tokenID})
		if len(rows) != 1 || rows[0]["last_used_at"] != nil {
			t.Fatalf("last_used_at updated for token %s: %#v", tokenID, rows)
		}
	}

	// Expired token fails authentication with the generic error.
	past := time.Now().Add(-time.Minute)
	expiredIssued, err := svc.IssueToken(ctx, actorA, metaFor("tok_expired"), orgA, bootA.Owner.ID, "expired", &past)
	if err != nil {
		t.Fatalf("IssueToken expired: %v", err)
	}
	expiredHash := auth.HashToken(expiredIssued.Plain)
	if _, err := svc.AuthenticateToken(ctx, expiredIssued.Plain); !isUnauthenticated(err) {
		t.Fatalf("expired token error = %v, want unauthenticated", err)
	}
	if expiredIssued.Token.ExpiresAt == nil {
		t.Fatalf("expired token metadata ExpiresAt is nil")
	}

	// Malformed and unknown tokens all return the same generic error.
	unknownPlain, _, _, err := auth.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	badTokens := []string{"", "not-a-token", "corvo_short", auth.TokenPrefix + "!!!!", unknownPlain, strings.Repeat("x", 100)}
	for _, tok := range badTokens {
		if _, err := svc.AuthenticateToken(ctx, tok); !isUnauthenticated(err) {
			t.Fatalf("AuthenticateToken(%q) error = %v, want unauthenticated", tok, err)
		}
	}

	// IssueToken validation and scoping.
	beforeIssueFail := countRows(t, s, "api_token")
	if _, err := svc.IssueToken(ctx, actorA, metaFor("tok_bad"), orgA, bootA.Owner.ID, "  ", nil); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank label error = %v, want invalid_argument", err)
	}
	if _, err := svc.IssueToken(ctx, actorA, metaFor("tok_bad"), orgA, "  ", "label", nil); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("blank principal id error = %v, want invalid_argument", err)
	}
	if _, err := svc.IssueToken(ctx, actorB, metaFor("tok_bad"), orgA, bootA.Owner.ID, "label", nil); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org actor IssueToken error = %v, want forbidden", err)
	}
	if _, err := svc.IssueToken(ctx, actorA, metaFor("tok_bad"), orgA, bootB.Owner.ID, "label", nil); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("other-org principal IssueToken error = %v, want not_found", err)
	}
	inactive, err := svc.CreateHumanPrincipal(ctx, actorA, metaFor("inactive"), orgA, "Inactive", "", "")
	if err != nil {
		t.Fatalf("CreateHumanPrincipal inactive: %v", err)
	}
	if err := s.Exec(ctx, `UPDATE principal SET status = 'suspended' WHERE record::id(id) = $id;`, map[string]any{"id": inactive.ID}); err != nil {
		t.Fatalf("suspend principal: %v", err)
	}
	if _, err := svc.IssueToken(ctx, actorA, metaFor("tok_bad"), orgA, inactive.ID, "label", nil); err == nil || !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("inactive principal IssueToken error = %v, want invalid_argument", err)
	}
	if after := countRows(t, s, "api_token"); after != beforeIssueFail {
		t.Fatalf("api_token rows changed after failed issues: before=%d after=%d", beforeIssueFail, after)
	}
	if _, err := svc.IssueToken(ctx, events.Actor{PrincipalID: "prn_x", OrgID: "org_other", Kind: "human"}, metaFor("tok_bad"), orgA, bootA.Owner.ID, "label", nil); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org IssueToken error = %v, want forbidden", err)
	}

	// RevokeToken idempotent behaviour and scoping.
	if err := svc.RevokeToken(ctx, actorB, metaFor("revoke_forbid"), orgA, issued.Token.ID); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("cross-org RevokeToken error = %v, want forbidden", err)
	}
	if err := svc.RevokeToken(ctx, actorA, metaFor("revoke_missing"), orgA, mustID(t, "tok")); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("missing token RevokeToken error = %v, want not_found", err)
	}
	otherOrgToken, err := svc.IssueToken(ctx, actorB, metaFor("tok_b"), orgB, bootB.Owner.ID, "other", nil)
	if err != nil {
		t.Fatalf("IssueToken orgB: %v", err)
	}
	otherOrgHash := auth.HashToken(otherOrgToken.Plain)
	if err := svc.RevokeToken(ctx, actorA, metaFor("revoke_scope"), orgA, otherOrgToken.Token.ID); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("other-org token RevokeToken error = %v, want not_found", err)
	}

	auditBeforeRevoke := countRows(t, s, "audit_event")
	outboxBeforeRevoke := countRows(t, s, "outbox_event")
	if err := svc.RevokeToken(ctx, actorA, metaFor("revoke_owner"), orgA, issued.Token.ID); err != nil {
		t.Fatalf("RevokeToken owner: %v", err)
	}
	if _, err := svc.AuthenticateToken(ctx, issued.Plain); !isUnauthenticated(err) {
		t.Fatalf("revoked token AuthenticateToken error = %v, want unauthenticated", err)
	}
	revokedRows := requireRows(t, s, `SELECT status, revoked_at FROM api_token WHERE record::id(id) = $id;`,
		map[string]any{"id": issued.Token.ID})
	if len(revokedRows) != 1 || revokedRows[0]["status"] != "revoked" || revokedRows[0]["revoked_at"] == nil {
		t.Fatalf("revoked token row = %#v", revokedRows)
	}
	if auditAfter := countRows(t, s, "audit_event"); auditAfter != auditBeforeRevoke+1 {
		t.Fatalf("audit rows after revoke = %d, want %d", auditAfter, auditBeforeRevoke+1)
	}
	if outboxAfter := countRows(t, s, "outbox_event"); outboxAfter != outboxBeforeRevoke+1 {
		t.Fatalf("outbox rows after revoke = %d, want %d", outboxAfter, outboxBeforeRevoke+1)
	}

	// Idempotent second revoke writes no additional event.
	auditBeforeSecond := countRows(t, s, "audit_event")
	outboxBeforeSecond := countRows(t, s, "outbox_event")
	if err := svc.RevokeToken(ctx, actorA, metaFor("revoke_owner_again"), orgA, issued.Token.ID); err != nil {
		t.Fatalf("second RevokeToken = %v, want nil", err)
	}
	if countRows(t, s, "audit_event") != auditBeforeSecond || countRows(t, s, "outbox_event") != outboxBeforeSecond {
		t.Fatalf("idempotent revoke wrote extra audit/outbox rows")
	}

	if err := events.VerifyChain(ctx, s, "org:"+orgA); err != nil {
		t.Fatalf("VerifyChain(orgA): %v", err)
	}
	if err := events.VerifyChain(ctx, s, "org:"+orgB); err != nil {
		t.Fatalf("VerifyChain(orgB): %v", err)
	}

	// No plaintext token or token hash appears in audit metadata or outbox payloads.
	assertNoSecretsInAuditAndOutbox(t, s, orgA,
		issued.Plain, ownerHash, agentIssued.Plain, agentHash, expiredIssued.Plain, expiredHash, otherOrgToken.Plain, otherOrgHash)
	assertNoSecretsInAuditAndOutbox(t, s, orgB, otherOrgToken.Plain, otherOrgHash)

	// Token audit/outbox metadata includes token ID/hint/principal but no secret.
	issueAudits := requireRows(t, s,
		`SELECT metadata_json FROM audit_event WHERE org_id = $org AND action = 'token.issue';`,
		map[string]any{"org": orgA})
	if len(issueAudits) != 3 {
		t.Fatalf("token.issue audit rows = %d, want 3", len(issueAudits))
	}
	found := false
	for _, row := range issueAudits {
		var meta map[string]any
		if err := json.Unmarshal([]byte(stringValue(row["metadata_json"])), &meta); err != nil {
			t.Fatalf("decode audit metadata: %v", err)
		}
		if meta["token_id"] == agentIssued.Token.ID {
			found = true
			if meta["token_hint"] != agentIssued.Token.TokenHint || meta["principal_id"] != agent.ID {
				t.Fatalf("token issue metadata = %#v", meta)
			}
			if _, hasHash := meta["token_hash"]; hasHash {
				t.Fatalf("token issue metadata contains token_hash: %#v", meta)
			}
		}
	}
	if !found {
		t.Fatalf("token.issue audit metadata missing issued token id")
	}

	// Outbox sequences for orgA: bootstrap, agent, token issues (3), human, token revoke.
	// Verify contiguity and revoked payload.
	outboxRows := requireRows(t, s,
		`SELECT sequence, event_type, entity_type, entity_id, payload_json FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": orgA})
	if len(outboxRows) == 0 {
		t.Fatalf("no outbox rows for orgA")
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("orgA outbox seq[%d] = %v, want %d", i, row["sequence"], i+1)
		}
	}
	revokedOutbox := false
	for _, row := range outboxRows {
		if row["event_type"] == "token.revoked" && row["entity_id"] == issued.Token.ID {
			revokedOutbox = true
			payload := stringValue(row["payload_json"])
			if !strings.Contains(payload, issued.Token.ID) {
				t.Fatalf("token.revoked payload missing token id: %s", payload)
			}
		}
	}
	if !revokedOutbox {
		t.Fatalf("token.revoked outbox event missing")
	}
}

func TestConcurrentIssueTokenAndProjectCreateRetry(t *testing.T) {
	svc, s := newTestService(t, 8)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Concurrent", "owner@example.com")
	orgID := boot.Organization.ID
	actor := actorFor(boot.Owner, "owner")

	ws, err := svc.CreateWorkspace(ctx, actor, metaFor("ws"), orgID, "Main")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	const workers = 5
	issued := make([]IssuedToken, workers)
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			tok, err := svc.IssueToken(ctx, actor, metaFor(fmt.Sprintf("tok_%d", idx)), orgID, boot.Owner.ID, fmt.Sprintf("label-%d", idx), nil)
			if err != nil {
				errCh <- fmt.Errorf("issue token %d: %w", idx, err)
				return
			}
			issued[idx] = tok
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	seenTokens := map[string]bool{}
	for i, tok := range issued {
		if tok.Plain == "" || tok.Token.ID == "" {
			t.Fatalf("token %d empty: %+v", i, tok)
		}
		if seenTokens[tok.Plain] || seenTokens[tok.Token.ID] {
			t.Fatalf("duplicate token issued at %d", i)
		}
		seenTokens[tok.Plain] = true
		seenTokens[tok.Token.ID] = true
		authRes, err := svc.AuthenticateToken(ctx, tok.Plain)
		if err != nil {
			t.Fatalf("authenticate token %d: %v", i, err)
		}
		if authRes.Token.ID != tok.Token.ID || authRes.Principal.ID != boot.Owner.ID {
			t.Fatalf("authenticated token %d = %+v", i, authRes)
		}
	}
	if got := countRows(t, s, "api_token"); got != workers+1 {
		t.Fatalf("api_token rows = %d, want %d", got, workers+1)
	}
	if err := events.VerifyChain(ctx, s, "org:"+orgID); err != nil {
		t.Fatalf("VerifyChain org after concurrent token issue: %v", err)
	}
	// bootstrap + 5 token issues = 6 events on the org chain.
	orgAudit := requireRows(t, s,
		`SELECT chain_seq FROM audit_event WHERE chain_id = $c ORDER BY chain_seq ASC;`,
		map[string]any{"c": "org:" + orgID})
	if len(orgAudit) != workers+1 {
		t.Fatalf("org audit rows = %d, want %d", len(orgAudit), workers+1)
	}
	for i, row := range orgAudit {
		if seq, _ := intValue(row["chain_seq"]); seq != i+1 {
			t.Fatalf("org chain_seq[%d] = %v, want %d", i, row["chain_seq"], i+1)
		}
	}

	projects := make([]Project, workers)
	wg = sync.WaitGroup{}
	errCh = make(chan error, workers)
	start = make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			p, err := svc.CreateProject(ctx, actor, metaFor(fmt.Sprintf("prj_%d", idx)), orgID, ws.ID, fmt.Sprintf("Project %d", idx), "")
			if err != nil {
				errCh <- fmt.Errorf("create project %d: %w", idx, err)
				return
			}
			projects[idx] = p
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	seenProjects := map[string]bool{}
	for i, p := range projects {
		if p.ID == "" || seenProjects[p.ID] {
			t.Fatalf("project %d invalid or duplicate: %+v", i, p)
		}
		seenProjects[p.ID] = true
		if err := events.VerifyChain(ctx, s, "project:"+p.ID); err != nil {
			t.Fatalf("VerifyChain project %d: %v", i, err)
		}
	}
	listed, err := svc.ListProjects(ctx, actor, orgID, ws.ID)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(listed) != workers {
		t.Fatalf("listed projects = %d, want %d", len(listed), workers)
	}

	if err := events.VerifyChain(ctx, s, "workspace:"+ws.ID); err != nil {
		t.Fatalf("VerifyChain workspace: %v", err)
	}
	if err := events.VerifyChain(ctx, s, "org:"+orgID); err != nil {
		t.Fatalf("VerifyChain org final: %v", err)
	}
	outboxRows := requireRows(t, s,
		`SELECT sequence FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": orgID})
	// bootstrap + workspace + 5 tokens + 5 projects = 12.
	if len(outboxRows) != 2*workers+2 {
		t.Fatalf("outbox rows = %d, want %d", len(outboxRows), 2*workers+2)
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox seq[%d] = %v, want %d", i, row["sequence"], i+1)
		}
	}
}

func TestFailedMutationsLeaveNoPartialRows(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	boot := bootstrapFixture(t, svc, "Rollback", "owner@example.com")
	orgID := boot.Organization.ID
	actor := actorFor(boot.Owner, "owner")

	ws, err := svc.CreateWorkspace(ctx, actor, metaFor("ws"), orgID, "Base")
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	baseline := map[string]int{}
	for _, table := range []string{"workspace", "project", "principal", "agent_profile", "api_token", "audit_event", "outbox_event"} {
		baseline[table] = countRows(t, s, table)
	}
	assertBaseline := func(label string) {
		t.Helper()
		for table, want := range baseline {
			if got := countRows(t, s, table); got != want {
				t.Fatalf("%s: %s rows = %d, want %d", label, table, got, want)
			}
		}
	}

	// Missing request_id makes RecordTx fail after the domain insert; the whole
	// transaction must roll back.
	if _, err := svc.CreateWorkspace(ctx, actor, events.Meta{}, orgID, "Should Rollback"); err == nil {
		t.Fatalf("CreateWorkspace without request id: expected error")
	}
	assertBaseline("workspace rollback")

	if _, err := svc.CreateProject(ctx, actor, events.Meta{}, orgID, ws.ID, "Should Rollback", ""); err == nil {
		t.Fatalf("CreateProject without request id: expected error")
	}
	assertBaseline("project rollback")

	if _, _, err := svc.CreateAgentPrincipal(ctx, actor, events.Meta{}, orgID, "Rollback Agent", "", agentmeta.AgentParameters{Provider: "p", Model: "m"}); err == nil {
		t.Fatalf("CreateAgentPrincipal without request id: expected error")
	}
	assertBaseline("agent rollback")

	if _, err := svc.IssueToken(ctx, actor, events.Meta{}, orgID, boot.Owner.ID, "rollback", nil); err == nil {
		t.Fatalf("IssueToken without request id: expected error")
	}
	assertBaseline("token rollback")

	if err := svc.RevokeToken(ctx, actor, events.Meta{}, orgID, boot.Token.Token.ID); err == nil {
		t.Fatalf("RevokeToken without request id: expected error")
	}
	assertBaseline("revoke rollback")
	tokenRows := requireRows(t, s, `SELECT status FROM api_token WHERE record::id(id) = $id;`, map[string]any{"id": boot.Token.Token.ID})
	if len(tokenRows) != 1 || tokenRows[0]["status"] != "active" {
		t.Fatalf("token status after rolled-back revoke = %#v, want active", tokenRows)
	}

	// Domain validation and scoping failures.
	if _, err := svc.CreateProject(ctx, actor, metaFor("bad_ws"), orgID, mustID(t, "wsp"), "Missing WS", ""); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("CreateProject missing workspace error = %v, want not_found", err)
	}
	assertBaseline("missing workspace")

	if _, err := svc.CreateProject(ctx, actor, metaFor("bad_name"), orgID, ws.ID, "  ", ""); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("CreateProject blank name error = %v, want invalid_argument", err)
	}
	assertBaseline("blank project name")

	if _, err := svc.CreateHumanPrincipal(ctx, actor, metaFor("bad"), orgID, "  ", "", ""); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("CreateHumanPrincipal blank display name error = %v, want invalid_argument", err)
	}
	assertBaseline("blank human display name")

	if _, _, err := svc.CreateAgentPrincipal(ctx, actor, metaFor("bad"), orgID, "Bad", "", agentmeta.AgentParameters{Provider: "p", Model: "m", ExecutionMode: "invalid\x00mode"}); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("CreateAgentPrincipal control execution mode error = %v, want invalid_argument", err)
	}
	assertBaseline("invalid agent parameters")

	if _, err := svc.IssueToken(ctx, actor, metaFor("bad"), orgID, mustID(t, "prn"), "label", nil); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("IssueToken unknown principal error = %v, want not_found", err)
	}
	assertBaseline("unknown principal")

	if err := svc.RevokeToken(ctx, actor, metaFor("bad"), orgID, mustID(t, "tok")); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("RevokeToken unknown token error = %v, want not_found", err)
	}
	assertBaseline("unknown token")

	if err := events.VerifyChain(ctx, s, "org:"+orgID); err != nil {
		t.Fatalf("VerifyChain org after failed mutations: %v", err)
	}
	if err := events.VerifyChain(ctx, s, "workspace:"+ws.ID); err != nil {
		t.Fatalf("VerifyChain workspace after failed mutations: %v", err)
	}
}

func isUnauthenticated(err error) bool {
	if !apperr.IsCode(err, apperr.CodeUnauthenticated) {
		return false
	}
	return err.Error() == "unauthenticated: "+invalidTokenMessage
}
