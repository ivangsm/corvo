// Package governance implements Corvo's durable conflict records and
// destructive-action confirmation/review records. Corvo authenticates
// principals and isolates tenants but does not enforce LLM tool permissions;
// these records capture who asked, what conflicted or was requested, which
// policy floor applied, who decided or reviewed, and why, with audit and
// outbox events written in the same transaction as every mutation.
package governance

import "time"

// ConflictContender is one side of a recorded conflict.
type ConflictContender struct {
	Source      string `json:"source"`
	Scope       string `json:"scope"`
	Author      string `json:"author"`
	Consequence string `json:"consequence"`
}

// ConflictRecord is a durable record of a conflict between memory, instruction,
// feedback, or policy contenders.
type ConflictRecord struct {
	ID                         string              `json:"id"`
	OrgID                      string              `json:"org_id"`
	WorkspaceID                *string             `json:"workspace_id,omitempty"`
	ProjectID                  *string             `json:"project_id,omitempty"`
	Kind                       string              `json:"kind"`
	Scope                      string              `json:"scope"`
	Contenders                 []ConflictContender `json:"contenders"`
	RequesterPrincipalID       string              `json:"requester_principal_id"`
	RequesterKind              string              `json:"requester_kind"`
	Automated                  bool                `json:"automated"`
	State                      string              `json:"state"`
	PolicyFloorApplied         string              `json:"policy_floor_applied"`
	ResolutionActorPrincipalID *string             `json:"resolution_actor_principal_id,omitempty"`
	ResolutionReason           *string             `json:"resolution_reason,omitempty"`
	ResolvedAt                 *string             `json:"resolved_at,omitempty"`
	Deadline                   *string             `json:"deadline,omitempty"`
	CreatedAt                  string              `json:"created_at"`
	UpdatedAt                  string              `json:"updated_at"`
}

// OpenConflictInput describes a conflict record to open. Initial state is
// always "open".
type OpenConflictInput struct {
	OrgID                string
	WorkspaceID          string
	ProjectID            string
	Kind                 string
	Scope                string
	Contenders           []ConflictContender
	RequesterPrincipalID string
	RequesterKind        string
	Automated            bool
	PolicyFloorApplied   string
	Deadline             *time.Time
}

// ResolveConflictInput resolves a pending conflict. State must be one of
// resolved_by_user, auto_resolved_requester, or expired_blocked.
type ResolveConflictInput struct {
	OrgID                      string
	ConflictID                 string
	ResolutionActorPrincipalID string
	ResolutionReason           string
	State                      string
}

// ConfirmationRecord is a durable destructive-action confirmation or
// post-hoc review record.
type ConfirmationRecord struct {
	ID                     string  `json:"id"`
	OrgID                  string  `json:"org_id"`
	WorkspaceID            *string `json:"workspace_id,omitempty"`
	ProjectID              *string `json:"project_id,omitempty"`
	ActionType             string  `json:"action_type"`
	ActionDigest           string  `json:"action_digest"`
	TargetType             string  `json:"target_type"`
	TargetID               string  `json:"target_id"`
	TargetVersion          string  `json:"target_version"`
	RequesterPrincipalID   string  `json:"requester_principal_id"`
	RequesterKind          string  `json:"requester_kind"`
	ExecutionMode          string  `json:"execution_mode"`
	ModeSource             string  `json:"mode_source"`
	State                  string  `json:"state"`
	RequiresBlocking       bool    `json:"requires_blocking"`
	ApproverPrincipalID    *string `json:"approver_principal_id,omitempty"`
	DecidedAt              *string `json:"decided_at,omitempty"`
	ExpiresAt              *string `json:"expires_at,omitempty"`
	ReviewState            *string `json:"review_state,omitempty"`
	ReviewActorPrincipalID *string `json:"review_actor_principal_id,omitempty"`
	ReviewNotes            *string `json:"review_notes,omitempty"`
	CreatedAt              string  `json:"created_at"`
	UpdatedAt              string  `json:"updated_at"`
}

// RequestDestructiveInput describes a destructive action to confirm or record
// for later review. ExecutionMode is normalized with
// agentmeta.NormalizeExecutionMode. ModeSource is "declared" (default when
// blank) or "verified".
type RequestDestructiveInput struct {
	OrgID                string
	WorkspaceID          string
	ProjectID            string
	ActionType           string
	ActionDigest         string
	TargetType           string
	TargetID             string
	TargetVersion        string
	RequesterPrincipalID string
	RequesterKind        string
	ExecutionMode        string
	ModeSource           string
	ExpiresAt            *time.Time
}

// DecideConfirmationInput approves or denies a blocking confirmation. The
// approver principal must differ from the requester.
type DecideConfirmationInput struct {
	OrgID               string
	ConfirmationID      string
	ApproverPrincipalID string
	Approve             bool
	Reason              string
}

// ReviewConfirmationInput reviews a non-blocking recorded action.
type ReviewConfirmationInput struct {
	OrgID               string
	ConfirmationID      string
	ReviewerPrincipalID string
	Notes               string
}
