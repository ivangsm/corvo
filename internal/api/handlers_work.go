package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/work"
)

type upsertWorkflowRequest struct {
	Name       string                  `json:"name"`
	Definition work.WorkflowDefinition `json:"definition"`
}

type createTaskRequest struct {
	Title               string  `json:"title"`
	Description         string  `json:"description,omitempty"`
	Priority            int     `json:"priority,omitempty"`
	ParentTaskID        string  `json:"parent_task_id,omitempty"`
	AssigneePrincipalID string  `json:"assignee_principal_id,omitempty"`
	DueAt               *string `json:"due_at,omitempty"`
}

type reorderTasksRequest struct {
	Items []work.TaskPosition `json:"items"`
}

type updateTaskRequest struct {
	Title               *string   `json:"title,omitempty"`
	Description         *string   `json:"description,omitempty"`
	Priority            *int      `json:"priority,omitempty"`
	AssigneePrincipalID *string   `json:"assignee_principal_id,omitempty"`
	DueAt               *string   `json:"due_at,omitempty"`
	StartDate           *string   `json:"start_date,omitempty"`
	TimeEstimateSeconds *int      `json:"time_estimate_seconds,omitempty"`
	SprintPoints        *int      `json:"sprint_points,omitempty"`
	Tags                *[]string `json:"tags,omitempty"`
}

type addTaskCommentRequest struct {
	Body string `json:"body"`
}

type listTasksResponse struct {
	Tasks []work.Task `json:"tasks"`
	ListPage
}

type claimTaskRequest struct {
	TaskID          string `json:"task_id,omitempty"`
	LeaseTTLSeconds int    `json:"lease_ttl_seconds"`
}

type renewLeaseRequest struct {
	LeaseID    string `json:"lease_id"`
	TTLSeconds int    `json:"ttl_seconds"`
}

type transitionTaskRequest struct {
	ToStatus  string `json:"to_status"`
	LeaseID   string `json:"lease_id,omitempty"`
	Rationale string `json:"rationale,omitempty"`
}

type recordHandoffRequest struct {
	LeaseID  string   `json:"lease_id"`
	Outcome  string   `json:"outcome"`
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence"`
	Complete bool     `json:"complete,omitempty"`
	ToStatus string   `json:"to_status,omitempty"`
}

type addTimeEntryRequest struct {
	TaskID          string  `json:"task_id,omitempty"`
	DurationSeconds int     `json:"duration_seconds"`
	StartedAt       *string `json:"started_at,omitempty"`
	Notes           string  `json:"notes,omitempty"`
}

type timerRequest struct {
	TaskID string `json:"task_id,omitempty"`
	Notes  string `json:"notes,omitempty"`
}

func (s *server) handleUpsertWorkflow(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req upsertWorkflowRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	workflow, err := s.work.CreateOrUpdateWorkflow(r.Context(), ac.actor, ac.meta,
		ac.actor.OrgID, project.WorkspaceID, project.ID, req.Name, req.Definition)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, workflow)
}

func (s *server) handleGetWorkflow(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	workflow, err := s.work.GetWorkflow(r.Context(), ac.actor, ac.actor.OrgID, project.ID)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, workflow)
}

func (s *server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req createTaskRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	dueAt, err := parseOptionalTimestamp("due_at", req.DueAt)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	task, err := s.work.CreateTask(r.Context(), ac.actor, ac.meta, work.CreateTaskInput{
		OrgID:               ac.actor.OrgID,
		WorkspaceID:         project.WorkspaceID,
		ProjectID:           project.ID,
		Title:               req.Title,
		Description:         req.Description,
		Priority:            req.Priority,
		ParentTaskID:        req.ParentTaskID,
		AssigneePrincipalID: req.AssigneePrincipalID,
		DueAt:               dueAt,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, task)
}

func (s *server) handleReorderTasks(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req reorderTasksRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if err := s.work.ReorderTasks(r.Context(), ac.actor, ac.meta, work.ReorderTasksInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		Items:       req.Items,
	}); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req updateTaskRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	task, err := s.work.UpdateTask(r.Context(), ac.actor, ac.meta, work.UpdateTaskInput{
		OrgID:               ac.actor.OrgID,
		WorkspaceID:         project.WorkspaceID,
		ProjectID:           project.ID,
		TaskID:              r.PathValue("task_id"),
		Title:               req.Title,
		Description:         req.Description,
		Priority:            req.Priority,
		AssigneePrincipalID: req.AssigneePrincipalID,
		DueAt:               req.DueAt,
		StartDate:           req.StartDate,
		TimeEstimateSeconds: req.TimeEstimateSeconds,
		SprintPoints:        req.SprintPoints,
		Tags:                req.Tags,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, task)
}

func (s *server) handleListTaskComments(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	comments, err := s.work.ListTaskComments(r.Context(), ac.actor, ac.actor.OrgID, project.ID, r.PathValue("task_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"comments": comments})
}

func (s *server) handleAddTaskComment(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req addTaskCommentRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	comment, err := s.work.AddTaskComment(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, project.WorkspaceID, project.ID, r.PathValue("task_id"), req.Body)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, comment)
}

func (s *server) handleListTaskActivity(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	activity, err := s.work.ListTaskActivity(r.Context(), ac.actor, ac.actor.OrgID, project.ID, r.PathValue("task_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"activity": activity})
}

func (s *server) handleProjectActivity(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil || parsed < 1 {
			httpapi.WriteError(w, r, apperr.Invalid("limit must be a positive integer"))
			return
		}
		limit = parsed
	}
	activity, err := s.work.ListProjectActivity(r.Context(), ac.actor, ac.actor.OrgID, project.ID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	comments, err := s.work.ListProjectRecentComments(r.Context(), ac.actor, ac.actor.OrgID, project.ID, limit)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"activity": activity, "comments": comments})
}

func (s *server) handleListTaskTimeEntries(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entries, err := s.work.ListTaskTimeEntries(r.Context(), ac.actor, ac.actor.OrgID, project.ID, r.PathValue("task_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"time_entries": entries})
}

func (s *server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	query, err := parseListQuery(r, "status", "assignee_principal_id", "parent_task_id", "limit", "offset")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	offset, err := parseOptionalListOffset(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	tasks, hasMore, err := s.work.ListTasksPage(r.Context(), ac.actor, ac.actor.OrgID, project.ID, work.TaskFilter{
		Status:              strings.TrimSpace(query["status"]),
		AssigneePrincipalID: strings.TrimSpace(query["assignee_principal_id"]),
		ParentTaskID:        strings.TrimSpace(query["parent_task_id"]),
		Limit:               limit,
	}, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if tasks == nil {
		tasks = []work.Task{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listTasksResponse{Tasks: tasks, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	task, err := s.work.GetTask(r.Context(), ac.actor, ac.actor.OrgID, project.ID, r.PathValue("task_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, task)
}

func (s *server) handleClaimTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req claimTaskRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	ttl, err := parseLeaseTTLSeconds("lease_ttl_seconds", req.LeaseTTLSeconds)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	task, err := s.work.ClaimTask(r.Context(), ac.actor, ac.meta, work.ClaimInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TaskID:      req.TaskID,
		LeaseTTL:    ttl,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, task)
}

func (s *server) handleRenewLease(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req renewLeaseRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	ttl, err := parseLeaseTTLSeconds("ttl_seconds", req.TTLSeconds)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	task, err := s.work.RenewLease(r.Context(), ac.actor, ac.meta, ac.actor.OrgID,
		project.ID, r.PathValue("task_id"), req.LeaseID, ttl)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, task)
}

func (s *server) handleTransitionTask(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req transitionTaskRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	task, err := s.work.TransitionTask(r.Context(), ac.actor, ac.meta, ac.actor.OrgID,
		project.ID, r.PathValue("task_id"), req.ToStatus, req.LeaseID, req.Rationale)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, task)
}

func (s *server) handleRecordHandoff(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req recordHandoffRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	handoff, err := s.work.RecordHandoff(r.Context(), ac.actor, ac.meta, work.HandoffInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TaskID:      r.PathValue("task_id"),
		LeaseID:     req.LeaseID,
		Outcome:     req.Outcome,
		Summary:     req.Summary,
		Evidence:    req.Evidence,
		Complete:    req.Complete,
		ToStatus:    req.ToStatus,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, handoff)
}

func (s *server) handleAddTimeEntry(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req addTimeEntryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	startedAt, err := parseOptionalTimestamp("started_at", req.StartedAt)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.work.AddTimeEntry(r.Context(), ac.actor, ac.meta, work.TimeEntryInput{
		OrgID:           ac.actor.OrgID,
		WorkspaceID:     project.WorkspaceID,
		ProjectID:       project.ID,
		TaskID:          req.TaskID,
		DurationSeconds: req.DurationSeconds,
		StartedAt:       startedAt,
		Notes:           req.Notes,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, entry)
}

func (s *server) handleStartTimer(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req timerRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.work.StartTimer(r.Context(), ac.actor, ac.meta, work.TimerInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TaskID:      req.TaskID,
		Notes:       req.Notes,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, entry)
}

func (s *server) handleStopTimer(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req struct{}
	if err := decodeOptionalJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.work.StopTimer(r.Context(), ac.actor, ac.meta, ac.actor.OrgID,
		project.ID, r.PathValue("entry_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, entry)
}

func (s *server) handleProjectStats(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	stats, err := s.work.ProjectStats(r.Context(), ac.actor, ac.actor.OrgID, project.ID)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, stats)
}
