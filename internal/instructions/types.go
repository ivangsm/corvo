// Package instructions implements Corvo's prioritized instructions, separated
// from memory, with org/workspace/project scope, immutable revision snapshots,
// expiry, deterministic precedence for effective instruction listing, and
// per-principal acknowledgements. Every mutation writes its domain rows together
// with audit and outbox events in one SurrealDB transaction.
package instructions

import "time"

// Priority is the fixed precedence level of an instruction.
type Priority string

const (
	PriorityCritical Priority = "critical"
	PriorityHigh     Priority = "high"
	PriorityNormal   Priority = "normal"
	PriorityLow      Priority = "low"
)

// Scope is the applicability boundary of an instruction.
type Scope string

const (
	ScopeOrg       Scope = "org"
	ScopeWorkspace Scope = "workspace"
	ScopeProject   Scope = "project"
)

// Instruction is the current head of a versioned instruction.
type Instruction struct {
	ID          string   `json:"id"`
	OrgID       string   `json:"org_id"`
	WorkspaceID *string  `json:"workspace_id,omitempty"`
	ProjectID   *string  `json:"project_id,omitempty"`
	Scope       Scope    `json:"scope"`
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	Priority    Priority `json:"priority"`
	Status      string   `json:"status"`
	Version     int      `json:"version"`
	ExpiresAt   *string  `json:"expires_at,omitempty"`
	CreatedBy   string   `json:"created_by"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// CreateInstructionInput describes instruction creation. Blank Priority
// defaults to PriorityNormal. ExpiresAt is optional.
type CreateInstructionInput struct {
	OrgID       string
	WorkspaceID string
	ProjectID   string
	Scope       Scope
	Title       string
	Body        string
	Priority    Priority
	ExpiresAt   *time.Time
}

// EffectiveInstruction is one applicable instruction with its precedence rank
// (1 is highest) and a plain-text explanation of the precedence factors.
type EffectiveInstruction struct {
	Instruction    Instruction `json:"instruction"`
	PrecedenceRank int         `json:"precedence_rank"`
	Reason         string      `json:"reason"`
}

// Acknowledgement records that a principal acknowledged one instruction
// version.
type Acknowledgement struct {
	ID             string `json:"id"`
	OrgID          string `json:"org_id"`
	InstructionID  string `json:"instruction_id"`
	PrincipalID    string `json:"principal_id"`
	Version        int    `json:"version"`
	AcknowledgedAt string `json:"acknowledged_at"`
}
