// Package events implements Corvo's transactional audit hash chain and durable
// outbox writer. RecordTx participates in the caller's existing SurrealDB
// transaction so the audit row, outbox row, and domain mutation commit or roll
// back together.
package events

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// Actor identifies the principal that performed an action.
type Actor struct {
	PrincipalID string
	OrgID       string
	Kind        string
	Role        string
}

// Meta carries request correlation identifiers for an audited operation.
type Meta struct {
	RequestID string
	TraceID   string
}

// OutboxInput describes the optional outbox event written alongside an audit
// event.
type OutboxInput struct {
	EventType  string
	EntityType string
	EntityID   string
	Payload    map[string]any
}

// RecordParams describes one audit event and optional outbox event.
type RecordParams struct {
	OrgID            string
	WorkspaceID      string
	ProjectID        string
	ActorPrincipalID string
	ActorKind        string
	Action           string
	ResourceType     string
	ResourceID       string
	Outcome          string
	RequestID        string
	TraceID          string
	BeforeHash       string
	AfterHash        string
	Metadata         map[string]any
	Outbox           *OutboxInput
}

// RecordResult returns the identifiers and chain metadata written by RecordTx.
type RecordResult struct {
	AuditEventID   string
	AuditHash      string
	OutboxEventID  string
	OutboxSequence int
}

// Writer writes audit and outbox events inside a caller-owned transaction.
type Writer struct{}

// NewWriter returns a stateless audit/outbox writer.
func NewWriter() *Writer {
	return &Writer{}
}

const (
	// auditHashVersion is the canonical audit hash format marker for v1.
	auditHashVersion = "corvo.audit.v1"
	// genesisHash is the previous_hash of the first event in every chain.
	genesisHash = "0000000000000000000000000000000000000000000000000000000000000000"
)

// auditHashDocument is the canonical JSON document hashed for each audit event.
//
// Canonical v1 hash contract:
//
//	hash = lowercase_hex(SHA-256(canonical_json(auditHashDocument)))
//
// canonical_json is UTF-8 JSON with no insignificant whitespace, object keys
// emitted in the fixed struct field order below, HTML escaping disabled, and
// map keys inside "metadata" sorted lexicographically (Go encoding/json
// behavior). "metadata" is always a JSON object: nil or empty metadata is
// encoded as {}. Optional string fields are encoded as "" when absent. The
// document fields are:
//
//	version             always "corvo.audit.v1"
//	chain_id            project:<project_id> | workspace:<workspace_id> | org:<org_id>
//	chain_seq           1-based contiguous sequence within chain_id
//	org_id              organization ID
//	workspace_id        workspace ID or ""
//	project_id          project ID or ""
//	actor_principal_id  acting principal ID
//	actor_kind          actor kind
//	action              action name (e.g. "project.create")
//	resource_type       resource type
//	resource_id         resource ID
//	outcome             outcome string (e.g. "success")
//	request_id          request correlation ID
//	trace_id            trace ID or ""
//	before_hash         before hash or ""
//	after_hash          after hash or ""
//	metadata            canonical JSON object of metadata
//
// previous_hash is stored alongside hash and is checked as a link by
// VerifyChain, but is intentionally not part of the hashed document.
type auditHashDocument struct {
	Version          string          `json:"version"`
	ChainID          string          `json:"chain_id"`
	ChainSeq         int             `json:"chain_seq"`
	OrgID            string          `json:"org_id"`
	WorkspaceID      string          `json:"workspace_id"`
	ProjectID        string          `json:"project_id"`
	ActorPrincipalID string          `json:"actor_principal_id"`
	ActorKind        string          `json:"actor_kind"`
	Action           string          `json:"action"`
	ResourceType     string          `json:"resource_type"`
	ResourceID       string          `json:"resource_id"`
	Outcome          string          `json:"outcome"`
	RequestID        string          `json:"request_id"`
	TraceID          string          `json:"trace_id"`
	BeforeHash       string          `json:"before_hash"`
	AfterHash        string          `json:"after_hash"`
	Metadata         json.RawMessage `json:"metadata"`
}

// ChainID selects the audit chain for p: project:<ProjectID> when ProjectID is
// set, else workspace:<WorkspaceID> when WorkspaceID is set, else org:<OrgID>.
func ChainID(p RecordParams) string {
	switch {
	case p.ProjectID != "":
		return "project:" + p.ProjectID
	case p.WorkspaceID != "":
		return "workspace:" + p.WorkspaceID
	default:
		return "org:" + p.OrgID
	}
}

// RecordTx writes exactly one audit_event and, when p.Outbox is non-nil, one
// outbox_event inside tx. It never starts or commits its own transaction.
// Validation and JSON canonicalization happen before any write, so an invalid
// call does not create partial rows even if the caller commits its transaction.
//
// Unique-index conflicts on (chain_id, chain_seq) or (org_id, sequence) are
// returned wrapped so store.IsConflict recognizes them as retryable; the caller
// must retry the whole store.Tx.
func (w *Writer) RecordTx(ctx context.Context, tx *store.Tx, p RecordParams) (RecordResult, error) {
	if tx == nil {
		return RecordResult{}, apperr.Invalid("events: transaction is required")
	}
	if err := validateRecordParams(p); err != nil {
		return RecordResult{}, err
	}

	metadataJSON, err := canonicalMetadataJSON(p.Metadata)
	if err != nil {
		return RecordResult{}, apperr.Invalid(fmt.Sprintf("events: metadata is not JSON-serializable: %v", err))
	}

	var outboxPayloadJSON []byte
	if p.Outbox != nil {
		outboxPayloadJSON, err = canonicalMetadataJSON(p.Outbox.Payload)
		if err != nil {
			return RecordResult{}, apperr.Invalid(fmt.Sprintf("events: outbox payload is not JSON-serializable: %v", err))
		}
	}

	auditID, err := id.New(id.PrefixAuditEvent)
	if err != nil {
		return RecordResult{}, fmt.Errorf("events: generate audit event id: %w", err)
	}
	var outboxID string
	if p.Outbox != nil {
		outboxID, err = id.New(id.PrefixOutboxEvent)
		if err != nil {
			return RecordResult{}, fmt.Errorf("events: generate outbox event id: %w", err)
		}
	}

	chainID := ChainID(p)
	chainSeq := 1
	previousHash := genesisHash

	res, qerr := tx.Query(ctx,
		`SELECT chain_seq, hash FROM audit_event WHERE chain_id = $chain_id ORDER BY chain_seq DESC LIMIT 1;`,
		map[string]any{"chain_id": chainID})
	rows, err := decodeRows(res, qerr)
	if err != nil {
		return RecordResult{}, fmt.Errorf("events: read audit chain head: %w", err)
	}
	if len(rows) > 0 {
		lastSeq, ok := intValue(rows[0]["chain_seq"])
		if !ok {
			return RecordResult{}, fmt.Errorf("events: decode audit chain head sequence: unexpected %T", rows[0]["chain_seq"])
		}
		lastHash, ok := rows[0]["hash"].(string)
		if !ok || lastHash == "" {
			return RecordResult{}, fmt.Errorf("events: decode audit chain head hash: unexpected %T", rows[0]["hash"])
		}
		chainSeq = lastSeq + 1
		previousHash = lastHash
	}

	hash, err := computeAuditHash(chainID, chainSeq, p, metadataJSON)
	if err != nil {
		return RecordResult{}, apperr.Invalid(fmt.Sprintf("events: compute audit hash: %v", err))
	}

	if err := tx.Exec(ctx,
		`CREATE audit_event SET
			id = $id,
			org_id = $org_id,
			workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
			project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
			chain_id = $chain_id,
			chain_seq = $chain_seq,
			actor_principal_id = $actor_principal_id,
			actor_kind = $actor_kind,
			action = $action,
			resource_type = $resource_type,
			resource_id = $resource_id,
			outcome = $outcome,
			request_id = $request_id,
			trace_id = IF $trace_id = '' THEN NONE ELSE $trace_id END,
			before_hash = IF $before_hash = '' THEN NONE ELSE $before_hash END,
			after_hash = IF $after_hash = '' THEN NONE ELSE $after_hash END,
			metadata_json = $metadata_json,
			previous_hash = $previous_hash,
			hash = $hash;`,
		map[string]any{
			"id":                 auditID,
			"org_id":             p.OrgID,
			"workspace_id":       p.WorkspaceID,
			"project_id":         p.ProjectID,
			"chain_id":           chainID,
			"chain_seq":          chainSeq,
			"actor_principal_id": p.ActorPrincipalID,
			"actor_kind":         p.ActorKind,
			"action":             p.Action,
			"resource_type":      p.ResourceType,
			"resource_id":        p.ResourceID,
			"outcome":            p.Outcome,
			"request_id":         p.RequestID,
			"trace_id":           p.TraceID,
			"before_hash":        p.BeforeHash,
			"after_hash":         p.AfterHash,
			"metadata_json":      string(metadataJSON),
			"previous_hash":      previousHash,
			"hash":               hash,
		}); err != nil {
		return RecordResult{}, fmt.Errorf("events: insert audit_event: %w", err)
	}

	result := RecordResult{AuditEventID: auditID, AuditHash: hash}
	if p.Outbox == nil {
		return result, nil
	}

	outboxSeq := 1
	res, qerr = tx.Query(ctx,
		`SELECT sequence FROM outbox_event WHERE org_id = $org_id ORDER BY sequence DESC LIMIT 1;`,
		map[string]any{"org_id": p.OrgID})
	rows, err = decodeRows(res, qerr)
	if err != nil {
		return RecordResult{}, fmt.Errorf("events: read outbox sequence head: %w", err)
	}
	if len(rows) > 0 {
		lastSeq, ok := intValue(rows[0]["sequence"])
		if !ok {
			return RecordResult{}, fmt.Errorf("events: decode outbox sequence head: unexpected %T", rows[0]["sequence"])
		}
		outboxSeq = lastSeq + 1
	}

	if err := tx.Exec(ctx,
		`CREATE outbox_event SET
			id = $id,
			org_id = $org_id,
			workspace_id = IF $workspace_id = '' THEN NONE ELSE $workspace_id END,
			project_id = IF $project_id = '' THEN NONE ELSE $project_id END,
			sequence = $sequence,
			event_type = $event_type,
			entity_type = $entity_type,
			entity_id = $entity_id,
			payload_json = $payload_json;`,
		map[string]any{
			"id":           outboxID,
			"org_id":       p.OrgID,
			"workspace_id": p.WorkspaceID,
			"project_id":   p.ProjectID,
			"sequence":     outboxSeq,
			"event_type":   p.Outbox.EventType,
			"entity_type":  p.Outbox.EntityType,
			"entity_id":    p.Outbox.EntityID,
			"payload_json": string(outboxPayloadJSON),
		}); err != nil {
		return RecordResult{}, fmt.Errorf("events: insert outbox_event: %w", err)
	}

	result.OutboxEventID = outboxID
	result.OutboxSequence = outboxSeq
	return result, nil
}

// VerifyChain reads every audit_event in chainID ordered by chain_seq and
// verifies that sequences are contiguous from 1, previous_hash links are intact
// (the first event links to 64 lowercase zeros), and each stored hash matches
// the recomputed canonical v1 hash. An empty chain (no rows) returns nil. The
// first broken event is reported by event ID and sequence number.
func VerifyChain(ctx context.Context, s *store.Store, chainID string) error {
	if s == nil {
		return errors.New("events: store is required")
	}
	if strings.TrimSpace(chainID) == "" {
		return errors.New("events: chain id is required")
	}
	res, err := s.Query(ctx,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, chain_id, chain_seq,
			actor_principal_id, actor_kind, action, resource_type, resource_id, outcome,
			request_id, trace_id, before_hash, after_hash, metadata_json,
			previous_hash, hash
		FROM audit_event WHERE chain_id = $chain_id ORDER BY chain_seq ASC;`,
		map[string]any{"chain_id": chainID})
	rows, err := decodeRows(res, err)
	if err != nil {
		return fmt.Errorf("events: read audit chain %q: %w", chainID, err)
	}

	expectedSeq := 1
	expectedPrev := genesisHash
	for _, row := range rows {
		eventID := stringValue(row["id"])
		seq, ok := intValue(row["chain_seq"])
		if !ok {
			return fmt.Errorf("events: audit chain %q: event %q at position %d has invalid chain_seq %v",
				chainID, eventID, expectedSeq, row["chain_seq"])
		}
		if seq != expectedSeq {
			return fmt.Errorf("events: audit chain %q: event %q (seq %d): non-contiguous chain_seq, expected %d at this position",
				chainID, eventID, seq, expectedSeq)
		}

		rowChainID := stringValue(row["chain_id"])
		if rowChainID != chainID {
			return fmt.Errorf("events: audit chain %q: event %q (seq %d) belongs to chain %q",
				chainID, eventID, seq, rowChainID)
		}

		prev := stringValue(row["previous_hash"])
		if prev != expectedPrev {
			return fmt.Errorf("events: audit chain %q: event %q (seq %d) has previous_hash %q, want %q",
				chainID, eventID, seq, prev, expectedPrev)
		}

		metadataRaw := "{}"
		if v, ok := row["metadata_json"]; ok && v != nil {
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("events: audit chain %q: event %q (seq %d) has invalid metadata_json type %T",
					chainID, eventID, seq, v)
			}
			if s != "" {
				metadataRaw = s
			}
		}
		if !json.Valid([]byte(metadataRaw)) {
			return fmt.Errorf("events: audit chain %q: event %q (seq %d) has invalid metadata_json",
				chainID, eventID, seq)
		}

		p := RecordParams{
			OrgID:            stringValue(row["org_id"]),
			WorkspaceID:      stringValue(row["workspace_id"]),
			ProjectID:        stringValue(row["project_id"]),
			ActorPrincipalID: stringValue(row["actor_principal_id"]),
			ActorKind:        stringValue(row["actor_kind"]),
			Action:           stringValue(row["action"]),
			ResourceType:     stringValue(row["resource_type"]),
			ResourceID:       stringValue(row["resource_id"]),
			Outcome:          stringValue(row["outcome"]),
			RequestID:        stringValue(row["request_id"]),
			TraceID:          stringValue(row["trace_id"]),
			BeforeHash:       stringValue(row["before_hash"]),
			AfterHash:        stringValue(row["after_hash"]),
		}
		computed, err := computeAuditHash(chainID, seq, p, []byte(metadataRaw))
		if err != nil {
			return fmt.Errorf("events: audit chain %q: event %q (seq %d): recompute hash: %w",
				chainID, eventID, seq, err)
		}
		storedHash := stringValue(row["hash"])
		if storedHash != computed {
			return fmt.Errorf("events: audit chain %q: event %q (seq %d) hash mismatch: stored %q, computed %q",
				chainID, eventID, seq, storedHash, computed)
		}

		expectedSeq++
		expectedPrev = storedHash
	}
	return nil
}

func validateRecordParams(p RecordParams) error {
	required := []struct {
		name  string
		value string
	}{
		{"org_id", p.OrgID},
		{"actor_principal_id", p.ActorPrincipalID},
		{"actor_kind", p.ActorKind},
		{"action", p.Action},
		{"resource_type", p.ResourceType},
		{"resource_id", p.ResourceID},
		{"outcome", p.Outcome},
		{"request_id", p.RequestID},
	}
	for _, field := range required {
		if strings.TrimSpace(field.value) == "" {
			return apperr.Invalid("events: " + field.name + " is required")
		}
	}
	if p.Outbox != nil {
		outboxRequired := []struct {
			name  string
			value string
		}{
			{"outbox.event_type", p.Outbox.EventType},
			{"outbox.entity_type", p.Outbox.EntityType},
			{"outbox.entity_id", p.Outbox.EntityID},
		}
		for _, field := range outboxRequired {
			if strings.TrimSpace(field.value) == "" {
				return apperr.Invalid("events: " + field.name + " is required")
			}
		}
	}
	return nil
}

// canonicalMetadataJSON encodes nil/empty maps as {} and otherwise uses
// encoding/json's deterministic map-key ordering with HTML escaping disabled
// and no trailing newline.
func canonicalMetadataJSON(m map[string]any) ([]byte, error) {
	if len(m) == 0 {
		return []byte("{}"), nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func computeAuditHash(chainID string, chainSeq int, p RecordParams, metadataJSON []byte) (string, error) {
	if len(metadataJSON) == 0 {
		metadataJSON = []byte("{}")
	}
	doc := auditHashDocument{
		Version:          auditHashVersion,
		ChainID:          chainID,
		ChainSeq:         chainSeq,
		OrgID:            p.OrgID,
		WorkspaceID:      p.WorkspaceID,
		ProjectID:        p.ProjectID,
		ActorPrincipalID: p.ActorPrincipalID,
		ActorKind:        p.ActorKind,
		Action:           p.Action,
		ResourceType:     p.ResourceType,
		ResourceID:       p.ResourceID,
		Outcome:          p.Outcome,
		RequestID:        p.RequestID,
		TraceID:          p.TraceID,
		BeforeHash:       p.BeforeHash,
		AfterHash:        p.AfterHash,
		Metadata:         json.RawMessage(metadataJSON),
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	canonical := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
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
