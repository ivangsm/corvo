package work

import "time"

// StateDef describes one workflow state. WIPLimit, when non-nil, bounds the
// number of tasks in the project that may occupy the state at once.
type StateDef struct {
	Name     string `json:"name"`
	WIPLimit *int   `json:"wip_limit,omitempty"`
}

// TransitionDef describes one allowed directed state change.
type TransitionDef struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// WorkflowDefinition is the validated state machine stored for a workflow
// version. Self transitions and duplicate transitions are rejected.
type WorkflowDefinition struct {
	InitialState string          `json:"initial_state"`
	States       []StateDef      `json:"states"`
	Transitions  []TransitionDef `json:"transitions"`
}

// Workflow is the current definition of the single workflow belonging to a
// project. Version increments on every update and each version is retained as
// an immutable workflow_version snapshot.
type Workflow struct {
	ID          string             `json:"id"`
	OrgID       string             `json:"org_id"`
	WorkspaceID string             `json:"workspace_id"`
	ProjectID   string             `json:"project_id"`
	Name        string             `json:"name"`
	Version     int                `json:"version"`
	Definition  WorkflowDefinition `json:"definition"`
	CreatedAt   string             `json:"created_at"`
	UpdatedAt   string             `json:"updated_at"`
}

// Task is a unit of project work. Tasks capture their workflow_id and
// workflow_version at creation so later workflow updates do not alter the
// state machine applied to in-flight tasks.
type Task struct {
	ID                  string   `json:"id"`
	OrgID               string   `json:"org_id"`
	WorkspaceID         string   `json:"workspace_id"`
	ProjectID           string   `json:"project_id"`
	WorkflowID          string   `json:"workflow_id"`
	WorkflowVersion     int      `json:"workflow_version"`
	Title               string   `json:"title"`
	Description         *string  `json:"description,omitempty"`
	Status              string   `json:"status"`
	Priority            int      `json:"priority"`
	Position            int      `json:"position"`
	StartDate           *string  `json:"start_date,omitempty"`
	TimeEstimateSeconds int      `json:"time_estimate_seconds"`
	SprintPoints        int      `json:"sprint_points"`
	Tags                []string `json:"tags"`
	ParentTaskID        *string  `json:"parent_task_id,omitempty"`
	AssigneePrincipalID *string  `json:"assignee_principal_id,omitempty"`
	DueAt               *string  `json:"due_at,omitempty"`
	LeaseID             *string  `json:"lease_id,omitempty"`
	LeaseOwner          *string  `json:"lease_owner,omitempty"`
	LeaseExpiresAt      *string  `json:"lease_expires_at,omitempty"`
	Attempts            int      `json:"attempts"`
	CreatedBy           string   `json:"created_by"`
	CreatedAt           string   `json:"created_at"`
	UpdatedAt           string   `json:"updated_at"`
}

// CreateTaskInput describes task creation. Blank WorkspaceID defaults to the
// project's workspace; a nonblank value must match it. Blank ParentTaskID and
// AssigneePrincipalID are stored as NONE.
type CreateTaskInput struct {
	OrgID               string     `json:"org_id"`
	WorkspaceID         string     `json:"workspace_id"`
	ProjectID           string     `json:"project_id"`
	Title               string     `json:"title"`
	Description         string     `json:"description"`
	Priority            int        `json:"priority"`
	ParentTaskID        string     `json:"parent_task_id"`
	AssigneePrincipalID string     `json:"assignee_principal_id"`
	DueAt               *time.Time `json:"due_at,omitempty"`
}

// TaskPosition is one entry in a manual task reorder request.
type TaskPosition struct {
	TaskID   string `json:"task_id"`
	Position int    `json:"position"`
}

// ReorderTasksInput describes a batch update of task positions within a
// project. Positions are opaque ordering keys interpreted by list views.
type ReorderTasksInput struct {
	OrgID       string         `json:"org_id"`
	WorkspaceID string         `json:"workspace_id"`
	ProjectID   string         `json:"project_id"`
	Items       []TaskPosition `json:"items"`
}

// UpdateTaskInput describes a partial update of mutable task detail fields.
// Nil pointers leave the current value untouched; empty strings clear nullable
// string fields (description, assignee_principal_id, due_at, start_date).
type UpdateTaskInput struct {
	OrgID               string    `json:"org_id"`
	WorkspaceID         string    `json:"workspace_id"`
	ProjectID           string    `json:"project_id"`
	TaskID              string    `json:"task_id"`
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

// TaskComment is a comment attached to a task.
type TaskComment struct {
	ID                string `json:"id"`
	OrgID             string `json:"org_id"`
	WorkspaceID       string `json:"workspace_id"`
	ProjectID         string `json:"project_id"`
	TaskID            string `json:"task_id"`
	AuthorPrincipalID string `json:"author_principal_id"`
	AuthorKind        string `json:"author_kind"`
	Body              string `json:"body"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

// TaskActivity is a read-only audit projection for the task activity feed.
type TaskActivity struct {
	ID               string `json:"id"`
	TaskID           string `json:"task_id"`
	Action           string `json:"action"`
	ActorPrincipalID string `json:"actor_principal_id"`
	ActorKind        string `json:"actor_kind"`
	MetadataJSON     string `json:"metadata_json"`
	CreatedAt        string `json:"created_at"`
}

// TaskTag is a project-scoped tag definition with a persistent color.
type TaskTag struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// CreateTaskTagInput describes a new tag definition in a project.
type CreateTaskTagInput struct {
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
}

// UpdateTaskTagInput describes a partial update of a project tag. Nil fields
// keep the current value; names are unique within the project.
type UpdateTaskTagInput struct {
	OrgID       string  `json:"org_id"`
	WorkspaceID string  `json:"workspace_id"`
	ProjectID   string  `json:"project_id"`
	TagID       string  `json:"tag_id"`
	Name        *string `json:"name,omitempty"`
	Color       *string `json:"color,omitempty"`
}

// TaskFilter restricts ListTasks. Empty fields impose no restriction. Limit is
// optional; zero or negative uses the service default maximum page size.
type TaskFilter struct {
	Status              string `json:"status"`
	AssigneePrincipalID string `json:"assignee_principal_id"`
	ParentTaskID        string `json:"parent_task_id"`
	Limit               int    `json:"-"`
}

// ClaimInput describes a lease claim. An empty TaskID claims the highest
// priority, oldest claimable non-terminal task in the project.
type ClaimInput struct {
	OrgID       string        `json:"org_id"`
	WorkspaceID string        `json:"workspace_id"`
	ProjectID   string        `json:"project_id"`
	TaskID      string        `json:"task_id"`
	LeaseTTL    time.Duration `json:"lease_ttl"`
}

// HandoffInput describes a handoff record. Complete requires ToStatus and
// atomically performs the workflow transition, enforces WIP, and clears the
// lease. Evidence must contain at least one nonblank string.
type HandoffInput struct {
	OrgID       string   `json:"org_id"`
	WorkspaceID string   `json:"workspace_id"`
	ProjectID   string   `json:"project_id"`
	TaskID      string   `json:"task_id"`
	LeaseID     string   `json:"lease_id"`
	Outcome     string   `json:"outcome"`
	Summary     string   `json:"summary"`
	Evidence    []string `json:"evidence"`
	Complete    bool     `json:"complete"`
	ToStatus    string   `json:"to_status"`
}

// Handoff is an immutable handoff record attached to a task and lease.
type Handoff struct {
	ID                string   `json:"id"`
	OrgID             string   `json:"org_id"`
	WorkspaceID       string   `json:"workspace_id"`
	ProjectID         string   `json:"project_id"`
	TaskID            string   `json:"task_id"`
	LeaseID           string   `json:"lease_id"`
	AuthorPrincipalID string   `json:"author_principal_id"`
	Outcome           string   `json:"outcome"`
	Summary           string   `json:"summary"`
	Evidence          []string `json:"evidence"`
	CreatedAt         string   `json:"created_at"`
}

// TimeEntryInput describes a manual time entry. DurationSeconds must be
// positive. If StartedAt is nil, StartedAt and EndedAt are both set to the
// current server time; otherwise the entry starts at StartedAt and ends
// DurationSeconds later.
type TimeEntryInput struct {
	OrgID           string     `json:"org_id"`
	WorkspaceID     string     `json:"workspace_id"`
	ProjectID       string     `json:"project_id"`
	TaskID          string     `json:"task_id"`
	DurationSeconds int        `json:"duration_seconds"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	Notes           string     `json:"notes"`
}

// TimerInput describes starting a live timer for the acting principal.
type TimerInput struct {
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	TaskID      string `json:"task_id"`
	Notes       string `json:"notes"`
}

// TimeEntry is one tracked time record. Timer entries start with EndedAt nil
// and DurationSeconds zero; StopTimer closes them with server-generated time.
type TimeEntry struct {
	ID               string  `json:"id"`
	OrgID            string  `json:"org_id"`
	WorkspaceID      string  `json:"workspace_id"`
	ProjectID        string  `json:"project_id"`
	TaskID           *string `json:"task_id,omitempty"`
	ActorPrincipalID string  `json:"actor_principal_id"`
	ActorKind        string  `json:"actor_kind"`
	Source           string  `json:"source"`
	StartedAt        string  `json:"started_at"`
	EndedAt          *string `json:"ended_at,omitempty"`
	DurationSeconds  int     `json:"duration_seconds"`
	Notes            *string `json:"notes,omitempty"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

// ProjectStats is a fixed, derived statistics projection over persisted tasks,
// transitions, handoffs and time entries. No counter rows are stored.
//
// TasksByStatus and TasksByPriority are non-nil maps keyed by observed status
// and by the decimal string form of each observed priority respectively. Claimed
// tasks have an active lease (expires_at > now); stuck lease tasks have a
// lease_id whose expiry is missing or <= now. Tracked seconds are sums over
// time_entry.duration_seconds grouped by actor_kind. AvgCycleSeconds is the
// mean number of seconds from task creation to the first transition into a
// terminal state (non-initial state with no outgoing transitions in the
// task's workflow version), or 0 when no task has completed.
type ProjectStats struct {
	ProjectID           string         `json:"project_id"`
	TasksTotal          int            `json:"tasks_total"`
	TasksByStatus       map[string]int `json:"tasks_by_status"`
	TasksByPriority     map[string]int `json:"tasks_by_priority"`
	ClaimedTasks        int            `json:"claimed_tasks"`
	StuckLeaseTasks     int            `json:"stuck_lease_tasks"`
	TrackedSecondsHuman int            `json:"tracked_seconds_human"`
	TrackedSecondsAgent int            `json:"tracked_seconds_agent"`
	HandoffsTotal       int            `json:"handoffs_total"`
	TransitionsTotal    int            `json:"transitions_total"`
	AvgCycleSeconds     float64        `json:"avg_cycle_seconds"`
}
