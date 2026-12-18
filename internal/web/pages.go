package web

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/work"
)

type dashboardProject struct {
	identity.Project
	WorkspaceName string
}

type dashboardPage struct {
	pageBase
	HasProject         bool
	Project            identity.Project
	ProjectDescription string
	WorkspaceName      string
	ProjectLinks       []dashboardProject
	Stats              work.ProjectStats
	Conflicts          []governance.ConflictRecord
	Awaiting           []governance.ConfirmationRecord
	ReviewQueue        []governance.ConfirmationRecord
	Proposed           []queueLesson
}

func (h *Handler) handleDashboard(w http.ResponseWriter, r *http.Request) {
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
	if project != nil {
		if h.deps.Work == nil {
			h.renderUnavailable(w, r, sess, "Work")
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
	}
	base, err := h.buildBase(r, sess, "Dashboard", "dashboard", project)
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
	workspaceNames := make(map[string]string, len(workspaces))
	for _, ws := range workspaces {
		workspaceNames[ws.ID] = ws.Name
	}
	projectLinks := make([]dashboardProject, 0, len(base.Projects))
	for _, proj := range base.Projects {
		projectLinks = append(projectLinks, dashboardProject{Project: proj, WorkspaceName: workspaceNames[proj.WorkspaceID]})
	}
	page := dashboardPage{pageBase: base, HasProject: project != nil, ProjectLinks: projectLinks}
	if project != nil {
		page.WorkspaceName = workspaceNames[project.WorkspaceID]
		stats, err := h.deps.Work.ProjectStats(r.Context(), actor, sess.OrgID, project.ID)
		if err != nil {
			h.renderErr(w, r, sess, err)
			return
		}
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
		page.Project = *project
		page.ProjectDescription = derefString(project.Description)
		page.Stats = stats
		page.Conflicts = conflicts
		page.Awaiting = awaiting
		page.ReviewQueue = review
		page.Proposed = toQueueLessons(proposed)
	}
	h.render(w, r, http.StatusOK, "dashboard", page)
}

type boardColumn struct {
	Name     string
	WIPLabel string
	Tasks    []work.Task
}

type boardPage struct {
	pageBase
	HasProject         bool
	Project            identity.Project
	ProjectDescription string
	HasWorkflow        bool
	WorkflowName       string
	WorkflowVersion    int
	Columns            []boardColumn
	TaskCount          int
}

func (h *Handler) handleBoard(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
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
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	project, err := h.resolveOptionalProject(r.Context(), sess, projectID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Board", "board", project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page := boardPage{pageBase: base, HasProject: project != nil}
	if project == nil {
		h.render(w, r, http.StatusOK, "board", page)
		return
	}
	actor := actorFromSession(sess)
	page.Project = *project
	page.ProjectDescription = derefString(project.Description)

	workflow, err := h.deps.Work.GetWorkflow(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		if apperr.IsCode(err, apperr.CodeNotFound) {
			page.HasWorkflow = false
			h.render(w, r, http.StatusOK, "board", page)
			return
		}
		h.renderErr(w, r, sess, err)
		return
	}
	tasks, err := h.deps.Work.ListTasks(r.Context(), actor, sess.OrgID, project.ID, work.TaskFilter{})
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page.HasWorkflow = true
	page.WorkflowName = workflow.Name
	page.WorkflowVersion = workflow.Version
	page.TaskCount = len(tasks)
	byStatus := make(map[string][]work.Task, len(workflow.Definition.States))
	for _, task := range tasks {
		byStatus[task.Status] = append(byStatus[task.Status], task)
	}
	known := make(map[string]bool, len(workflow.Definition.States))
	columns := make([]boardColumn, 0, len(workflow.Definition.States)+1)
	for _, state := range workflow.Definition.States {
		known[state.Name] = true
		col := boardColumn{Name: state.Name, Tasks: byStatus[state.Name]}
		if col.Tasks == nil {
			col.Tasks = []work.Task{}
		}
		if state.WIPLimit != nil {
			col.WIPLabel = "WIP " + strconv.Itoa(*state.WIPLimit)
		}
		columns = append(columns, col)
	}
	var other []work.Task
	for status, list := range byStatus {
		if !known[status] {
			other = append(other, list...)
		}
	}
	if len(other) > 0 {
		sort.SliceStable(other, func(i, j int) bool { return other[i].CreatedAt < other[j].CreatedAt })
		columns = append(columns, boardColumn{Name: "Other", Tasks: other})
	}
	page.Columns = columns
	h.render(w, r, http.StatusOK, "board", page)
}

type taskPage struct {
	pageBase
	HasProject         bool
	Project            identity.Project
	Task               work.Task
	Description        string
	LeaseID            string
	LeaseOwner         string
	LeaseExpiresAt     string
	LeaseActive        bool
	Assignee           string
	ParentTaskID       string
	DueAt              string
	AllowedTransitions []string
	WorkflowName       string
	WorkflowVersion    int
}

func (h *Handler) handleTaskDetail(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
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
	actor := actorFromSession(sess)
	taskID := r.PathValue("task_id")
	task, err := h.deps.Work.GetTask(r.Context(), actor, sess.OrgID, project.ID, taskID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	workflow, err := h.deps.Work.GetWorkflow(r.Context(), actor, sess.OrgID, project.ID)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	base, err := h.buildBase(r, sess, "Task "+task.Title, "board", &project)
	if err != nil {
		h.renderErr(w, r, sess, err)
		return
	}
	page := taskPage{
		pageBase:        base,
		HasProject:      true,
		Project:         project,
		Task:            task,
		Description:     derefString(task.Description),
		LeaseID:         derefString(task.LeaseID),
		LeaseOwner:      derefString(task.LeaseOwner),
		LeaseExpiresAt:  derefString(task.LeaseExpiresAt),
		Assignee:        derefString(task.AssigneePrincipalID),
		ParentTaskID:    derefString(task.ParentTaskID),
		DueAt:           derefString(task.DueAt),
		WorkflowName:    workflow.Name,
		WorkflowVersion: workflow.Version,
	}
	if task.LeaseID != nil && task.LeaseExpiresAt != nil {
		if expires, parseErr := time.Parse(time.RFC3339Nano, *task.LeaseExpiresAt); parseErr == nil {
			page.LeaseActive = h.now().Before(expires.UTC())
		}
	}
	seen := make(map[string]bool)
	for _, tr := range workflow.Definition.Transitions {
		if tr.From == task.Status && !seen[tr.To] {
			seen[tr.To] = true
			page.AllowedTransitions = append(page.AllowedTransitions, tr.To)
		}
	}
	if page.AllowedTransitions == nil {
		page.AllowedTransitions = []string{}
	}
	h.render(w, r, http.StatusOK, "task", page)
}
