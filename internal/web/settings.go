package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/ivangsm/corvo/internal/identity"
)

type principalView struct {
	identity.Principal
	Email         string
	HasProfile    bool
	Provider      string
	Model         string
	ExecutionMode string
}

type tokenView struct {
	identity.TokenMetadata
	PrincipalName string
	Active        bool
}

type projectRow struct {
	identity.Project
	WorkspaceName string
}

type settingsPage struct {
	pageBase
	HasProject           bool
	Project              identity.Project
	ProjectDescription   string
	ProjectWorkspaceName string
	Workspaces           []identity.Workspace
	ProjectRows          []projectRow
	Principals           []principalView
	Tokens               []tokenView
}

type tokenIssuedPage struct {
	pageBase
	PlainToken string
	Token      identity.TokenMetadata
}

func (h *Handler) handleSettings(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	project, err := h.resolveOptionalProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Settings", "settings", project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	actor := actorFromSession(sess)
	workspaces, err := h.deps.Identity.ListWorkspaces(r.Context(), actor, sess.OrgID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	if workspaces == nil {
		workspaces = []identity.Workspace{}
	}
	principals, err := h.deps.Identity.ListPrincipals(r.Context(), actor, sess.OrgID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	if principals == nil {
		principals = []identity.Principal{}
	}
	profiles, err := h.deps.Identity.ListAgentProfiles(r.Context(), actor, sess.OrgID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	tokens, err := h.deps.Identity.ListTokens(r.Context(), actor, sess.OrgID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	if tokens == nil {
		tokens = []identity.TokenMetadata{}
	}

	workspaceNames := make(map[string]string, len(workspaces))
	for _, ws := range workspaces {
		workspaceNames[ws.ID] = ws.Name
	}
	projectRows := make([]projectRow, 0, len(base.Projects))
	for _, proj := range base.Projects {
		projectRows = append(projectRows, projectRow{Project: proj, WorkspaceName: workspaceNames[proj.WorkspaceID]})
	}
	profileByPrincipal := make(map[string]identity.AgentProfile, len(profiles))
	for _, profile := range profiles {
		profileByPrincipal[profile.PrincipalID] = profile
	}
	principalNames := make(map[string]string, len(principals))
	principalViews := make([]principalView, 0, len(principals))
	for _, principal := range principals {
		principalNames[principal.ID] = principal.DisplayName
		view := principalView{
			Principal: principal,
			Email:     derefString(principal.Email),
		}
		if profile, found := profileByPrincipal[principal.ID]; found {
			view.HasProfile = true
			view.Provider = profile.Provider
			view.Model = profile.Model
			view.ExecutionMode = derefString(profile.ExecutionMode)
		}
		principalViews = append(principalViews, view)
	}
	tokenViews := make([]tokenView, 0, len(tokens))
	for _, tok := range tokens {
		tokenViews = append(tokenViews, tokenView{
			TokenMetadata: tok,
			PrincipalName: principalNames[tok.PrincipalID],
			Active:        tok.Status == "active" && tok.RevokedAt == nil,
		})
	}

	page := settingsPage{
		pageBase:    base,
		HasProject:  project != nil,
		Workspaces:  workspaces,
		ProjectRows: projectRows,
		Principals:  principalViews,
		Tokens:      tokenViews,
	}
	if project != nil {
		page.Project = *project
		page.ProjectDescription = derefString(project.Description)
		page.ProjectWorkspaceName = workspaceNames[project.WorkspaceID]
	}
	h.render(w, r, http.StatusOK, "settings", page)
}

func (h *Handler) validateOptionalSettingsProject(w http.ResponseWriter, r *http.Request, sess *session, projectID string) (string, bool) {
	cleanID := strings.TrimSpace(projectID)
	if cleanID == "" {
		return "", true
	}
	if _, err := h.resolveProject(r.Context(), sess, cleanID); err != nil {
		h.renderErr(w, r, sess, err)
		return "", false
	}
	return cleanID, true
}

func (h *Handler) handleWorkspaceCreate(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	projectID, ok := h.validateOptionalSettingsProject(w, r, sess, r.PostFormValue("project_id"))
	if !ok {
		return
	}
	back := settingsURL(projectID)
	if _, err := h.deps.Identity.CreateWorkspace(r.Context(), actorFromSession(sess), requestMeta(r), sess.OrgID, r.PostFormValue("name")); err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Workspace created.", back)
}

func (h *Handler) handleProjectCreate(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	projectID, ok := h.validateOptionalSettingsProject(w, r, sess, r.PostFormValue("project_id"))
	if !ok {
		return
	}
	back := settingsURL(projectID)
	project, err := h.deps.Identity.CreateProject(r.Context(), actorFromSession(sess), requestMeta(r), sess.OrgID,
		r.PostFormValue("workspace_id"), r.PostFormValue("name"), r.PostFormValue("description"))
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Project created.", settingsURL(project.ID))
}

func (h *Handler) handleTokenIssue(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	projectID, ok := h.validateOptionalSettingsProject(w, r, sess, r.PostFormValue("project_id"))
	if !ok {
		return
	}
	back := settingsURL(projectID)
	issued, err := h.deps.Identity.IssueToken(r.Context(), actorFromSession(sess), requestMeta(r), sess.OrgID,
		r.PostFormValue("principal_id"), r.PostFormValue("label"), nil)
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	resultKey, err := h.tokenResults.put(sess.ID, issued, h.now())
	if err != nil {
		h.renderError(w, r, sess, http.StatusInternalServerError, "Internal Server Error", "The token was issued but could not be displayed safely.")
		return
	}
	location := "/panel/tokens/issued?" + url.Values{"id": {resultKey}}.Encode()
	redirectSeeOther(w, location)
}

func (h *Handler) handleTokenIssued(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	issued, found := h.tokenResults.take(sess.ID, r.URL.Query().Get("id"), h.now())
	if !found {
		h.renderError(w, r, sess, http.StatusGone, "Token Not Available", "This token result is no longer available. Tokens are shown only once immediately after issuance.")
		return
	}
	base, err := h.buildBase(r, sess, "Token issued", "settings", nil)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	h.render(w, r, http.StatusOK, "token_issued", tokenIssuedPage{
		pageBase:   base,
		PlainToken: issued.Plain,
		Token:      issued.Token,
	})
}

func (h *Handler) handleTokenRevoke(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	projectID, ok := h.validateOptionalSettingsProject(w, r, sess, r.PostFormValue("project_id"))
	if !ok {
		return
	}
	back := settingsURL(projectID)
	if err := h.deps.Identity.RevokeToken(r.Context(), actorFromSession(sess), requestMeta(r), sess.OrgID, r.PathValue("token_id")); err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Token revoked.", back)
}
