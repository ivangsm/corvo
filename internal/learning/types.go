package learning

import "time"

// CaptureEvent is a structured, redacted observation captured at an explicit
// point in the system. It is not canonical memory.
type CaptureEvent struct {
	ID           string  `json:"id"`
	OrgID        string  `json:"org_id"`
	WorkspaceID  *string `json:"workspace_id,omitempty"`
	ProjectID    *string `json:"project_id,omitempty"`
	Source       string  `json:"source"`
	Kind         string  `json:"kind"`
	Summary      string  `json:"summary"`
	Content      string  `json:"content"`
	DedupeHash   string  `json:"dedupe_hash"`
	Status       string  `json:"status"`
	MetadataJSON *string `json:"metadata_json,omitempty"`
	CreatedBy    string  `json:"created_by"`
	CreatedAt    string  `json:"created_at"`
}

// RecordCaptureInput describes a structured capture observation. Content,
// summary, and metadata string values are redacted before persistence. The
// action is attributed to the caller's events.Actor.
type RecordCaptureInput struct {
	OrgID       string         `json:"org_id"`
	WorkspaceID string         `json:"workspace_id,omitempty"`
	ProjectID   string         `json:"project_id,omitempty"`
	Source      string         `json:"source"`
	Kind        string         `json:"kind"`
	Summary     string         `json:"summary"`
	Content     string         `json:"content"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// RecordCaptureResult reports the stored event, whether an existing event in
// the rolling 24-hour dedupe window was returned instead of inserting a new
// one, and whether redaction changed any input value.
type RecordCaptureResult struct {
	Event        CaptureEvent `json:"event"`
	Deduplicated bool         `json:"deduplicated"`
	Redacted     bool         `json:"redacted"`
}

// FeedbackRecord is an explicit review outcome for a target.
type FeedbackRecord struct {
	ID               string  `json:"id"`
	OrgID            string  `json:"org_id"`
	WorkspaceID      *string `json:"workspace_id,omitempty"`
	ProjectID        *string `json:"project_id,omitempty"`
	TargetType       string  `json:"target_type"`
	TargetID         string  `json:"target_id"`
	ActorPrincipalID string  `json:"actor_principal_id"`
	ActorKind        string  `json:"actor_kind"`
	Outcome          string  `json:"outcome"`
	Note             string  `json:"note"`
	CreatedAt        string  `json:"created_at"`
}

// RecordFeedbackInput describes an explicit accepted/rejected/corrected
// review. The actor from events.Actor is recorded as the reviewer.
type RecordFeedbackInput struct {
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	TargetType  string `json:"target_type"`
	TargetID    string `json:"target_id"`
	Outcome     string `json:"outcome"`
	Note        string `json:"note,omitempty"`
}

// MistakeRecord is an explicit, scoped mistake report with root cause,
// correction, recurrence trigger, verification, and lifecycle status.
type MistakeRecord struct {
	ID                    string  `json:"id"`
	OrgID                 string  `json:"org_id"`
	WorkspaceID           *string `json:"workspace_id,omitempty"`
	ProjectID             *string `json:"project_id,omitempty"`
	TaskID                *string `json:"task_id,omitempty"`
	RunID                 *string `json:"run_id,omitempty"`
	ReportedByPrincipalID string  `json:"reported_by_principal_id"`
	ReportedByKind        string  `json:"reported_by_kind"`
	RootCause             string  `json:"root_cause"`
	Correction            string  `json:"correction"`
	RecurrenceTrigger     string  `json:"recurrence_trigger"`
	Verification          string  `json:"verification"`
	Status                string  `json:"status"`
	Scope                 string  `json:"scope"`
	CreatedAt             string  `json:"created_at"`
	UpdatedAt             string  `json:"updated_at"`
}

// RecordMistakeInput describes a mistake report. Blank Scope defaults to
// "project". Scope rules: project requires ProjectID, workspace requires
// WorkspaceID, and org requires only OrgID.
type RecordMistakeInput struct {
	OrgID             string `json:"org_id"`
	WorkspaceID       string `json:"workspace_id,omitempty"`
	ProjectID         string `json:"project_id,omitempty"`
	TaskID            string `json:"task_id,omitempty"`
	RunID             string `json:"run_id,omitempty"`
	RootCause         string `json:"root_cause"`
	Correction        string `json:"correction"`
	RecurrenceTrigger string `json:"recurrence_trigger"`
	Verification      string `json:"verification"`
	Scope             string `json:"scope,omitempty"`
}

// UpdateMistakeStatusInput describes a mistake status transition.
type UpdateMistakeStatusInput struct {
	OrgID     string `json:"org_id"`
	MistakeID string `json:"mistake_id"`
	Status    string `json:"status"`
}

// Lesson is a reviewable lesson candidate. It is never canonical memory; only
// approved active lessons are returned by ListActiveLessons.
type Lesson struct {
	ID           string  `json:"id"`
	OrgID        string  `json:"org_id"`
	WorkspaceID  *string `json:"workspace_id,omitempty"`
	ProjectID    *string `json:"project_id,omitempty"`
	Title        string  `json:"title"`
	Rule         string  `json:"rule"`
	Condition    string  `json:"condition"`
	Scope        string  `json:"scope"`
	Status       string  `json:"status"`
	ProposedBy   string  `json:"proposed_by"`
	EvidenceJSON string  `json:"evidence_json"`
	ReviewedBy   *string `json:"reviewed_by,omitempty"`
	ReviewNote   *string `json:"review_note,omitempty"`
	ExpiresAt    *string `json:"expires_at,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

// ProposeLessonInput describes a lesson candidate proposal. Evidence must
// contain at least one nonblank reference. Blank Scope defaults to "project".
type ProposeLessonInput struct {
	OrgID       string     `json:"org_id"`
	WorkspaceID string     `json:"workspace_id,omitempty"`
	ProjectID   string     `json:"project_id,omitempty"`
	Title       string     `json:"title"`
	Rule        string     `json:"rule"`
	Condition   string     `json:"condition"`
	Scope       string     `json:"scope,omitempty"`
	Evidence    []string   `json:"evidence"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

// ReviewLessonInput describes an explicit approve/reject decision for a
// proposed lesson. Decision must be "approve" or "reject".
type ReviewLessonInput struct {
	OrgID    string `json:"org_id"`
	LessonID string `json:"lesson_id"`
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
}
