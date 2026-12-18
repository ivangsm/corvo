package web

import (
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
)

type memoryListPage struct {
	pageBase
	HasProject         bool
	Project            identity.Project
	ProjectDescription string
	Manifest           []memory.ManifestEntry
	Query              string
	SearchPerformed    bool
	SearchResult       *retrieval.SearchResult
	SearchError        string
}

type memoryViewPage struct {
	pageBase
	HasProject bool
	Project    identity.Project
	Memory     memory.Memory
	Revisions  []memory.Revision
	Key        string
	Content    string
}

func (h *Handler) handleMemoryList(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Memory == nil {
		h.renderUnavailable(w, r, sess, "Memory")
		return
	}
	if h.deps.Retrieval == nil {
		h.renderUnavailable(w, r, sess, "Retrieval")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	project, err := h.resolveOptionalProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Memory", "memory", project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page := memoryListPage{pageBase: base, HasProject: project != nil}
	if project == nil {
		h.render(w, r, http.StatusOK, "memory_list", page)
		return
	}
	actor := actorFromSession(sess)
	manifest, err := h.deps.Memory.ListManifest(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	if manifest == nil {
		manifest = []memory.ManifestEntry{}
	}
	page.Project = *project
	page.ProjectDescription = derefString(project.Description)
	page.Manifest = manifest
	page.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	if page.Query != "" {
		page.SearchPerformed = true
		result, searchErr := h.deps.Retrieval.Search(r.Context(), actor, sess.OrgID, project.ID, retrieval.SearchRequest{
			OrgID:       sess.OrgID,
			WorkspaceID: project.WorkspaceID,
			ProjectID:   project.ID,
			Query:       page.Query,
			Limit:       10,
			Mode:        retrieval.ModeLexical,
		})
		if searchErr != nil {
			page.SearchError = actionErrorMessage(searchErr)
		} else {
			resultCopy := result
			page.SearchResult = &resultCopy
		}
	}
	h.render(w, r, http.StatusOK, "memory_list", page)
}

func (h *Handler) handleMemoryView(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Memory == nil {
		h.renderUnavailable(w, r, sess, "Memory")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		h.renderErr(w, r, sess, apperr.Invalid("project_id is required"))
		return
	}
	project, err := h.resolveProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		h.renderErr(w, r, sess, apperr.Invalid("key is required"))
		return
	}
	actor := actorFromSession(sess)
	entry, err := h.deps.Memory.Get(r.Context(), actor, sess.OrgID, project.ID, key)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	revisions, err := h.deps.Memory.History(r.Context(), actor, sess.OrgID, project.ID, key)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	if revisions == nil {
		revisions = []memory.Revision{}
	}
	base, err := h.buildBase(r, sess, "Memory "+entry.Key, "memory", &project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	h.render(w, r, http.StatusOK, "memory_view", memoryViewPage{
		pageBase:   base,
		HasProject: true,
		Project:    project,
		Memory:     entry,
		Revisions:  revisions,
		Key:        entry.Key,
		Content:    entry.Content,
	})
}

func (h *Handler) handleMemoryArchive(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Memory == nil {
		h.renderUnavailable(w, r, sess, "Memory")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	key := strings.TrimSpace(r.PostFormValue("key"))
	back := memoryViewURL(project.ID, key)
	if _, err := h.deps.Memory.Archive(r.Context(), actorFromSession(sess), requestMeta(r),
		sess.OrgID, project.ID, key, r.PostFormValue("reason")); err != nil {
		if apperr.IsCode(err, apperr.CodeNotFound) {
			back = memoryListURL(project.ID)
		}
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Memory archived.", back)
}

func (h *Handler) handleMemoryRestore(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Memory == nil {
		h.renderUnavailable(w, r, sess, "Memory")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	key := strings.TrimSpace(r.PostFormValue("key"))
	back := memoryViewURL(project.ID, key)
	if _, err := h.deps.Memory.Restore(r.Context(), actorFromSession(sess), requestMeta(r),
		sess.OrgID, project.ID, key); err != nil {
		if apperr.IsCode(err, apperr.CodeNotFound) {
			back = memoryListURL(project.ID)
		}
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Memory restored.", back)
}

func (h *Handler) handleMemoryIndex(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Memory == nil {
		h.renderUnavailable(w, r, sess, "Memory")
		return
	}
	if h.deps.Retrieval == nil {
		h.renderUnavailable(w, r, sess, "Retrieval")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	key := strings.TrimSpace(r.PostFormValue("key"))
	back := memoryViewURL(project.ID, key)
	actor := actorFromSession(sess)
	entry, err := h.deps.Memory.Get(r.Context(), actor, sess.OrgID, project.ID, key)
	if err != nil {
		if apperr.IsCode(err, apperr.CodeNotFound) {
			back = memoryListURL(project.ID)
		}
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	if _, err := h.deps.Retrieval.IndexMemory(r.Context(), actor, requestMeta(r), sess.OrgID,
		project.WorkspaceID, project.ID, entry.ID, entry.Key, entry.Revision, entry.HeadHash, entry.Content); err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Memory indexed.", back)
}
