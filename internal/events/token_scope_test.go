package events

import "testing"

func TestTokenScopeAuthorization(t *testing.T) {
	unscoped := Actor{PrincipalID: "prn_1", OrgID: "org_1", Kind: "agent"}
	if !unscoped.AllowsProject("prj_a", "wsp_a", true) || !unscoped.AllowsWorkspace("wsp_a", true) || !unscoped.AllowsScope("", "", true) {
		t.Fatal("unscoped actor should allow all organization resources")
	}

	projectRead := Actor{PrincipalID: "prn_1", OrgID: "org_1", Kind: "agent", Scopes: []TokenScope{{Type: "project", ID: "prj_a", Access: "read"}}}
	if !projectRead.AllowsProject("prj_a", "wsp_a", false) {
		t.Fatal("project read scope should allow project reads")
	}
	if projectRead.AllowsProject("prj_a", "wsp_a", true) || projectRead.AllowsProject("prj_b", "wsp_b", false) {
		t.Fatal("project read scope must not allow writes or other projects")
	}
	if !projectRead.AllowsProject("prj_a", "wsp_b", false) {
		t.Fatal("project grant should match by project ID regardless of the workspace hint")
	}
	if projectRead.AllowsWorkspace("wsp_a", false) || projectRead.AllowsScope("", "", false) {
		t.Fatal("project scope must not grant workspace/org-wide access")
	}

	workspaceWrite := Actor{PrincipalID: "prn_1", OrgID: "org_1", Kind: "agent", Scopes: []TokenScope{{Type: "workspace", ID: "wsp_a", Access: "write"}}}
	if !workspaceWrite.AllowsWorkspace("wsp_a", true) || !workspaceWrite.AllowsProject("prj_new", "wsp_a", true) {
		t.Fatal("workspace write scope should cover all projects in the workspace")
	}
	if workspaceWrite.AllowsProject("prj_b", "wsp_b", false) {
		t.Fatal("workspace write scope must not cross workspaces")
	}

	combined := Actor{PrincipalID: "prn_1", OrgID: "org_1", Kind: "agent", Scopes: []TokenScope{
		{Type: "project", ID: "prj_x", Access: "write"},
		{Type: "project", ID: "prj_y", Access: "read"},
		{Type: "workspace", ID: "wsp_z", Access: "read"},
	}}
	if !combined.AllowsProject("prj_x", "wsp_other", true) || !combined.AllowsProject("prj_y", "wsp_other", false) {
		t.Fatal("multiple project scopes should be honored")
	}
	if combined.AllowsProject("prj_y", "wsp_other", true) {
		t.Fatal("read project scope must not allow writes")
	}
	if !combined.AllowsProject("prj_any", "wsp_z", false) || combined.AllowsProject("prj_any", "wsp_z", true) {
		t.Fatal("workspace read scope must cover workspace reads only")
	}
}
