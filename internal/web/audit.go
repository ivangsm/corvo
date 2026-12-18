package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auditview"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/identity"
)

type auditPage struct {
	pageBase
	HasProject   bool
	Project      identity.Project
	AuditEvents  []auditview.AuditEvent
	NextAfterSeq int
	HasMore      bool
	ChainID      string
	AfterSeq     int
	HasPrevious  bool
}

type outboxPage struct {
	pageBase
	HasProject bool
	Project    identity.Project
	Events     []auditview.OutboxEvent
	OrgWide    bool
}

func (h *Handler) handleAudit(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Audit == nil {
		h.renderUnavailable(w, r, sess, "Audit")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	project, err := h.resolveOptionalProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Audit", "audit", project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page := auditPage{pageBase: base, HasProject: project != nil}
	if project == nil {
		h.render(w, r, http.StatusOK, "audit", page)
		return
	}
	afterSeq := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("after_seq")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 0 {
			h.renderErr(w, r, sess, apperr.Invalid("after_seq must be a non-negative integer"))
			return
		}
		afterSeq = parsed
	}
	auditPageData, err := h.deps.Audit.ListProjectAuditEvents(r.Context(), actorFromSession(sess), project.ID, afterSeq, 50)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page.Project = *project
	page.AuditEvents = auditPageData.Events
	page.NextAfterSeq = auditPageData.NextAfterSeq
	page.HasMore = auditPageData.HasMore
	page.AfterSeq = afterSeq
	page.HasPrevious = afterSeq > 0
	page.ChainID = events.ChainID(events.RecordParams{OrgID: sess.OrgID, ProjectID: project.ID})
	h.render(w, r, http.StatusOK, "audit", page)
}

func (h *Handler) handleAuditVerify(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Audit == nil {
		h.renderUnavailable(w, r, sess, "Audit")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := auditURL(project.ID)
	result, err := h.deps.Audit.VerifyProjectChain(r.Context(), actorFromSession(sess), project.ID)
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	if result.Verified {
		h.redirectFlash(w, r, sess, "success", "Audit chain verified: true ("+result.ChainID+").", back)
		return
	}
	reason := result.Reason
	if strings.TrimSpace(reason) == "" {
		reason = "chain integrity check failed"
	}
	h.redirectFlash(w, r, sess, "error", "Audit chain verified: false - "+reason, back)
}

func (h *Handler) handleOutbox(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Audit == nil {
		h.renderUnavailable(w, r, sess, "Audit")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	project, err := h.resolveOptionalProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	filterProjectID := ""
	if project != nil {
		filterProjectID = project.ID
	}
	outboxEvents, err := h.deps.Audit.ListOutboxEvents(r.Context(), actorFromSession(sess), filterProjectID, 100)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Outbox", "outbox", project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page := outboxPage{
		pageBase:   base,
		HasProject: project != nil,
		Events:     outboxEvents,
		OrgWide:    project == nil,
	}
	if project != nil {
		page.Project = *project
	}
	h.render(w, r, http.StatusOK, "outbox", page)
}
