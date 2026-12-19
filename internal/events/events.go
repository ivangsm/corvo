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

// TokenScope restricts what a scoped API token may access. Type is
// "workspace" or "project", Access is "read" or "write"; write implies read.
// An empty Actor.Scopes slice means the token is unrestricted within its
// organization (legacy/admin behavior).
type TokenScope struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Access string `json:"access"`
}

// Actor identifies the principal that performed an action.
type Actor struct {
	PrincipalID string
	OrgID       string
	Kind        string
	Role        string
	TokenID     string
	Scopes      []TokenScope
}

// TokenScoped reports whether the actor is acting through a restricted token.
func (a Actor) TokenScoped() bool { return len(a.Scopes) > 0 }

// AllowsWorkspace reports whether the actor may access workspaceID with the
// requested write capability. Read access also matches write grants.
func (a Actor) AllowsWorkspace(workspaceID string, write bool) bool {
	if len(a.Scopes) == 0 {
		return true
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return false
	}
	for _, scope := range a.Scopes {
		if scope.Type == "workspace" && scope.ID == workspaceID && scopeAllowsAccess(scope.Access, write) {
			return true
		}
	}
	return false
}

// AllowsProject reports whether the actor may access projectID in workspaceID
// with the requested write capability. A workspace grant covers each project
// in that workspace, including projects created later.
func (a Actor) AllowsProject(projectID, workspaceID string, write bool) bool {
	if len(a.Scopes) == 0 {
		return true
	}
	projectID = strings.TrimSpace(projectID)
	workspaceID = strings.TrimSpace(workspaceID)
	if projectID == "" {
		return false
	}
	for _, scope := range a.Scopes {
		if !scopeAllowsAccess(scope.Access, write) {
			continue
		}
		if scope.Type == "project" && scope.ID == projectID {
			return true
		}
		if scope.Type == "workspace" && workspaceID != "" && scope.ID == workspaceID {
			return true
		}
	}
	return false
}

// AllowsScope reports whether the actor may access a resource located in
// workspaceID and/or projectID. Scoped tokens cannot access org-wide resources
// without a workspace/project grant.
func (a Actor) AllowsScope(workspaceID, projectID string, write bool) bool {
	if len(a.Scopes) == 0 {
		return true
	}
	if strings.TrimSpace(projectID) != "" {
		return a.AllowsProject(projectID, workspaceID, write)
	}
	if strings.TrimSpace(workspaceID) != "" {
		return a.AllowsWorkspace(workspaceID, write)
	}
	return false
}

func scopeAllowsAccess(access string, write bool) bool {
	access = strings.ToLower(strings.TrimSpace(access))
	if write {
		return access == "write"
	}
	return access == "read" || access == "write"
}

// IsAdminActor reports whether actor is an administrative human principal:
// Kind must be "human" (trimmed, case-insensitive) and Role must be "owner" or
// "admin" (trimmed, case-insensitive). Agent and member actors are never
// administrative, regardless of role text.
func IsAdminActor(actor Actor) bool {
	if !strings.EqualFold(strings.TrimSpace(actor.Kind), "human") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(actor.Role)) {
	case "owner", "admin":
		return true
	default:
		return false
	}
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
	// auditHashVersionV1 is the legacy canonical audit hash format marker. v1
	// excluded previous_hash from the hashed preimage; it remains verifiable for
	// existing audit_event rows.
	auditHashVersionV1 = "corvo.audit.v1"
	// auditHashVersionV2 includes previous_hash in the hashed preimage so a
	// tamperer cannot rewrite an earlier event and only adjust the next row's
	// previous_hash without invalidating later hashes.
	auditHashVersionV2 = "corvo.audit.v2"
	// auditHashVersion is the format used for newly recorded audit events.
	auditHashVersion = auditHashVersionV2
	// genesisHash is the previous_hash of the first event in every chain.
	genesisHash = "0000000000000000000000000000000000000000000000000000000000000000"
	// verifyChainBatchSize bounds each VerifyChain page query.
	verifyChainBatchSize = 500
)

// auditHashDocument is the canonical JSON document hashed for each v1 audit
// event.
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
// VerifyChain, but is intentionally not part of the v1 hashed document.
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

// auditHashDocumentV2 is the canonical JSON document hashed for v2 audit
// events. It is identical to v1 except version is "corvo.audit.v2" and the
// previous_hash link is included in the preimage alongside metadata.
type auditHashDocumentV2 struct {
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
	PreviousHash     string          `json:"previous_hash"`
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
	results, err := w.RecordManyTx(ctx, tx, []RecordParams{p})
	if err != nil {
		return RecordResult{}, err
	}
	return results[0], nil
}

// RecordManyTx writes one or more audit events (and their optional outbox
// events) inside tx using batched inserts and a single read of each touched
// chain/outbox sequence head. All params are validated and canonicalized before
// any write so an invalid batch creates no partial rows. Chain sequences and
// per-organization outbox sequences are assigned in input order.
func (w *Writer) RecordManyTx(ctx context.Context, tx *store.Tx, params []RecordParams) ([]RecordResult, error) {
	if tx == nil {
		return nil, apperr.Invalid("events: transaction is required")
	}
	if len(params) == 0 {
		return []RecordResult{}, nil
	}
	prepared := make([]preparedEvent, len(params))
	for i, p := range params {
		if err := validateRecordParams(p); err != nil {
			return nil, err
		}
		metadataJSON, err := canonicalMetadataJSON(p.Metadata)
		if err != nil {
			return nil, apperr.Invalid(fmt.Sprintf("events: metadata is not JSON-serializable: %v", err))
		}
		var outboxPayloadJSON []byte
		if p.Outbox != nil {
			outboxPayloadJSON, err = canonicalMetadataJSON(p.Outbox.Payload)
			if err != nil {
				return nil, apperr.Invalid(fmt.Sprintf("events: outbox payload is not JSON-serializable: %v", err))
			}
		}
		auditID, err := id.New(id.PrefixAuditEvent)
		if err != nil {
			return nil, fmt.Errorf("events: generate audit event id: %w", err)
		}
		var outboxID string
		if p.Outbox != nil {
			outboxID, err = id.New(id.PrefixOutboxEvent)
			if err != nil {
				return nil, fmt.Errorf("events: generate outbox event id: %w", err)
			}
		}
		prepared[i] = preparedEvent{
			params:            p,
			metadataJSON:      metadataJSON,
			outboxPayloadJSON: outboxPayloadJSON,
			auditID:           auditID,
			outboxID:          outboxID,
			chainID:           ChainID(p),
		}
	}

	type chainHead struct {
		seq  int
		hash string
	}
	chainHeads := make(map[string]chainHead)
	orgSeqs := make(map[string]int)
	for i := range prepared {
		ev := &prepared[i]
		head, ok := chainHeads[ev.chainID]
		if !ok {
			res, qerr := tx.Query(ctx,
				`SELECT chain_seq, hash FROM audit_event WHERE chain_id = $chain_id ORDER BY chain_seq DESC LIMIT 1;`,
				map[string]any{"chain_id": ev.chainID})
			rows, err := decodeRows(res, qerr)
			if err != nil {
				return nil, fmt.Errorf("events: read audit chain head: %w", err)
			}
			head = chainHead{seq: 0, hash: genesisHash}
			if len(rows) > 0 {
				lastSeq, ok := intValue(rows[0]["chain_seq"])
				if !ok {
					return nil, fmt.Errorf("events: decode audit chain head sequence: unexpected %T", rows[0]["chain_seq"])
				}
				lastHash, ok := rows[0]["hash"].(string)
				if !ok || lastHash == "" {
					return nil, fmt.Errorf("events: decode audit chain head hash: unexpected %T", rows[0]["hash"])
				}
				head.seq = lastSeq
				head.hash = lastHash
			}
		}
		ev.chainSeq = head.seq + 1
		ev.previousHash = head.hash
		hash, err := computeAuditHashV2(ev.chainID, ev.chainSeq, ev.previousHash, ev.params, ev.metadataJSON)
		if err != nil {
			return nil, apperr.Invalid(fmt.Sprintf("events: compute audit hash: %v", err))
		}
		ev.auditHash = hash
		chainHeads[ev.chainID] = chainHead{seq: ev.chainSeq, hash: hash}
		if ev.params.Outbox != nil {
			if _, ok := orgSeqs[ev.params.OrgID]; !ok {
				res, qerr := tx.Query(ctx,
					`SELECT sequence FROM outbox_event WHERE org_id = $org_id ORDER BY sequence DESC LIMIT 1;`,
					map[string]any{"org_id": ev.params.OrgID})
				rows, err := decodeRows(res, qerr)
				if err != nil {
					return nil, fmt.Errorf("events: read outbox sequence head: %w", err)
				}
				lastSeq := 0
				if len(rows) > 0 {
					lastSeq, ok = intValue(rows[0]["sequence"])
					if !ok {
						return nil, fmt.Errorf("events: decode outbox sequence head: unexpected %T", rows[0]["sequence"])
					}
				}
				orgSeqs[ev.params.OrgID] = lastSeq
			}
			orgSeqs[ev.params.OrgID]++
			ev.outboxSeq = orgSeqs[ev.params.OrgID]
		}
	}

	auditRows := make([]map[string]any, 0, len(prepared))
	outboxRows := make([]map[string]any, 0, len(prepared))
	results := make([]RecordResult, len(prepared))
	for i := range prepared {
		ev := &prepared[i]
		row := map[string]any{
			"id":                 ev.auditID,
			"org_id":             ev.params.OrgID,
			"chain_id":           ev.chainID,
			"chain_seq":          ev.chainSeq,
			"actor_principal_id": ev.params.ActorPrincipalID,
			"actor_kind":         ev.params.ActorKind,
			"action":             ev.params.Action,
			"resource_type":      ev.params.ResourceType,
			"resource_id":        ev.params.ResourceID,
			"outcome":            ev.params.Outcome,
			"request_id":         ev.params.RequestID,
			"metadata_json":      string(ev.metadataJSON),
			"previous_hash":      ev.previousHash,
			"hash":               ev.auditHash,
			"hash_version":       auditHashVersionV2,
		}
		if ev.params.WorkspaceID != "" {
			row["workspace_id"] = ev.params.WorkspaceID
		}
		if ev.params.ProjectID != "" {
			row["project_id"] = ev.params.ProjectID
		}
		if ev.params.TraceID != "" {
			row["trace_id"] = ev.params.TraceID
		}
		if ev.params.BeforeHash != "" {
			row["before_hash"] = ev.params.BeforeHash
		}
		if ev.params.AfterHash != "" {
			row["after_hash"] = ev.params.AfterHash
		}
		auditRows = append(auditRows, row)
		results[i] = RecordResult{AuditEventID: ev.auditID, AuditHash: ev.auditHash}
		if ev.params.Outbox == nil {
			continue
		}
		outRow := map[string]any{
			"id":           ev.outboxID,
			"org_id":       ev.params.OrgID,
			"sequence":     ev.outboxSeq,
			"event_type":   ev.params.Outbox.EventType,
			"entity_type":  ev.params.Outbox.EntityType,
			"entity_id":    ev.params.Outbox.EntityID,
			"payload_json": string(ev.outboxPayloadJSON),
		}
		if ev.params.WorkspaceID != "" {
			outRow["workspace_id"] = ev.params.WorkspaceID
		}
		if ev.params.ProjectID != "" {
			outRow["project_id"] = ev.params.ProjectID
		}
		outboxRows = append(outboxRows, outRow)
		results[i].OutboxEventID = ev.outboxID
		results[i].OutboxSequence = ev.outboxSeq
	}

	if err := tx.Exec(ctx, `INSERT INTO audit_event $rows;`, map[string]any{"rows": auditRows}); err != nil {
		return nil, fmt.Errorf("events: insert audit_event: %w", err)
	}
	if len(outboxRows) > 0 {
		if err := tx.Exec(ctx, `INSERT INTO outbox_event $rows;`, map[string]any{"rows": outboxRows}); err != nil {
			return nil, fmt.Errorf("events: insert outbox_event: %w", err)
		}
	}
	return results, nil
}

type preparedEvent struct {
	params            RecordParams
	metadataJSON      []byte
	outboxPayloadJSON []byte
	auditID           string
	outboxID          string
	chainID           string
	chainSeq          int
	previousHash      string
	auditHash         string
	outboxSeq         int
}

// ErrChainIntegrity identifies audit hash-chain integrity failures returned by
// VerifyChain, as distinct from operational store or cancellation errors.
var ErrChainIntegrity = errors.New("events: audit chain integrity violation")

// ChainIntegrityError describes a detected audit hash-chain integrity
// violation. Reason is a controlled summary safe to surface to API callers.
type ChainIntegrityError struct {
	ChainID string
	EventID string
	Seq     int
	Reason  string
	Message string
	Cause   error
}

func (e *ChainIntegrityError) Error() string { return e.Message }

func (e *ChainIntegrityError) Unwrap() error { return e.Cause }

func (e *ChainIntegrityError) Is(target error) bool { return target == ErrChainIntegrity }

func integrityError(chainID, eventID string, seq int, reason, message string, cause error) error {
	return &ChainIntegrityError{
		ChainID: chainID,
		EventID: eventID,
		Seq:     seq,
		Reason:  reason,
		Message: message,
		Cause:   cause,
	}
}

// VerifyChain reads audit_event rows in chainID in bounded sequence batches and
// verifies that sequences are contiguous from 1, previous_hash links are intact
// (the first event links to 64 lowercase zeros), and each stored hash matches
// the recomputed canonical hash for its recorded hash_version (v1 legacy and
// v2 current, both supported in the same chain). An empty chain (no rows)
// returns nil. The first broken event is reported by event ID and sequence
// number as a *ChainIntegrityError matching ErrChainIntegrity; store and
// cancellation failures are returned as ordinary operational errors.
func VerifyChain(ctx context.Context, s *store.Store, chainID string) error {
	if s == nil {
		return errors.New("events: store is required")
	}
	if strings.TrimSpace(chainID) == "" {
		return errors.New("events: chain id is required")
	}
	expectedSeq := 1
	expectedPrev := genesisHash
	for {
		res, err := s.Query(ctx,
			`SELECT record::id(id) AS id, org_id, workspace_id, project_id, chain_id, chain_seq,
				actor_principal_id, actor_kind, action, resource_type, resource_id, outcome,
				request_id, trace_id, before_hash, after_hash, metadata_json,
				previous_hash, hash, hash_version
			FROM audit_event WHERE chain_id = $chain_id AND chain_seq >= $after_seq
			ORDER BY chain_seq ASC LIMIT $limit;`,
			map[string]any{
				"chain_id":  chainID,
				"after_seq": expectedSeq,
				"limit":     verifyChainBatchSize,
			})
		rows, err := decodeRows(res, err)
		if err != nil {
			return fmt.Errorf("events: read audit chain %q: %w", chainID, err)
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			eventID := stringValue(row["id"])
			seq, ok := intValue(row["chain_seq"])
			if !ok {
				return integrityError(chainID, eventID, expectedSeq, "invalid chain_seq",
					fmt.Sprintf("events: audit chain %q: event %q at position %d has invalid chain_seq %v",
						chainID, eventID, expectedSeq, row["chain_seq"]), nil)
			}
			if seq != expectedSeq {
				return integrityError(chainID, eventID, seq, "non-contiguous chain_seq",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d): non-contiguous chain_seq, expected %d at this position",
						chainID, eventID, seq, expectedSeq), nil)
			}

			rowChainID := stringValue(row["chain_id"])
			if rowChainID != chainID {
				return integrityError(chainID, eventID, seq, "chain id mismatch",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d) belongs to chain %q",
						chainID, eventID, seq, rowChainID), nil)
			}

			prev := stringValue(row["previous_hash"])
			if prev != expectedPrev {
				return integrityError(chainID, eventID, seq, "previous_hash mismatch",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d) has previous_hash %q, want %q",
						chainID, eventID, seq, prev, expectedPrev), nil)
			}

			metadataRaw := "{}"
			if v, ok := row["metadata_json"]; ok && v != nil {
				s, ok := v.(string)
				if !ok {
					return integrityError(chainID, eventID, seq, "invalid metadata_json",
						fmt.Sprintf("events: audit chain %q: event %q (seq %d) has invalid metadata_json type %T",
							chainID, eventID, seq, v), nil)
				}
				if s != "" {
					metadataRaw = s
				}
			}
			if !json.Valid([]byte(metadataRaw)) {
				return integrityError(chainID, eventID, seq, "invalid metadata_json",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d) has invalid metadata_json",
						chainID, eventID, seq), nil)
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
			hashVersion := stringValue(row["hash_version"])
			if hashVersion == "" {
				hashVersion = auditHashVersionV1
			}
			var computed string
			switch hashVersion {
			case auditHashVersionV1:
				computed, err = computeAuditHashV1(chainID, seq, p, []byte(metadataRaw))
			case auditHashVersionV2:
				computed, err = computeAuditHashV2(chainID, seq, prev, p, []byte(metadataRaw))
			default:
				return integrityError(chainID, eventID, seq, "unsupported hash_version",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d) has unsupported hash_version %q",
						chainID, eventID, seq, hashVersion), nil)
			}
			if err != nil {
				return integrityError(chainID, eventID, seq, "hash recomputation failed",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d): recompute hash: %v",
						chainID, eventID, seq, err), err)
			}
			storedHash := stringValue(row["hash"])
			if storedHash != computed {
				return integrityError(chainID, eventID, seq, "hash mismatch",
					fmt.Sprintf("events: audit chain %q: event %q (seq %d) hash mismatch: stored %q, computed %q",
						chainID, eventID, seq, storedHash, computed), nil)
			}

			expectedSeq++
			expectedPrev = storedHash
		}
		if len(rows) < verifyChainBatchSize {
			return nil
		}
	}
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

func computeAuditHashV1(chainID string, chainSeq int, p RecordParams, metadataJSON []byte) (string, error) {
	if len(metadataJSON) == 0 {
		metadataJSON = []byte("{}")
	}
	doc := auditHashDocument{
		Version:          auditHashVersionV1,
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
	return encodeAuditHashDocument(doc)
}

func computeAuditHashV2(chainID string, chainSeq int, previousHash string, p RecordParams, metadataJSON []byte) (string, error) {
	if len(metadataJSON) == 0 {
		metadataJSON = []byte("{}")
	}
	doc := auditHashDocumentV2{
		Version:          auditHashVersionV2,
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
		PreviousHash:     previousHash,
		Metadata:         json.RawMessage(metadataJSON),
	}
	return encodeAuditHashDocument(doc)
}

func encodeAuditHashDocument(doc any) (string, error) {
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
