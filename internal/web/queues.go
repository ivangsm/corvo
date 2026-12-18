package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
)

type queueLesson struct {
	learning.Lesson
	Evidence []string
}

func parseEvidenceJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var evidence []string
	if err := json.Unmarshal([]byte(raw), &evidence); err != nil {
		return []string{raw}
	}
	return evidence
}

func toQueueLessons(lessons []learning.Lesson) []queueLesson {
	out := make([]queueLesson, 0, len(lessons))
	for _, lesson := range lessons {
		out = append(out, queueLesson{Lesson: lesson, Evidence: parseEvidenceJSON(lesson.EvidenceJSON)})
	}
	return out
}

type queuesPage struct {
	pageBase
	HasProject  bool
	Project     identity.Project
	Conflicts   []governance.ConflictRecord
	Awaiting    []governance.ConfirmationRecord
	ReviewQueue []governance.ConfirmationRecord
	Proposed    []queueLesson
	Active      []queueLesson
}

func (h *Handler) handleQueues(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Governance == nil {
		h.renderUnavailable(w, r, sess, "Governance")
		return
	}
	if h.deps.Learning == nil {
		h.renderUnavailable(w, r, sess, "Learning")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	project, err := h.resolveOptionalProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Queues", "queues", project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page := queuesPage{pageBase: base, HasProject: project != nil}
	if project == nil {
		h.render(w, r, http.StatusOK, "queues", page)
		return
	}
	actor := actorFromSession(sess)
	conflicts, err := h.deps.Governance.ListPendingConflicts(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	awaiting, err := h.deps.Governance.ListAwaitingConfirmations(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	review, err := h.deps.Governance.ListReviewQueue(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	proposed, err := h.deps.Learning.ListProposedLessons(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	active, err := h.deps.Learning.ListActiveLessons(r.Context(), actor, sess.OrgID, project.WorkspaceID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page.Project = *project
	page.Conflicts = conflicts
	page.Awaiting = awaiting
	page.ReviewQueue = review
	page.Proposed = toQueueLessons(proposed)
	page.Active = toQueueLessons(active)
	h.render(w, r, http.StatusOK, "queues", page)
}

func (h *Handler) handleConflictResolve(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Governance == nil {
		h.renderUnavailable(w, r, sess, "Governance")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := queuesURL(project.ID)
	_, err = h.deps.Governance.ResolveConflict(r.Context(), actorFromSession(sess), requestMeta(r), governance.ResolveConflictInput{
		OrgID:                      sess.OrgID,
		ConflictID:                 r.PathValue("conflict_id"),
		ResolutionActorPrincipalID: sess.Principal.ID,
		ResolutionReason:           r.PostFormValue("reason"),
		State:                      r.PostFormValue("state"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Conflict resolved.", back)
}

func (h *Handler) handleConfirmationDecide(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Governance == nil {
		h.renderUnavailable(w, r, sess, "Governance")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := queuesURL(project.ID)
	decision := r.PostFormValue("decision")
	if decision != "approve" && decision != "deny" {
		h.redirectFlash(w, r, sess, "error", "Decision must be approve or deny.", back)
		return
	}
	approve := decision == "approve"
	_, err = h.deps.Governance.DecideConfirmation(r.Context(), actorFromSession(sess), requestMeta(r), governance.DecideConfirmationInput{
		OrgID:               sess.OrgID,
		ConfirmationID:      r.PathValue("confirmation_id"),
		ApproverPrincipalID: sess.Principal.ID,
		Approve:             approve,
		Reason:              r.PostFormValue("reason"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	message := "Confirmation denied."
	if approve {
		message = "Confirmation approved."
	}
	h.redirectFlash(w, r, sess, "success", message, back)
}

func (h *Handler) handleConfirmationReview(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Governance == nil {
		h.renderUnavailable(w, r, sess, "Governance")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := queuesURL(project.ID)
	_, err = h.deps.Governance.ReviewRecordedAction(r.Context(), actorFromSession(sess), requestMeta(r), governance.ReviewConfirmationInput{
		OrgID:               sess.OrgID,
		ConfirmationID:      r.PathValue("confirmation_id"),
		ReviewerPrincipalID: sess.Principal.ID,
		Notes:               r.PostFormValue("notes"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Recorded action marked reviewed.", back)
}

func (h *Handler) handleLessonReview(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Learning == nil {
		h.renderUnavailable(w, r, sess, "Learning")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := queuesURL(project.ID)
	decision := r.PostFormValue("decision")
	_, err = h.deps.Learning.ReviewLesson(r.Context(), actorFromSession(sess), requestMeta(r), learning.ReviewLessonInput{
		OrgID:    sess.OrgID,
		LessonID: r.PathValue("lesson_id"),
		Decision: decision,
		Note:     r.PostFormValue("note"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	message := "Lesson reviewed."
	switch decision {
	case "approve":
		message = "Lesson approved."
	case "reject":
		message = "Lesson rejected."
	}
	h.redirectFlash(w, r, sess, "success", message, back)
}

func (h *Handler) handleLessonRetire(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Learning == nil {
		h.renderUnavailable(w, r, sess, "Learning")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := queuesURL(project.ID)
	if _, err := h.deps.Learning.RetireLesson(r.Context(), actorFromSession(sess), requestMeta(r),
		sess.OrgID, r.PathValue("lesson_id"), r.PostFormValue("note")); err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Lesson retired.", back)
}
