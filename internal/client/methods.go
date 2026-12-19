package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/ivangsm/corvo/internal/events"
)

// BootstrapRequest is the payload for POST /v1/bootstrap.
type BootstrapRequest struct {
	OrganizationName string `json:"organization_name"`
	OwnerDisplayName string `json:"owner_display_name"`
	OwnerEmail       string `json:"owner_email"`
}

// BootstrapResponse preserves the bootstrap result object
// (organization, owner, token) returned by POST /v1/bootstrap.
type BootstrapResponse map[string]any

// Health calls GET /healthz.
func (c *Client) Health(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/healthz", nil, nil, &out)
	return out, err
}

// Ready calls GET /readyz.
func (c *Client) Ready(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/readyz", nil, nil, &out)
	return out, err
}

// Bootstrap calls POST /v1/bootstrap using the configured BootstrapToken.
func (c *Client) Bootstrap(ctx context.Context, req BootstrapRequest) (BootstrapResponse, error) {
	_, data, err := c.do(ctx, http.MethodPost, "/v1/bootstrap", nil, req, c.bootstrapToken)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return BootstrapResponse{}, nil
	}
	var out BootstrapResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("client: decode bootstrap response: %w", err)
	}
	if out == nil {
		out = BootstrapResponse{}
	}
	return out, nil
}

// Me calls GET /v1/me.
func (c *Client) Me(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/me", nil, nil, &out)
	return out, err
}

// CreateWorkspace calls POST /v1/workspaces.
func (c *Client) CreateWorkspace(ctx context.Context, name string) (map[string]any, error) {
	body := map[string]any{"name": name}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/workspaces", nil, body, &out)
	return out, err
}

// ListWorkspaces calls GET /v1/workspaces with optional query parameters
// (limit).
func (c *Client) ListWorkspaces(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/workspaces", nonEmpty(params), "workspaces")
}

// CreateProject calls POST /v1/projects.
func (c *Client) CreateProject(ctx context.Context, workspaceID, name, description string) (map[string]any, error) {
	body := map[string]any{
		"workspace_id": workspaceID,
		"name":         name,
	}
	if description != "" {
		body["description"] = description
	}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects", nil, body, &out)
	return out, err
}

// ListProjects calls GET /v1/projects, optionally filtered by workspaceID.
func (c *Client) ListProjects(ctx context.Context, workspaceID string) ([]map[string]any, error) {
	query := url.Values{}
	if workspaceID != "" {
		query.Set("workspace_id", workspaceID)
	}
	return c.getList(ctx, "/v1/projects", nonEmpty(query), "projects")
}

// CreatePrincipal calls POST /v1/principals.
func (c *Client) CreatePrincipal(ctx context.Context, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/principals", nil, body, &out)
	return out, err
}

// ListPrincipalsResponse is the GET /v1/principals envelope: principals are at
// the root alongside their agent_profiles.
type ListPrincipalsResponse struct {
	Principals    []map[string]any `json:"principals"`
	AgentProfiles []map[string]any `json:"agent_profiles"`
}

// ListPrincipals calls GET /v1/principals with optional query parameters
// (limit) and preserves the root agent_profiles collection.
func (c *Client) ListPrincipals(ctx context.Context, params url.Values) (ListPrincipalsResponse, error) {
	var out ListPrincipalsResponse
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/principals", nonEmpty(params), nil, &out)
	if err != nil {
		return ListPrincipalsResponse{}, err
	}
	if out.Principals == nil {
		out.Principals = []map[string]any{}
	}
	if out.AgentProfiles == nil {
		out.AgentProfiles = []map[string]any{}
	}
	return out, nil
}

// IssueToken calls POST /v1/principals/{principal_id}/tokens without scopes.
func (c *Client) IssueToken(ctx context.Context, principalID, label string, expiresAt *time.Time) (map[string]any, error) {
	return c.IssueTokenWithScopes(ctx, principalID, label, expiresAt, nil)
}

// IssueTokenWithScopes calls POST /v1/principals/{principal_id}/tokens with
// optional workspace/project access scopes.
func (c *Client) IssueTokenWithScopes(ctx context.Context, principalID, label string, expiresAt *time.Time, scopes []events.TokenScope) (map[string]any, error) {
	body := map[string]any{"label": label}
	if expiresAt != nil {
		body["expires_at"] = expiresAt.Format(time.RFC3339Nano)
	}
	if len(scopes) > 0 {
		body["scopes"] = scopes
	}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/principals/"+seg(principalID)+"/tokens", nil, body, &out)
	return out, err
}

// UpdateTokenScopes calls PUT /v1/tokens/{token_id}/scopes and returns the
// updated token metadata.
func (c *Client) UpdateTokenScopes(ctx context.Context, tokenID string, scopes []events.TokenScope) (map[string]any, error) {
	if scopes == nil {
		scopes = []events.TokenScope{}
	}
	body := map[string]any{"scopes": scopes}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPut, "/v1/tokens/"+seg(tokenID)+"/scopes", nil, body, &out)
	return out, err
}

// RevokeToken calls DELETE /v1/tokens/{token_id}.
func (c *Client) RevokeToken(ctx context.Context, tokenID string) error {
	_, err := c.requestJSON(ctx, http.MethodDelete, "/v1/tokens/"+seg(tokenID), nil, nil, nil)
	return err
}

// ListTokens calls GET /v1/tokens with optional query parameters (limit).
func (c *Client) ListTokens(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/tokens", nonEmpty(params), "tokens")
}

// StoreMemory calls POST /v1/projects/{project_id}/memories and returns the
// response status (201 on create, 200 on update) along with the decoded result.
func (c *Client) StoreMemory(ctx context.Context, projectID string, body map[string]any) (int, map[string]any, error) {
	var out map[string]any
	status, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/memories", nil, body, &out)
	if err != nil {
		return status, nil, err
	}
	return status, out, nil
}

// ListManifest calls GET /v1/projects/{project_id}/memories.
func (c *Client) ListManifest(ctx context.Context, projectID string) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/projects/"+seg(projectID)+"/memories", nil, "memories")
}

// GetMemory calls GET /v1/projects/{project_id}/memories/by-key?key=...
func (c *Client) GetMemory(ctx context.Context, projectID, key string) (map[string]any, error) {
	query := url.Values{"key": {key}}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/projects/"+seg(projectID)+"/memories/by-key", nonEmpty(query), nil, &out)
	return out, err
}

// MemoryHistory calls GET /v1/projects/{project_id}/memories/history?key=...
func (c *Client) MemoryHistory(ctx context.Context, projectID, key string) ([]map[string]any, error) {
	query := url.Values{"key": {key}}
	return c.getList(ctx, "/v1/projects/"+seg(projectID)+"/memories/history", nonEmpty(query), "revisions")
}

// ArchiveMemory calls POST /v1/projects/{project_id}/memories/archive.
func (c *Client) ArchiveMemory(ctx context.Context, projectID, key, reason string) (map[string]any, error) {
	body := map[string]any{"key": key, "reason": reason}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/memories/archive", nil, body, &out)
	return out, err
}

// RestoreMemory calls POST /v1/projects/{project_id}/memories/restore.
func (c *Client) RestoreMemory(ctx context.Context, projectID, key string) (map[string]any, error) {
	body := map[string]any{"key": key}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/memories/restore", nil, body, &out)
	return out, err
}

// IndexMemory calls POST /v1/projects/{project_id}/memories/index.
func (c *Client) IndexMemory(ctx context.Context, projectID, key string) (map[string]any, error) {
	body := map[string]any{"key": key}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/memories/index", nil, body, &out)
	return out, err
}

// LinkEdge calls POST /v1/projects/{project_id}/graph/edges.
func (c *Client) LinkEdge(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/graph/edges", nil, body, &out)
	return out, err
}

// RetireEdge calls DELETE /v1/projects/{project_id}/graph/edges/{edge_id}.
func (c *Client) RetireEdge(ctx context.Context, projectID, edgeID string) error {
	_, err := c.requestJSON(ctx, http.MethodDelete, "/v1/projects/"+seg(projectID)+"/graph/edges/"+seg(edgeID), nil, nil, nil)
	return err
}

// TraverseGraph calls GET /v1/projects/{project_id}/graph/traverse with params.
func (c *Client) TraverseGraph(ctx context.Context, projectID string, params url.Values) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/projects/"+seg(projectID)+"/graph/traverse", nonEmpty(params), nil, &out)
	return out, err
}

// Search calls POST /v1/projects/{project_id}/search.
func (c *Client) Search(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/search", nil, body, &out)
	return out, err
}

// Context calls POST /v1/projects/{project_id}/context.
func (c *Client) Context(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/context", nil, body, &out)
	return out, err
}

// UpsertWorkflow calls PUT /v1/projects/{project_id}/workflow.
func (c *Client) UpsertWorkflow(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPut, "/v1/projects/"+seg(projectID)+"/workflow", nil, body, &out)
	return out, err
}

// GetWorkflow calls GET /v1/projects/{project_id}/workflow.
func (c *Client) GetWorkflow(ctx context.Context, projectID string) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/projects/"+seg(projectID)+"/workflow", nil, nil, &out)
	return out, err
}

// CreateTask calls POST /v1/projects/{project_id}/tasks.
func (c *Client) CreateTask(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/tasks", nil, body, &out)
	return out, err
}

// ListTasks calls GET /v1/projects/{project_id}/tasks with params.
func (c *Client) ListTasks(ctx context.Context, projectID string, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/projects/"+seg(projectID)+"/tasks", nonEmpty(params), "tasks")
}

// GetTask calls GET /v1/projects/{project_id}/tasks/{task_id}.
func (c *Client) GetTask(ctx context.Context, projectID, taskID string) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/projects/"+seg(projectID)+"/tasks/"+seg(taskID), nil, nil, &out)
	return out, err
}

// ClaimTask calls POST /v1/projects/{project_id}/tasks/claim.
func (c *Client) ClaimTask(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/tasks/claim", nil, body, &out)
	return out, err
}

// RenewLease calls POST /v1/projects/{project_id}/tasks/{task_id}/lease/renew.
func (c *Client) RenewLease(ctx context.Context, projectID, taskID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/tasks/"+seg(taskID)+"/lease/renew", nil, body, &out)
	return out, err
}

// TransitionTask calls POST /v1/projects/{project_id}/tasks/{task_id}/transition.
func (c *Client) TransitionTask(ctx context.Context, projectID, taskID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/tasks/"+seg(taskID)+"/transition", nil, body, &out)
	return out, err
}

// RecordHandoff calls POST /v1/projects/{project_id}/tasks/{task_id}/handoffs.
func (c *Client) RecordHandoff(ctx context.Context, projectID, taskID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/tasks/"+seg(taskID)+"/handoffs", nil, body, &out)
	return out, err
}

// AddTimeEntry calls POST /v1/projects/{project_id}/time-entries.
func (c *Client) AddTimeEntry(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/time-entries", nil, body, &out)
	return out, err
}

// StartTimer calls POST /v1/projects/{project_id}/timers/start.
func (c *Client) StartTimer(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/timers/start", nil, body, &out)
	return out, err
}

// StopTimer calls POST /v1/projects/{project_id}/timers/{entry_id}/stop.
func (c *Client) StopTimer(ctx context.Context, projectID, entryID string) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/timers/"+seg(entryID)+"/stop", nil, nil, &out)
	return out, err
}

// ProjectStats calls GET /v1/projects/{project_id}/stats.
func (c *Client) ProjectStats(ctx context.Context, projectID string) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/projects/"+seg(projectID)+"/stats", nil, nil, &out)
	return out, err
}

// CreateInstruction calls POST /v1/instructions.
func (c *Client) CreateInstruction(ctx context.Context, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/instructions", nil, body, &out)
	return out, err
}

// UpdateInstruction calls PUT /v1/instructions/{instruction_id}.
func (c *Client) UpdateInstruction(ctx context.Context, instructionID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPut, "/v1/instructions/"+seg(instructionID), nil, body, &out)
	return out, err
}

// ListEffectiveInstructions calls GET /v1/instructions/effective.
func (c *Client) ListEffectiveInstructions(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/instructions/effective", nonEmpty(params), "instructions")
}

// AckInstruction calls POST /v1/instructions/{instruction_id}/ack.
func (c *Client) AckInstruction(ctx context.Context, instructionID string) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/instructions/"+seg(instructionID)+"/ack", nil, nil, &out)
	return out, err
}

// OpenConflict calls POST /v1/conflicts.
func (c *Client) OpenConflict(ctx context.Context, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/conflicts", nil, body, &out)
	return out, err
}

// ResolveConflict calls POST /v1/conflicts/{conflict_id}/resolve.
func (c *Client) ResolveConflict(ctx context.Context, conflictID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/conflicts/"+seg(conflictID)+"/resolve", nil, body, &out)
	return out, err
}

// ListPendingConflicts calls GET /v1/conflicts.
func (c *Client) ListPendingConflicts(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/conflicts", nonEmpty(params), "conflicts")
}

// RequestConfirmation calls POST /v1/confirmations.
func (c *Client) RequestConfirmation(ctx context.Context, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/confirmations", nil, body, &out)
	return out, err
}

// DecideConfirmation calls POST /v1/confirmations/{confirmation_id}/decision.
func (c *Client) DecideConfirmation(ctx context.Context, confirmationID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/confirmations/"+seg(confirmationID)+"/decision", nil, body, &out)
	return out, err
}

// ReviewConfirmation calls POST /v1/confirmations/{confirmation_id}/review.
func (c *Client) ReviewConfirmation(ctx context.Context, confirmationID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/confirmations/"+seg(confirmationID)+"/review", nil, body, &out)
	return out, err
}

// ListReviewQueue calls GET /v1/confirmations/review-queue.
func (c *Client) ListReviewQueue(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/confirmations/review-queue", nonEmpty(params), "confirmations")
}

// ListPendingConfirmations calls GET /v1/confirmations/pending with optional
// query parameters (project_id, limit).
func (c *Client) ListPendingConfirmations(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/confirmations/pending", nonEmpty(params), "confirmations")
}

// RecordCapture calls POST /v1/projects/{project_id}/captures.
func (c *Client) RecordCapture(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/captures", nil, body, &out)
	return out, err
}

// ListCaptures calls GET /v1/projects/{project_id}/captures.
func (c *Client) ListCaptures(ctx context.Context, projectID string) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/projects/"+seg(projectID)+"/captures", nil, "events")
}

// RecordFeedback calls POST /v1/projects/{project_id}/feedback.
func (c *Client) RecordFeedback(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/feedback", nil, body, &out)
	return out, err
}

// RecordMistake calls POST /v1/projects/{project_id}/mistakes.
func (c *Client) RecordMistake(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/mistakes", nil, body, &out)
	return out, err
}

// UpdateMistakeStatus calls PATCH /v1/mistakes/{mistake_id}/status.
func (c *Client) UpdateMistakeStatus(ctx context.Context, mistakeID, status string) (map[string]any, error) {
	body := map[string]any{"status": status}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPatch, "/v1/mistakes/"+seg(mistakeID)+"/status", nil, body, &out)
	return out, err
}

// ProposeLesson calls POST /v1/projects/{project_id}/lessons.
func (c *Client) ProposeLesson(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/lessons", nil, body, &out)
	return out, err
}

// ReviewLesson calls POST /v1/lessons/{lesson_id}/review.
func (c *Client) ReviewLesson(ctx context.Context, lessonID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/lessons/"+seg(lessonID)+"/review", nil, body, &out)
	return out, err
}

// ListActiveLessons calls GET /v1/lessons/active.
func (c *Client) ListActiveLessons(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/lessons/active", nonEmpty(params), "lessons")
}

// ListProposedLessons calls GET /v1/lessons/proposed with optional query
// parameters (project_id, limit).
func (c *Client) ListProposedLessons(ctx context.Context, params url.Values) ([]map[string]any, error) {
	return c.getList(ctx, "/v1/lessons/proposed", nonEmpty(params), "lessons")
}

// RetireLesson calls POST /v1/lessons/{lesson_id}/retire.
func (c *Client) RetireLesson(ctx context.Context, lessonID, note string) (map[string]any, error) {
	body := map[string]any{"note": note}
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/lessons/"+seg(lessonID)+"/retire", nil, body, &out)
	return out, err
}

// ContextBundle calls POST /v1/projects/{project_id}/context-bundle with the
// supplied body (query, budget_tokens, max_memory_snippets).
func (c *Client) ContextBundle(ctx context.Context, projectID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/context-bundle", nil, body, &out)
	return out, err
}

// GetPage returns the full JSON object for a paginated list endpoint so CLI
// callers can inspect limit/offset/truncated/next_offset metadata.
func (c *Client) GetPage(ctx context.Context, path string, params url.Values) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, path, nonEmpty(params), nil, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListAudit calls GET /v1/projects/{project_id}/audit with params (limit,
// after_seq) and returns the decoded events/next_after_seq object.
func (c *Client) ListAudit(ctx context.Context, projectID string, params url.Values) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/projects/"+seg(projectID)+"/audit", nonEmpty(params), nil, &out)
	return out, err
}

// VerifyAudit calls POST /v1/projects/{project_id}/audit/verify with no body.
func (c *Client) VerifyAudit(ctx context.Context, projectID string) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/projects/"+seg(projectID)+"/audit/verify", nil, nil, &out)
	return out, err
}

// ListOutbox calls GET /v1/outbox with params (after_sequence, limit,
// project_id) and returns the decoded events/next_after_sequence object.
func (c *Client) ListOutbox(ctx context.Context, params url.Values) (map[string]any, error) {
	var out map[string]any
	_, err := c.requestJSON(ctx, http.MethodGet, "/v1/outbox", nonEmpty(params), nil, &out)
	return out, err
}

// BackupResult is the metadata returned by POST /v1/admin/backups.
type BackupResult struct {
	Filename  string    `json:"filename"`
	Bytes     int64     `json:"bytes"`
	Timestamp time.Time `json:"timestamp"`
}

// TriggerBackup calls POST /v1/admin/backups to run an immediate synchronous
// backup. It requires a token belonging to an administrative human principal.
func (c *Client) TriggerBackup(ctx context.Context) (BackupResult, error) {
	var out BackupResult
	_, err := c.requestJSON(ctx, http.MethodPost, "/v1/admin/backups", nil, nil, &out)
	return out, err
}
