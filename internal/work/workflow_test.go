package work

import (
	"encoding/json"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func intPtr(v int) *int { return &v }

func TestWorkflowCreateUpdateAndVersioning(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	if _, err := f.svc.GetWorkflow(ctx, f.human, f.orgID, f.projectID); err == nil {
		t.Fatalf("GetWorkflow before create succeeded")
	} else {
		requireAppCode(t, err, apperr.CodeNotFound)
	}

	defV1 := WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo"},
			{Name: "doing", WIPLimit: intPtr(2)},
			{Name: "done"},
		},
		Transitions: []TransitionDef{
			{From: "todo", To: "doing"},
			{From: "doing", To: "done"},
		},
	}
	wf, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("wf_create"), f.orgID, f.wsID, f.projectID, "Standard", defV1)
	if err != nil {
		t.Fatalf("CreateOrUpdateWorkflow create: %v", err)
	}
	if !id.Valid(id.PrefixWorkflow, wf.ID) {
		t.Fatalf("workflow ID = %q, want valid wfl id", wf.ID)
	}
	if wf.OrgID != f.orgID || wf.WorkspaceID != f.wsID || wf.ProjectID != f.projectID {
		t.Fatalf("workflow scope mismatch: %+v", wf)
	}
	if wf.Name != "Standard" || wf.Version != 1 {
		t.Fatalf("workflow name/version = %q/%d, want Standard/1", wf.Name, wf.Version)
	}
	if wf.Definition.InitialState != "todo" || len(wf.Definition.States) != 3 || len(wf.Definition.Transitions) != 2 {
		t.Fatalf("workflow definition mismatch: %+v", wf.Definition)
	}
	if wf.Definition.States[1].WIPLimit == nil || *wf.Definition.States[1].WIPLimit != 2 {
		t.Fatalf("workflow WIP limit mismatch: %+v", wf.Definition.States[1])
	}
	requireTimestamp(t, wf.CreatedAt, "workflow created_at")
	requireTimestamp(t, wf.UpdatedAt, "workflow updated_at")

	got, err := f.svc.GetWorkflow(ctx, f.agent, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}
	if got.ID != wf.ID || got.Version != 1 || got.Name != "Standard" || len(got.Definition.States) != 3 {
		t.Fatalf("GetWorkflow mismatch: %+v", got)
	}

	if n := countRows(t, f.s, "workflow", "org_id = $org_id AND project_id = $project_id", map[string]any{"org_id": f.orgID, "project_id": f.projectID}); n != 1 {
		t.Fatalf("workflow rows = %d, want 1", n)
	}
	versionRows := requireRows(t, f.s, `SELECT workflow_id, org_id, project_id, version, definition_json, created_by, type::string(created_at) AS created_at FROM workflow_version WHERE workflow_id = $workflow_id ORDER BY version ASC;`, map[string]any{"workflow_id": wf.ID})
	if len(versionRows) != 1 {
		t.Fatalf("workflow_version rows = %d, want 1", len(versionRows))
	}
	if v, _ := intValue(versionRows[0]["version"]); v != 1 || versionRows[0]["created_by"] != f.human.PrincipalID || versionRows[0]["workflow_id"] != wf.ID {
		t.Fatalf("workflow_version v1 mismatch: %#v", versionRows[0])
	}
	var storedV1 WorkflowDefinition
	if err := json.Unmarshal([]byte(stringValue(versionRows[0]["definition_json"])), &storedV1); err != nil {
		t.Fatalf("decode stored definition: %v", err)
	}
	if storedV1.InitialState != "todo" || len(storedV1.States) != 3 {
		t.Fatalf("stored v1 definition mismatch: %+v", storedV1)
	}

	if n := countRows(t, f.s, "audit_event", "action = 'workflow.upsert' AND resource_id = $id", map[string]any{"id": wf.ID}); n != 1 {
		t.Fatalf("audit workflow.upsert rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'workflow.upsert' AND entity_id = $id", map[string]any{"id": wf.ID}); n != 1 {
		t.Fatalf("outbox workflow.upsert rows = %d, want 1", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}

	defV2 := WorkflowDefinition{
		InitialState: "todo",
		States: []StateDef{
			{Name: "todo"},
			{Name: "doing", WIPLimit: intPtr(1)},
			{Name: "review"},
			{Name: "done"},
		},
		Transitions: []TransitionDef{
			{From: "todo", To: "doing"},
			{From: "doing", To: "review"},
			{From: "review", To: "doing"},
			{From: "review", To: "done"},
		},
	}
	wf2, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("wf_update"), f.orgID, "", f.projectID, "Updated", defV2)
	if err != nil {
		t.Fatalf("CreateOrUpdateWorkflow update: %v", err)
	}
	if wf2.ID != wf.ID {
		t.Fatalf("updated workflow ID = %q, want %q", wf2.ID, wf.ID)
	}
	if wf2.Version != 2 || wf2.Name != "Updated" || wf2.WorkspaceID != f.wsID {
		t.Fatalf("updated workflow mismatch: %+v", wf2)
	}
	if wf2.Definition.InitialState != "todo" || len(wf2.Definition.States) != 4 || len(wf2.Definition.Transitions) != 4 {
		t.Fatalf("updated definition mismatch: %+v", wf2.Definition)
	}
	if wf2.Definition.States[1].WIPLimit == nil || *wf2.Definition.States[1].WIPLimit != 1 {
		t.Fatalf("updated WIP limit mismatch: %+v", wf2.Definition.States[1])
	}

	versionRows = requireRows(t, f.s, `SELECT version, definition_json, created_by FROM workflow_version WHERE workflow_id = $workflow_id ORDER BY version ASC;`, map[string]any{"workflow_id": wf.ID})
	if len(versionRows) != 2 {
		t.Fatalf("workflow_version rows after update = %d, want 2", len(versionRows))
	}
	if v, _ := intValue(versionRows[0]["version"]); v != 1 || versionRows[0]["created_by"] != f.human.PrincipalID {
		t.Fatalf("workflow_version v1 changed: %#v", versionRows[0])
	}
	if versionRows[0]["definition_json"] != stringValue(versionRows[0]["definition_json"]) || versionRows[0]["definition_json"] == versionRows[1]["definition_json"] {
		t.Fatalf("workflow_version v1 was not retained immutably")
	}
	if v, _ := intValue(versionRows[1]["version"]); v != 2 || versionRows[1]["created_by"] != f.human.PrincipalID {
		t.Fatalf("workflow_version v2 mismatch: %#v", versionRows[1])
	}
	var retainedV1 WorkflowDefinition
	if err := json.Unmarshal([]byte(stringValue(versionRows[0]["definition_json"])), &retainedV1); err != nil {
		t.Fatalf("decode retained v1: %v", err)
	}
	if len(retainedV1.States) != 3 || len(retainedV1.Transitions) != 2 || retainedV1.States[1].WIPLimit == nil || *retainedV1.States[1].WIPLimit != 2 {
		t.Fatalf("workflow_version v1 snapshot mutated: %+v", retainedV1)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'workflow.upsert'", nil); n != 2 {
		t.Fatalf("audit workflow.upsert rows = %d, want 2", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'workflow.upsert'", nil); n != 2 {
		t.Fatalf("outbox workflow.upsert rows = %d, want 2", n)
	}
	if err := events.VerifyChain(ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain after update: %v", err)
	}
}

func TestWorkflowValidation(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)

	valid := standardDefinition()
	cases := []struct {
		name string
		wf   string
		def  WorkflowDefinition
	}{
		{name: "blank name", wf: "  ", def: valid},
		{name: "no states", wf: "W", def: WorkflowDefinition{InitialState: "todo"}},
		{name: "blank initial", wf: "W", def: WorkflowDefinition{InitialState: " ", States: valid.States}},
		{name: "initial missing", wf: "W", def: WorkflowDefinition{InitialState: "ghost", States: valid.States, Transitions: valid.Transitions}},
		{name: "duplicate state", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: []StateDef{{Name: "todo"}, {Name: "todo"}}}},
		{name: "blank state", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: []StateDef{{Name: "todo"}, {Name: "  "}}}},
		{name: "wip zero", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: []StateDef{{Name: "todo", WIPLimit: intPtr(0)}}}},
		{name: "wip negative", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: []StateDef{{Name: "todo", WIPLimit: intPtr(-3)}}}},
		{name: "transition unknown from", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: valid.States, Transitions: []TransitionDef{{From: "ghost", To: "done"}}}},
		{name: "transition unknown to", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: valid.States, Transitions: []TransitionDef{{From: "todo", To: "ghost"}}}},
		{name: "duplicate transition", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: valid.States, Transitions: []TransitionDef{{From: "todo", To: "done"}, {From: "todo", To: "done"}}}},
		{name: "self transition", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: valid.States, Transitions: []TransitionDef{{From: "todo", To: "todo"}}}},
		{name: "control in workflow name", wf: "bad\x00name", def: valid},
		{name: "control in state", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: []StateDef{{Name: "to\ndo"}}}},
		{name: "control in transition", wf: "W", def: WorkflowDefinition{InitialState: "todo", States: valid.States, Transitions: []TransitionDef{{From: "todo", To: "do\tne"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("invalid"), f.orgID, f.wsID, f.projectID, tc.wf, tc.def)
			requireAppCode(t, err, apperr.CodeInvalidArgument)
		})
	}
	if n := countRows(t, f.s, "workflow", "", nil); n != 0 {
		t.Fatalf("workflow rows after invalid creates = %d, want 0", n)
	}
	if n := countRows(t, f.s, "workflow_version", "", nil); n != 0 {
		t.Fatalf("workflow_version rows after invalid creates = %d, want 0", n)
	}
	if n := countRows(t, f.s, "audit_event", "", nil); n != 0 {
		t.Fatalf("audit rows after invalid creates = %d, want 0", n)
	}

	// Single-state workflow with no transitions is valid.
	single := WorkflowDefinition{InitialState: "only", States: []StateDef{{Name: "only", WIPLimit: intPtr(1)}}}
	wf, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("single"), f.orgID, f.wsID, f.projectID, "Single", single)
	if err != nil {
		t.Fatalf("single-state workflow create: %v", err)
	}
	if wf.Version != 1 || len(wf.Definition.States) != 1 || len(wf.Definition.Transitions) != 0 {
		t.Fatalf("single-state workflow mismatch: %+v", wf)
	}
}

func TestWorkflowTenantScoping(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	cases := []struct {
		name   string
		actor  events.Actor
		orgID  string
		projID string
		code   apperr.Code
	}{
		{name: "actor org mismatch", actor: f.human, orgID: f.otherOrgID, projID: f.projectID, code: apperr.CodeForbidden},
		{name: "other org actor against this org", actor: f.otherActor, orgID: f.orgID, projID: f.projectID, code: apperr.CodeForbidden},
		{name: "unknown project", actor: f.human, orgID: f.orgID, projID: mustID(t, id.PrefixProject), code: apperr.CodeNotFound},
		{name: "cross-org project", actor: f.human, orgID: f.orgID, projID: f.otherProj, code: apperr.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.GetWorkflow(ctx, tc.actor, tc.orgID, tc.projID)
			requireAppCode(t, err, tc.code)
			_, err = f.svc.CreateOrUpdateWorkflow(ctx, tc.actor, metaFor("scope"), tc.orgID, f.wsID, tc.projID, "X", standardDefinition())
			requireAppCode(t, err, tc.code)
			_, err = f.svc.CreateTask(ctx, tc.actor, metaFor("scope"), CreateTaskInput{OrgID: tc.orgID, WorkspaceID: f.wsID, ProjectID: tc.projID, Title: "X"})
			requireAppCode(t, err, tc.code)
		})
	}

	// Workspace must match the project workspace when provided.
	_, err := f.svc.CreateOrUpdateWorkflow(ctx, f.human, metaFor("ws_bad"), f.orgID, f.otherWSID, f.projectID, "BadWS", standardDefinition())
	requireAppCode(t, err, apperr.CodeNotFound)
	if n := countRows(t, f.s, "workflow_version", "", nil); n != 1 {
		t.Fatalf("workflow_version rows after mismatched workspace = %d, want 1", n)
	}

	// Another project without a workflow returns NotFound on GetWorkflow.
	_, err = f.svc.GetWorkflow(ctx, f.otherActor, f.otherOrgID, f.otherProj)
	requireAppCode(t, err, apperr.CodeNotFound)
}
