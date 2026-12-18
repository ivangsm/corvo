package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/work"
)

const maxLeaseTTLSeconds = 24 * 60 * 60

func (h *Handler) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	back := boardURL(project.ID)
	priority := 0
	if raw := strings.TrimSpace(r.PostFormValue("priority")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil {
			h.redirectFlash(w, r, sess, "error", "Priority must be an integer.", back)
			return
		}
		priority = parsed
	}
	_, err = h.deps.Work.CreateTask(r.Context(), actorFromSession(sess), requestMeta(r), work.CreateTaskInput{
		OrgID:       sess.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		Title:       r.PostFormValue("title"),
		Description: r.PostFormValue("description"),
		Priority:    priority,
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Task created.", back)
}

func (h *Handler) handleTaskClaim(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	ttlSeconds, err := parseSeconds(r.PostFormValue("lease_ttl_seconds"), 60, maxLeaseTTLSeconds)
	if err != nil {
		h.redirectFlash(w, r, sess, "error", "Lease TTL "+err.Error()+".", back)
		return
	}
	task, err := h.deps.Work.ClaimTask(r.Context(), actorFromSession(sess), requestMeta(r), work.ClaimInput{
		OrgID:       sess.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TaskID:      taskID,
		LeaseTTL:    time.Duration(ttlSeconds) * time.Second,
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	message := "Task claimed."
	if task.LeaseID != nil {
		message = "Task claimed. Lease " + *task.LeaseID + "."
	}
	h.redirectFlash(w, r, sess, "success", message, back)
}

func (h *Handler) handleLeaseRenew(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	ttlSeconds, err := parseSeconds(r.PostFormValue("ttl_seconds"), 60, maxLeaseTTLSeconds)
	if err != nil {
		h.redirectFlash(w, r, sess, "error", "Lease TTL "+err.Error()+".", back)
		return
	}
	if _, err := h.deps.Work.RenewLease(r.Context(), actorFromSession(sess), requestMeta(r),
		sess.OrgID, project.ID, taskID, r.PostFormValue("lease_id"), time.Duration(ttlSeconds)*time.Second); err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Lease renewed.", back)
}

func (h *Handler) handleTaskTransition(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	updated, err := h.deps.Work.TransitionTask(r.Context(), actorFromSession(sess), requestMeta(r),
		sess.OrgID, project.ID, taskID, r.PostFormValue("to_status"), r.PostFormValue("lease_id"), r.PostFormValue("rationale"))
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Task transitioned to "+updated.Status+".", back)
}

func (h *Handler) handleTaskHandoff(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	complete := r.PostFormValue("complete") != ""
	_, err = h.deps.Work.RecordHandoff(r.Context(), actorFromSession(sess), requestMeta(r), work.HandoffInput{
		OrgID:       sess.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TaskID:      taskID,
		LeaseID:     r.PostFormValue("lease_id"),
		Outcome:     r.PostFormValue("outcome"),
		Summary:     r.PostFormValue("summary"),
		Evidence:    parseLines(r.PostFormValue("evidence")),
		Complete:    complete,
		ToStatus:    r.PostFormValue("to_status"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	message := "Handoff recorded."
	if complete {
		message = "Handoff recorded and task transitioned."
	}
	h.redirectFlash(w, r, sess, "success", message, back)
}

func (h *Handler) handleTimeEntryAdd(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	durationSeconds, err := parseSeconds(r.PostFormValue("duration_seconds"), 0, 10*365*24*60*60)
	if err != nil || durationSeconds <= 0 {
		message := "Duration must be a positive number of seconds."
		if err != nil {
			message = "Duration " + err.Error() + "."
		}
		h.redirectFlash(w, r, sess, "error", message, back)
		return
	}
	_, err = h.deps.Work.AddTimeEntry(r.Context(), actorFromSession(sess), requestMeta(r), work.TimeEntryInput{
		OrgID:           sess.OrgID,
		WorkspaceID:     project.WorkspaceID,
		ProjectID:       project.ID,
		TaskID:          taskID,
		DurationSeconds: durationSeconds,
		Notes:           r.PostFormValue("notes"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Time entry added.", back)
}

func (h *Handler) handleTimerStart(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	entry, err := h.deps.Work.StartTimer(r.Context(), actorFromSession(sess), requestMeta(r), work.TimerInput{
		OrgID:       sess.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TaskID:      taskID,
		Notes:       r.PostFormValue("notes"),
	})
	if err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Timer started. Entry ID: "+entry.ID+".", back)
}

func (h *Handler) handleTimerStop(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.beginAction(w, r)
	if !ok {
		return
	}
	if !h.requireIdentity(w, r, sess) {
		return
	}
	if h.deps.Work == nil {
		h.renderUnavailable(w, r, sess, "Work")
		return
	}
	project, err := h.resolveProject(r.Context(), sess, r.PostFormValue("project_id"))
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	taskID := r.PathValue("task_id")
	back := taskURL(taskID, project.ID)
	if _, err := h.deps.Work.StopTimer(r.Context(), actorFromSession(sess), requestMeta(r),
		sess.OrgID, project.ID, r.PostFormValue("entry_id")); err != nil {
		h.redirectFlash(w, r, sess, "error", actionErrorMessage(err), back)
		return
	}
	h.redirectFlash(w, r, sess, "success", "Timer stopped.", back)
}
