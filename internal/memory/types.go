// Package memory implements Corvo's versioned canonical memory with strict
// optimistic concurrency control and its evidence graph.
package memory

import "github.com/ivangsm/corvo/internal/events"

// Actor is the acting principal supplied by callers. It is an alias for
// events.Actor for convenience.
type Actor = events.Actor

// ManifestEntry is a compact summary of a non-archived memory entry.
type ManifestEntry struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	Digest    string `json:"digest"`
	Revision  int    `json:"revision"`
	HeadHash  string `json:"head_hash"`
	UpdatedAt string `json:"updated_at"`
}

// Memory is the current head of a versioned memory key.
type Memory struct {
	ID          string `json:"id"`
	OrgID       string `json:"org_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Key         string `json:"key"`
	Content     string `json:"content"`
	Digest      string `json:"digest"`
	HeadHash    string `json:"head_hash"`
	Revision    int    `json:"revision"`
	Archived    bool   `json:"archived"`
	CreatedBy   string `json:"created_by"`
	UpdatedBy   string `json:"updated_by"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// Revision is one immutable entry in a memory key's hash chain.
type Revision struct {
	ID                string  `json:"id"`
	MemoryID          string  `json:"memory_id"`
	OrgID             string  `json:"org_id"`
	WorkspaceID       string  `json:"workspace_id"`
	ProjectID         string  `json:"project_id"`
	Seq               int     `json:"seq"`
	ParentHash        string  `json:"parent_hash"`
	Hash              string  `json:"hash"`
	Content           string  `json:"content"`
	Digest            string  `json:"digest"`
	Rationale         string  `json:"rationale"`
	AuthorPrincipalID string  `json:"author_principal_id"`
	AuthorKind        string  `json:"author_kind"`
	Forced            bool    `json:"forced"`
	LinksJSON         *string `json:"links_json,omitempty"`
	CreatedAt         string  `json:"created_at"`
}

// LinkInput describes an outgoing evidence edge from a memory anchor.
type LinkInput struct {
	ToKind   string `json:"to_kind"`
	ToRef    string `json:"to_ref"`
	Relation string `json:"relation"`
	Evidence string `json:"evidence"`
}

// StoreInput describes a create, OCC update, or forced overwrite of a memory key.
type StoreInput struct {
	OrgID             string `json:"org_id"`
	WorkspaceID       string `json:"workspace_id"`
	ProjectID         string `json:"project_id"`
	Key               string `json:"key"`
	Content           string `json:"content"`
	Digest            string `json:"digest"`
	Rationale         string `json:"rationale"`
	AuthorPrincipalID string `json:"author_principal_id"`
	AuthorKind        string `json:"author_kind"`
	Forced            bool   `json:"forced"`
	// SkipRedaction stores content, rationale, and link evidence verbatim for
	// trusted documentation ingestion. It is opt-in and never silently bypasses
	// redaction for normal writes.
	SkipRedaction      bool        `json:"skip_redaction,omitempty"`
	ExpectedParentHash *string     `json:"expected_parent_hash,omitempty"`
	Links              []LinkInput `json:"links,omitempty"`
}

// StoreResult returns the current memory head, the appended revision, and the
// effective active outgoing edges from the memory anchor.
type StoreResult struct {
	Memory   Memory   `json:"memory"`
	Revision Revision `json:"revision"`
	Created  bool     `json:"created"`
	Links    []Edge   `json:"links"`
	// Redacted reports whether secret redaction changed content, rationale, or
	// link evidence during this write.
	Redacted bool `json:"redacted"`
}

// Anchor identifies a graph node within a project.
type Anchor struct {
	ID          string  `json:"id"`
	OrgID       string  `json:"org_id"`
	WorkspaceID string  `json:"workspace_id"`
	ProjectID   string  `json:"project_id"`
	Kind        string  `json:"kind"`
	Ref         string  `json:"ref"`
	Label       *string `json:"label,omitempty"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

// Edge is an active or retired evidence edge between two anchors.
type Edge struct {
	ID           string `json:"id"`
	OrgID        string `json:"org_id"`
	WorkspaceID  string `json:"workspace_id"`
	ProjectID    string `json:"project_id"`
	FromAnchorID string `json:"from_anchor_id"`
	ToAnchorID   string `json:"to_anchor_id"`
	Relation     string `json:"relation"`
	Evidence     string `json:"evidence"`
	Source       string `json:"source"`
	Active       bool   `json:"active"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// AnchorRef identifies an anchor by its scoped kind and ref.
type AnchorRef struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// GraphResult is the result of a bounded, deduplicated graph traversal.
type GraphResult struct {
	Start AnchorRef `json:"start"`
	Nodes []Anchor  `json:"nodes"`
	Edges []Edge    `json:"edges"`
}
