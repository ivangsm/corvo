// Package worker implements Corvo's durable outbox consumers and progress
// tracking.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	// DefaultPollInterval is the delay between idle indexer cycles.
	DefaultPollInterval = time.Second
	// DefaultBatchSize is the maximum number of outbox events processed per
	// organization in one ProcessOnce call.
	DefaultBatchSize = 100
	// DefaultWorkerName is the default durable cursor owner name.
	DefaultWorkerName = "memory_indexer"

	indexerActorPrincipalID = "memory_indexer"
	maxBatchSize            = 1000
	maxBackoff              = 30 * time.Second
)

// Config configures the memory indexer worker.
type Config struct {
	Store        *store.Store
	Memory       *memory.Service
	Retrieval    *retrieval.Service
	Logger       *slog.Logger
	PollInterval time.Duration
	BatchSize    int
	WorkerName   string
}

// Result summarizes one ProcessOnce cycle.
//
// Orgs is the number of organizations with outbox events examined.
// EventsProcessed counts events whose cursor advance was persisted, including
// skipped events. MemoriesIndexed counts memory.stored and memory.restored
// events that wrote an index revision. MemoriesRemoved counts memory.archived
// events whose index cleanup succeeded. Skipped counts events intentionally
// not indexed or removed (non-memory events, stale/missing/archived memories,
// and malformed or permanently rejected payloads). Errors counts retryable
// per-organization failures whose event cursor was left unchanged.
type Result struct {
	Orgs            int
	EventsProcessed int
	MemoriesIndexed int
	MemoriesRemoved int
	Skipped         int
	Errors          int
}

// Worker processes durable outbox events for the memory retrieval index.
type Worker struct {
	store        *store.Store
	memory       *memory.Service
	retrieval    *retrieval.Service
	logger       *slog.Logger
	pollInterval time.Duration
	batchSize    int
	name         string
}

// New validates cfg and returns a Worker.
func New(cfg Config) (*Worker, error) {
	if cfg.Store == nil {
		return nil, errors.New("worker: store is required")
	}
	if cfg.Memory == nil {
		return nil, errors.New("worker: memory service is required")
	}
	if cfg.Retrieval == nil {
		return nil, errors.New("worker: retrieval service is required")
	}
	if cfg.PollInterval < 0 {
		return nil, errors.New("worker: poll interval must not be negative")
	}
	pollInterval := cfg.PollInterval
	if pollInterval == 0 {
		pollInterval = DefaultPollInterval
	}
	if cfg.BatchSize < 0 || cfg.BatchSize > maxBatchSize {
		return nil, fmt.Errorf("worker: batch size must be between 1 and %d", maxBatchSize)
	}
	batchSize := cfg.BatchSize
	if batchSize == 0 {
		batchSize = DefaultBatchSize
	}
	name := strings.TrimSpace(cfg.WorkerName)
	if name == "" {
		name = DefaultWorkerName
	}
	if hasControl(name) {
		return nil, errors.New("worker: worker name must not contain control characters")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Worker{
		store:        cfg.Store,
		memory:       cfg.Memory,
		retrieval:    cfg.Retrieval,
		logger:       logger,
		pollInterval: pollInterval,
		batchSize:    batchSize,
		name:         name,
	}, nil
}

type outboxEvent struct {
	ID          string
	OrgID       string
	WorkspaceID string
	ProjectID   string
	Sequence    int
	EventType   string
	EntityType  string
	EntityID    string
	PayloadJSON string
}

type eventOutcome int

const (
	outcomeSkipped eventOutcome = iota
	outcomeIndexed
	outcomeRemoved
)

// permanentSkipError marks an event that must not block the queue forever:
// the cursor advances and the reason is logged.
type permanentSkipError struct {
	reason string
}

func (e *permanentSkipError) Error() string { return e.reason }

func skipf(format string, args ...any) error {
	return &permanentSkipError{reason: fmt.Sprintf(format, args...)}
}

func isPermanentSkip(err error) bool {
	var skip *permanentSkipError
	return errors.As(err, &skip)
}

// ProcessOnce discovers organizations with outbox events and processes at most
// BatchSize events per organization in sequence order. Each successfully
// handled event advances its (worker, org) cursor immediately after the event
// side effect, so a crash between the side effect and cursor update causes an
// idempotent replay on the next cycle rather than lost progress. Retryable
// event errors leave the cursor at the last completed event and are returned
// joined after other organizations have been visited.
func (w *Worker) ProcessOnce(ctx context.Context) (Result, error) {
	if w == nil {
		return Result{}, errors.New("worker: worker is nil")
	}
	if ctx == nil {
		return Result{}, errors.New("worker: context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	orgs, err := w.discoverOrgs(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("worker: discover outbox organizations: %w", err)
	}
	result := Result{Orgs: len(orgs)}
	var errs []error
	for _, orgID := range orgs {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if strings.TrimSpace(orgID) == "" {
			result.Errors++
			errs = append(errs, errors.New("worker: outbox event has blank org_id"))
			continue
		}
		if err := w.processOrg(ctx, orgID, &result); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return result, ctxErr
			}
			result.Errors++
			errs = append(errs, fmt.Errorf("worker: org %s: %w", orgID, err))
		}
	}
	if len(errs) > 0 {
		return result, errors.Join(errs...)
	}
	return result, nil
}

func (w *Worker) processOrg(ctx context.Context, orgID string, result *Result) error {
	cursor, found, err := w.readCursor(ctx, orgID)
	if err != nil {
		return fmt.Errorf("ensure cursor: %w", err)
	}
	events, err := w.fetchEvents(ctx, orgID, cursor, w.batchSize)
	if err != nil {
		return fmt.Errorf("fetch outbox events after sequence %d: %w", cursor, err)
	}
	if !found && len(events) == 0 {
		return nil
	}
	if !found {
		if _, err := w.ensureCursor(ctx, orgID); err != nil {
			return fmt.Errorf("ensure cursor: %w", err)
		}
	}
	// Deduplicate multiple memory.* events for the same memory_id within this
	// batch, keeping only the newest sequence. Older events are superseded by
	// the newer state and are safely skipped.
	latest := make(map[string]int)
	for _, event := range events {
		if key := memoryEventMemoryID(event); key != "" && event.Sequence > latest[key] {
			latest[key] = event.Sequence
		}
	}
	lastProcessed := cursor
	flushCursor := func() error {
		if lastProcessed <= cursor {
			return nil
		}
		if err := w.advanceCursor(ctx, orgID, lastProcessed); err != nil {
			return fmt.Errorf("advance cursor to %d: %w", lastProcessed, err)
		}
		cursor = lastProcessed
		return nil
	}
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return err
		}
		if key := memoryEventMemoryID(event); key != "" && event.Sequence < latest[key] {
			w.logger.Debug("memory indexer skipped superseded event",
				"worker", w.name,
				"org_id", orgID,
				"event_id", event.ID,
				"event_type", event.EventType,
				"sequence", event.Sequence,
				"latest_sequence", latest[key],
			)
			lastProcessed = event.Sequence
			result.EventsProcessed++
			result.Skipped++
			continue
		}
		outcome, handleErr := w.handleEvent(ctx, orgID, event)
		if handleErr != nil {
			if isPermanentSkip(handleErr) {
				w.logger.Warn("memory indexer skipped event",
					"worker", w.name,
					"org_id", orgID,
					"event_id", event.ID,
					"event_type", event.EventType,
					"sequence", event.Sequence,
					"reason", handleErr.Error(),
				)
				lastProcessed = event.Sequence
				result.EventsProcessed++
				result.Skipped++
				continue
			}
			if flushErr := flushCursor(); flushErr != nil {
				return flushErr
			}
			return fmt.Errorf("process outbox event %s sequence %d type %s: %w",
				event.ID, event.Sequence, event.EventType, handleErr)
		}
		lastProcessed = event.Sequence
		result.EventsProcessed++
		switch outcome {
		case outcomeIndexed:
			result.MemoriesIndexed++
		case outcomeRemoved:
			result.MemoriesRemoved++
		case outcomeSkipped:
			result.Skipped++
		}
	}
	return flushCursor()
}

func memoryEventMemoryID(event outboxEvent) string {
	switch event.EventType {
	case "memory.stored", "memory.restored", "memory.archived":
	default:
		return ""
	}
	var payload memoryEventPayload
	if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.MemoryID)
}

type memoryEventPayload struct {
	OrganizationID string `json:"organization_id"`
	WorkspaceID    string `json:"workspace_id"`
	ProjectID      string `json:"project_id"`
	MemoryID       string `json:"memory_id"`
	Key            string `json:"key"`
	Revision       int    `json:"revision"`
	Hash           string `json:"hash"`
}

func (w *Worker) handleEvent(ctx context.Context, orgID string, event outboxEvent) (eventOutcome, error) {
	switch event.EventType {
	case "memory.stored", "memory.restored":
		var payload memoryEventPayload
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			return outcomeSkipped, skipf("invalid %s payload: %v", event.EventType, err)
		}
		if payload.OrganizationID != "" && payload.OrganizationID != orgID {
			return outcomeSkipped, skipf("payload organization_id does not match event org_id")
		}
		if strings.TrimSpace(payload.ProjectID) == "" || strings.TrimSpace(payload.Key) == "" {
			return outcomeSkipped, skipf("payload missing project_id or key")
		}
		return w.indexMemoryEvent(ctx, orgID, event, payload)

	case "memory.archived":
		var payload memoryEventPayload
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			return outcomeSkipped, skipf("invalid memory.archived payload: %v", err)
		}
		if payload.OrganizationID != "" && payload.OrganizationID != orgID {
			return outcomeSkipped, skipf("payload organization_id does not match event org_id")
		}
		if strings.TrimSpace(payload.ProjectID) == "" || strings.TrimSpace(payload.MemoryID) == "" {
			return outcomeSkipped, skipf("payload missing project_id or memory_id")
		}
		actor := syntheticActor(orgID)
		if err := w.retrieval.RemoveMemory(ctx, actor, orgID, payload.ProjectID, payload.MemoryID); err != nil {
			if isPermanentEventError(err) {
				return outcomeSkipped, skipf("remove memory index skipped: %v", err)
			}
			return outcomeSkipped, err
		}
		return outcomeRemoved, nil

	default:
		w.logger.Debug("memory indexer ignored non-memory outbox event",
			"worker", w.name,
			"org_id", orgID,
			"event_id", event.ID,
			"event_type", event.EventType,
			"sequence", event.Sequence,
		)
		return outcomeSkipped, nil
	}
}

func (w *Worker) indexMemoryEvent(ctx context.Context, orgID string, event outboxEvent, payload memoryEventPayload) (eventOutcome, error) {
	actor := syntheticActor(orgID)
	mem, err := w.memory.Get(ctx, actor, orgID, payload.ProjectID, payload.Key)
	if err != nil {
		if isPermanentEventError(err) {
			return outcomeSkipped, skipf("memory unavailable for %s event: %v", event.EventType, err)
		}
		return outcomeSkipped, err
	}
	if mem.OrgID != orgID {
		return outcomeSkipped, skipf("memory tenant mismatch")
	}
	if mem.ProjectID != payload.ProjectID {
		return outcomeSkipped, skipf("memory project mismatch")
	}
	if payload.MemoryID != "" && mem.ID != payload.MemoryID {
		return outcomeSkipped, skipf("memory id mismatch")
	}
	if payload.WorkspaceID != "" && mem.WorkspaceID != payload.WorkspaceID {
		return outcomeSkipped, skipf("memory workspace mismatch")
	}
	if mem.Archived {
		return outcomeSkipped, skipf("memory is archived")
	}
	meta := events.Meta{RequestID: w.workerRequestID(event.ID)}
	indexed, err := w.retrieval.IndexMemory(ctx, actor, meta, orgID, mem.WorkspaceID, mem.ProjectID,
		mem.ID, mem.Key, mem.Revision, mem.HeadHash, mem.Content)
	if err != nil {
		if errors.Is(err, retrieval.ErrIndexStale) || errors.Is(err, retrieval.ErrIndexArchived) {
			return outcomeSkipped, skipf("memory indexing skipped: %v", err)
		}
		if isPermanentEventError(err) {
			return outcomeSkipped, skipf("memory indexing skipped: %v", err)
		}
		return outcomeSkipped, err
	}
	if indexed.Degraded {
		w.logger.Warn("memory indexer wrote degraded embeddings",
			"worker", w.name,
			"org_id", orgID,
			"project_id", mem.ProjectID,
			"memory_id", mem.ID,
			"embedded", indexed.Embedded,
			"failed", indexed.Failed,
		)
	}
	return outcomeIndexed, nil
}

func syntheticActor(orgID string) events.Actor {
	return events.Actor{
		PrincipalID: indexerActorPrincipalID,
		OrgID:       orgID,
		Kind:        "system",
	}
}

func (w *Worker) workerRequestID(eventID string) string {
	return "worker:" + w.name + ":" + eventID
}

func isPermanentEventError(err error) bool {
	if err == nil {
		return false
	}
	return apperr.IsCode(err, apperr.CodeInvalidArgument) ||
		apperr.IsCode(err, apperr.CodeNotFound) ||
		apperr.IsCode(err, apperr.CodeForbidden)
}

// Run polls ProcessOnce until ctx is canceled. Transient errors are logged and
// retried with bounded exponential backoff; cancellation returns nil promptly.
func (w *Worker) Run(ctx context.Context) error {
	if w == nil {
		return errors.New("worker: worker is nil")
	}
	if ctx == nil {
		return errors.New("worker: context must not be nil")
	}
	failures := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		_, err := w.ProcessOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			failures++
			delay := w.backoff(failures)
			w.logger.Error("memory indexer cycle failed",
				"worker", w.name,
				"error", err,
				"retry_delay", delay.String(),
			)
			if !sleepContext(ctx, delay) {
				return nil
			}
			continue
		}
		failures = 0
		if !sleepContext(ctx, w.pollInterval) {
			return nil
		}
	}
}

func (w *Worker) backoff(failures int) time.Duration {
	delay := w.pollInterval
	if delay <= 0 {
		delay = DefaultPollInterval
	}
	for i := 1; i < failures; i++ {
		if delay >= maxBackoff/2 {
			return maxBackoff
		}
		delay *= 2
	}
	if delay > maxBackoff {
		return maxBackoff
	}
	return delay
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (w *Worker) discoverOrgs(ctx context.Context) ([]string, error) {
	// Discover organizations from the small organization table instead of
	// scanning the entire outbox_event table every poll cycle.
	res, err := w.store.Query(ctx, `SELECT record::id(id) AS id FROM organization ORDER BY id ASC;`, nil)
	rows, err := decodeRows(res, err)
	if err != nil {
		return nil, err
	}
	orgs := make([]string, 0, len(rows))
	for _, row := range rows {
		orgs = append(orgs, stringValue(row["id"]))
	}
	return orgs, nil
}

func (w *Worker) ensureCursor(ctx context.Context, orgID string) (int, error) {
	seq, found, err := w.readCursor(ctx, orgID)
	if err != nil {
		return 0, err
	}
	if found {
		return seq, nil
	}
	id := w.cursorID(orgID)
	createErr := w.store.Exec(ctx,
		`CREATE worker_cursor SET
			id = $id,
			worker = $worker,
			org_id = $org_id,
			last_sequence = 0,
			updated_at = time::now();`,
		map[string]any{
			"id":     id,
			"worker": w.name,
			"org_id": orgID,
		})
	if createErr == nil {
		return 0, nil
	}
	// A concurrent worker may have created the row first.
	seq, found, readErr := w.readCursor(ctx, orgID)
	if readErr == nil && found {
		return seq, nil
	}
	return 0, fmt.Errorf("create cursor row: %w", createErr)
}

func (w *Worker) readCursor(ctx context.Context, orgID string) (int, bool, error) {
	res, err := w.store.Query(ctx,
		`SELECT last_sequence FROM worker_cursor WHERE worker = $worker AND org_id = $org_id LIMIT 1;`,
		map[string]any{"worker": w.name, "org_id": orgID})
	rows, err := decodeRows(res, err)
	if err != nil {
		return 0, false, fmt.Errorf("read cursor: %w", err)
	}
	if len(rows) == 0 {
		return 0, false, nil
	}
	seq, ok := intValue(rows[0]["last_sequence"])
	if !ok {
		return 0, false, fmt.Errorf("decode cursor last_sequence: unexpected %T", rows[0]["last_sequence"])
	}
	return seq, true, nil
}

func (w *Worker) advanceCursor(ctx context.Context, orgID string, sequence int) error {
	return w.store.Exec(ctx,
		`UPDATE worker_cursor SET last_sequence = $sequence, updated_at = time::now()
			WHERE worker = $worker AND org_id = $org_id AND last_sequence < $sequence;`,
		map[string]any{
			"worker":   w.name,
			"org_id":   orgID,
			"sequence": sequence,
		})
}

func (w *Worker) cursorID(orgID string) string {
	return url.QueryEscape(w.name) + ":" + url.QueryEscape(orgID)
}

func (w *Worker) fetchEvents(ctx context.Context, orgID string, afterSequence, limit int) ([]outboxEvent, error) {
	res, err := w.store.Query(ctx,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, sequence,
			event_type, entity_type, entity_id, payload_json
		FROM outbox_event
		WHERE org_id = $org_id AND sequence > $after_sequence
		ORDER BY sequence ASC LIMIT $limit;`,
		map[string]any{
			"org_id":         orgID,
			"after_sequence": afterSequence,
			"limit":          limit,
		})
	rows, err := decodeRows(res, err)
	if err != nil {
		return nil, err
	}
	out := make([]outboxEvent, 0, len(rows))
	for _, row := range rows {
		seq, ok := intValue(row["sequence"])
		if !ok {
			return nil, fmt.Errorf("decode outbox sequence: unexpected %T", row["sequence"])
		}
		id := stringValue(row["id"])
		if id == "" {
			return nil, errors.New("decode outbox event id: empty id")
		}
		out = append(out, outboxEvent{
			ID:          id,
			OrgID:       stringValue(row["org_id"]),
			WorkspaceID: stringValue(row["workspace_id"]),
			ProjectID:   stringValue(row["project_id"]),
			Sequence:    seq,
			EventType:   stringValue(row["event_type"]),
			EntityType:  stringValue(row["entity_type"]),
			EntityID:    stringValue(row["entity_id"]),
			PayloadJSON: stringValue(row["payload_json"]),
		})
	}
	return out, nil
}

func decodeRows(res *[]surrealdb.QueryResult[any], err error) ([]map[string]any, error) {
	if err != nil {
		return nil, err
	}
	if res == nil || len(*res) == 0 {
		return nil, errors.New("query returned no result")
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		return nil, last.Error
	}
	switch value := last.Result.(type) {
	case nil:
		return nil, nil
	case []any:
		rows := make([]map[string]any, 0, len(value))
		for _, item := range value {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("unexpected row type %T", item)
			}
			rows = append(rows, row)
		}
		return rows, nil
	case []map[string]any:
		return value, nil
	default:
		return nil, fmt.Errorf("unexpected result type %T", last.Result)
	}
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		if float32(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float64:
		if float64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}
