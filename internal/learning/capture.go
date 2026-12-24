package learning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

const (
	defaultListLimit = 200
	maxListLimit     = 200
)

func normalizeListLimitArg(limit []int) int {
	if len(limit) == 0 || limit[0] <= 0 {
		return defaultListLimit
	}
	if limit[0] > maxListLimit {
		return maxListLimit
	}
	return limit[0]
}

var (
	captureDedupeLocks  [256]sync.Mutex
	validCaptureSources = map[string]struct{}{
		"manual":    {},
		"automatic": {},
		"mcp":       {},
		"cli":       {},
		"hook":      {},
		"task":      {},
		"session":   {},
	}
)

func validCaptureKind(kind string) bool {
	if kind == "" || len(kind) > maxKindLength {
		return false
	}
	for i, r := range kind {
		isLower := r >= 'a' && r <= 'z'
		isDigit := r >= '0' && r <= '9'
		isSep := r == '.' || r == '_' || r == '-'
		if !(isLower || isDigit || (i > 0 && isSep)) {
			return false
		}
	}
	return true
}

func captureDedupeLock(key string) *sync.Mutex {
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(key))
	return &captureDedupeLocks[hasher.Sum32()%uint32(len(captureDedupeLocks))]
}

func computeCaptureDedupeHash(orgID, projectID, source, kind, summary, content string) string {
	hasher := sha256.New()
	for _, field := range []string{orgID, projectID, source, kind, summary, content} {
		fmt.Fprintf(hasher, "%d:", len(field))
		_, _ = hasher.Write([]byte(field))
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

// RecordCapture records a structured, redacted capture observation. Content,
// summary, and metadata string values are redacted before dedupe hashing and
// persistence. A rolling 24-hour dedupe window returns the most recent matching
// non-discarded event in the same organization/project without inserting a new
// row or writing an audit/outbox event.
func (s *Service) RecordCapture(ctx context.Context, actor events.Actor, meta events.Meta, in RecordCaptureInput) (RecordCaptureResult, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return RecordCaptureResult{}, err
	}
	workspaceID, err := cleanOptionalToken("workspace_id", in.WorkspaceID, maxTokenLength)
	if err != nil {
		return RecordCaptureResult{}, err
	}
	projectID, err := cleanOptionalToken("project_id", in.ProjectID, maxTokenLength)
	if err != nil {
		return RecordCaptureResult{}, err
	}
	if !actor.AllowsScope(workspaceID, projectID, true) {
		return RecordCaptureResult{}, apperr.Forbidden("token scope does not permit recording captures in this scope")
	}
	source, err := cleanRequiredToken("source", in.Source, maxTokenLength)
	if err != nil {
		return RecordCaptureResult{}, err
	}
	if _, ok := validCaptureSources[source]; !ok {
		return RecordCaptureResult{}, apperr.Invalid("source must be one of manual, automatic, mcp, cli, hook, task, session")
	}
	kind, err := cleanRequiredToken("kind", in.Kind, maxKindLength)
	if err != nil {
		return RecordCaptureResult{}, err
	}
	if !validCaptureKind(kind) {
		return RecordCaptureResult{}, apperr.Invalid("kind must be lowercase alphanumeric with ., _, or - (max 200 characters)")
	}
	summary, summaryRedacted, err := redactAndCleanText("summary", in.Summary, maxSummaryLength, true)
	if err != nil {
		return RecordCaptureResult{}, err
	}
	content, contentRedacted, err := redactAndCleanText("content", in.Content, maxContentLength, true)
	if err != nil {
		return RecordCaptureResult{}, err
	}
	metadataJSON, metadataRedacted, err := redactMetadataJSON(in.Metadata)
	if err != nil {
		return RecordCaptureResult{}, apperr.Invalid(fmt.Sprintf("metadata is not JSON-serializable: %v", err))
	}
	if len(metadataJSON) > maxMetadataJSONLength {
		return RecordCaptureResult{}, apperr.Invalid(fmt.Sprintf("metadata_json must be at most %d bytes", maxMetadataJSONLength))
	}
	redacted := summaryRedacted || contentRedacted || metadataRedacted
	dedupeHash := computeCaptureDedupeHash(in.OrgID, projectID, source, kind, summary, content)

	lockKey := in.OrgID + "\x00" + projectID + "\x00" + dedupeHash
	st, err := s.requireStore()
	if err != nil {
		return RecordCaptureResult{}, err
	}
	if s.w == nil {
		s.w = events.NewWriter()
	}
	var result RecordCaptureResult
	runAttempt := func(tx *store.Tx) error {
		if err := validateTenantScope(ctx, tx, in.OrgID, workspaceID, projectID); err != nil {
			return err
		}

		dedupeQuery := `SELECT ` + captureProjection + ` FROM capture_event
			WHERE org_id = $org_id AND dedupe_hash = $dedupe_hash AND status != 'discarded'
			AND created_at > time::now() - 24h`
		dedupeVars := map[string]any{
			"org_id":      in.OrgID,
			"dedupe_hash": dedupeHash,
		}
		if projectID == "" {
			dedupeQuery += ` AND project_id = NONE`
		} else {
			dedupeQuery += ` AND project_id = $project_id`
			dedupeVars["project_id"] = projectID
		}
		dedupeQuery += ` ORDER BY created_at DESC LIMIT 1;`
		existingRows, err := queryRowsTx(ctx, tx, dedupeQuery, dedupeVars)
		if err != nil {
			return fmt.Errorf("learning: check capture dedupe window: %w", err)
		}
		if len(existingRows) > 0 {
			result = RecordCaptureResult{
				Event:        decodeCapture(existingRows[0]),
				Deduplicated: true,
				Redacted:     redacted,
			}
			return nil
		}

		eventID, err := newID(id.PrefixCaptureEvent)
		if err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`CREATE capture_event SET
				id = $id,
				org_id = $org_id,
				workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
				project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
				source = $source,
				kind = $kind,
				summary = $summary,
				content = $content,
				dedupe_hash = $dedupe_hash,
				status = 'recorded',
				metadata_json = IF $metadata_json = '' THEN NONE ELSE $metadata_json END,
				created_by = $created_by RETURN AFTER;`,
			map[string]any{
				"id":            eventID,
				"org_id":        in.OrgID,
				"workspace_id":  workspaceID,
				"project_id":    projectID,
				"source":        source,
				"kind":          kind,
				"summary":       summary,
				"content":       content,
				"dedupe_hash":   dedupeHash,
				"metadata_json": metadataJSON,
				"created_by":    actor.PrincipalID,
			})
		if err != nil {
			return fmt.Errorf("learning: create capture event: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("learning: capture event %s not found after create", eventID)
		}
		event := decodeCapture(store.NormalizeRow(rows[0]))

		auditMeta := map[string]any{
			"organization_id":  in.OrgID,
			"workspace_id":     workspaceID,
			"project_id":       projectID,
			"capture_event_id": event.ID,
			"source":           source,
			"kind":             kind,
			"dedupe_hash":      dedupeHash,
			"status":           event.Status,
			"redacted":         redacted,
			"summary_length":   len(summary),
			"content_length":   len(content),
			"metadata_present": metadataJSON != "",
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "capture.record",
			ResourceType:     "capture_event",
			ResourceID:       event.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         auditMeta,
			Outbox: &events.OutboxInput{
				EventType:  "capture.recorded",
				EntityType: "capture_event",
				EntityID:   event.ID,
				Payload:    auditMeta,
			},
		}); err != nil {
			return err
		}
		result = RecordCaptureResult{
			Event:        event,
			Deduplicated: false,
			Redacted:     redacted,
		}
		return nil
	}

	// Hold the dedupe lock only while a transaction attempt is in flight so
	// concurrent callers are not blocked during conflict backoff sleeps.
	var lastErr error
	for attempt := 1; attempt <= maxTxAttempts; attempt++ {
		result = RecordCaptureResult{}
		lock := captureDedupeLock(lockKey)
		lock.Lock()
		txErr := st.Tx(ctx, runAttempt)
		lock.Unlock()
		if txErr == nil {
			return result, nil
		}
		lastErr = txErr
		if !store.IsConflict(lastErr) {
			return RecordCaptureResult{}, lastErr
		}
		if attempt == maxTxAttempts {
			break
		}
		if err := sleepContext(ctx, retryDelay(attempt)); err != nil {
			return RecordCaptureResult{}, fmt.Errorf("learning: wait to retry transaction: %w", err)
		}
	}
	return RecordCaptureResult{}, apperr.Conflict("transaction conflict, please retry").WithCause(lastErr)
}

// ListCaptureEvents returns capture events in orgID ordered by created_at ASC,
// id ASC. When projectID is nonblank the list is restricted to that project
// after verifying the project belongs to the organization; when blank, all
// capture events in the organization are returned. The slice is always
// non-nil. An optional limit defaults to 200 and is capped at 200.
func (s *Service) ListCaptureEvents(ctx context.Context, actor events.Actor, orgID, projectID string, limit ...int) ([]CaptureEvent, error) {
	items, _, err := s.ListCaptureEventsPage(ctx, actor, orgID, projectID, normalizeListLimitArg(limit), 0)
	return items, err
}

// CaptureFilter holds optional filters and sort order for listing capture events.
type CaptureFilter struct {
	Source string
	Kind   string
	Status string
	Order  string // "asc" or "desc" (defaults to "asc" for ListCaptureEventsPage)
}

// ListCaptureEventsPage returns one ordered page of capture events and reports
// whether more events exist after this page.
func (s *Service) ListCaptureEventsPage(ctx context.Context, actor events.Actor, orgID, projectID string, limit, offset int) ([]CaptureEvent, bool, error) {
	return s.ListCaptureEventsPageFiltered(ctx, actor, orgID, projectID, CaptureFilter{Order: "asc"}, limit, offset)
}

// ListCaptureEventsPageFiltered returns one filtered, ordered page of capture
// events and enforces token scope ACLs in the domain layer.
func (s *Service) ListCaptureEventsPageFiltered(ctx context.Context, actor events.Actor, orgID, projectID string, filter CaptureFilter, limit, offset int) ([]CaptureEvent, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	cleanProjectID, err := cleanOptionalToken("project_id", projectID, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	cleanSource, err := cleanOptionalToken("source", filter.Source, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	cleanKind, err := cleanOptionalToken("kind", filter.Kind, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	cleanStatus, err := cleanOptionalToken("status", filter.Status, maxTokenLength)
	if err != nil {
		return nil, false, err
	}
	orderDir := "ASC"
	switch strings.ToLower(strings.TrimSpace(filter.Order)) {
	case "", "asc":
		orderDir = "ASC"
	case "desc":
		orderDir = "DESC"
	default:
		return nil, false, apperr.Invalid("order must be asc or desc")
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, false, err
	}
	wsID, err := validateTenantScopeWorkspace(ctx, st, orgID, "", cleanProjectID)
	if err != nil {
		return nil, false, err
	}
	if !actor.AllowsScope(wsID, cleanProjectID, false) {
		return nil, false, apperr.Forbidden("token scope does not permit reading capture events in this scope")
	}
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	limit = normalizeListLimitArg([]int{limit})
	query := `SELECT ` + captureProjection + ` FROM capture_event WHERE org_id = $org_id`
	vars := map[string]any{"org_id": orgID, "limit": limit + 1, "offset": offset}
	if cleanProjectID != "" {
		query += ` AND project_id = $project_id`
		vars["project_id"] = cleanProjectID
	}
	if cleanSource != "" {
		query += ` AND source = $source`
		vars["source"] = cleanSource
	}
	if cleanKind != "" {
		query += ` AND kind = $kind`
		vars["kind"] = cleanKind
	}
	if cleanStatus != "" {
		query += ` AND status = $status`
		vars["status"] = cleanStatus
	}
	query += ` ORDER BY created_at ` + orderDir + `, id ` + orderDir + ` LIMIT $limit START $offset;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return nil, false, fmt.Errorf("learning: list capture events: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]CaptureEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, decodeCapture(row))
	}
	return out, hasMore, nil
}
