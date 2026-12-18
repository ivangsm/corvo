package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	defaultAuditPageLimit = 50
	maxAuditPageLimit     = 200
)

type auditEvent struct {
	ID               string `json:"id"`
	OrgID            string `json:"org_id"`
	WorkspaceID      string `json:"workspace_id"`
	ProjectID        string `json:"project_id"`
	ChainID          string `json:"chain_id"`
	ChainSeq         int    `json:"chain_seq"`
	ActorPrincipalID string `json:"actor_principal_id"`
	ActorKind        string `json:"actor_kind"`
	Action           string `json:"action"`
	ResourceType     string `json:"resource_type"`
	ResourceID       string `json:"resource_id"`
	Outcome          string `json:"outcome"`
	RequestID        string `json:"request_id"`
	TraceID          string `json:"trace_id"`
	BeforeHash       string `json:"before_hash"`
	AfterHash        string `json:"after_hash"`
	MetadataJSON     string `json:"metadata_json"`
	PreviousHash     string `json:"previous_hash"`
	Hash             string `json:"hash"`
	CreatedAt        string `json:"created_at"`
}

type listAuditEventsResponse struct {
	Events       []auditEvent `json:"events"`
	NextAfterSeq int          `json:"next_after_seq"`
}

type verifyAuditChainResponse struct {
	Verified bool   `json:"verified"`
	ChainID  string `json:"chain_id"`
}

func parseAuditPageLimit(raw string) (int, error) {
	if raw == "" {
		return defaultAuditPageLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, apperr.Invalid("limit must be an integer")
	}
	if limit < 1 || limit > maxAuditPageLimit {
		return 0, apperr.Invalid(fmt.Sprintf("limit must be between 1 and %d", maxAuditPageLimit))
	}
	return limit, nil
}

func parseAfterSequence(field, raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, apperr.Invalid(field + " must be a non-negative integer")
	}
	return value, nil
}

func (s *server) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.store == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("audit store unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit", "after_seq")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseAuditPageLimit(query["limit"])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	afterSeq, err := parseAfterSequence("after_seq", query["after_seq"])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	chainID := events.ChainID(events.RecordParams{OrgID: ac.actor.OrgID, ProjectID: project.ID})
	res, qerr := s.store.Query(r.Context(),
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, chain_id, chain_seq,
			actor_principal_id, actor_kind, action, resource_type, resource_id, outcome,
			request_id, trace_id, before_hash, after_hash, metadata_json,
			previous_hash, hash, type::string(created_at) AS created_at
		FROM audit_event
		WHERE org_id = $org_id AND project_id = $project_id AND chain_id = $chain_id
			AND chain_seq > $after_seq
		ORDER BY chain_seq ASC LIMIT $limit;`,
		map[string]any{
			"org_id":     ac.actor.OrgID,
			"project_id": project.ID,
			"chain_id":   chainID,
			"after_seq":  afterSeq,
			"limit":      limit,
		})
	rows, err := decodeStoreRows(res, qerr)
	if err != nil {
		httpapi.WriteError(w, r, apperr.Internal("failed to read audit events").WithCause(err))
		return
	}
	records := make([]auditEvent, 0, len(rows))
	nextAfterSeq := afterSeq
	for _, row := range rows {
		chainSeq, ok := intRowValue(row["chain_seq"])
		if !ok {
			httpapi.WriteError(w, r, apperr.Internal("failed to decode audit events").WithCause(fmt.Errorf("unexpected chain_seq type %T", row["chain_seq"])))
			return
		}
		records = append(records, auditEvent{
			ID:               stringRowValue(row["id"]),
			OrgID:            stringRowValue(row["org_id"]),
			WorkspaceID:      stringRowValue(row["workspace_id"]),
			ProjectID:        stringRowValue(row["project_id"]),
			ChainID:          stringRowValue(row["chain_id"]),
			ChainSeq:         chainSeq,
			ActorPrincipalID: stringRowValue(row["actor_principal_id"]),
			ActorKind:        stringRowValue(row["actor_kind"]),
			Action:           stringRowValue(row["action"]),
			ResourceType:     stringRowValue(row["resource_type"]),
			ResourceID:       stringRowValue(row["resource_id"]),
			Outcome:          stringRowValue(row["outcome"]),
			RequestID:        stringRowValue(row["request_id"]),
			TraceID:          stringRowValue(row["trace_id"]),
			BeforeHash:       stringRowValue(row["before_hash"]),
			AfterHash:        stringRowValue(row["after_hash"]),
			MetadataJSON:     stringRowValue(row["metadata_json"]),
			PreviousHash:     stringRowValue(row["previous_hash"]),
			Hash:             stringRowValue(row["hash"]),
			CreatedAt:        stringRowValue(row["created_at"]),
		})
		nextAfterSeq = chainSeq
	}
	httpapi.WriteJSON(w, http.StatusOK, listAuditEventsResponse{
		Events:       records,
		NextAfterSeq: nextAfterSeq,
	})
}

func (s *server) handleVerifyAuditChain(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.store == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("audit store unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	chainID := events.ChainID(events.RecordParams{OrgID: ac.actor.OrgID, ProjectID: project.ID})
	if err := events.VerifyChain(r.Context(), s.store, chainID); err != nil {
		if errors.Is(err, events.ErrChainIntegrity) {
			conflict := apperr.New(apperr.CodeConflict, "audit chain verification failed").WithRetryable(false)
			if reason := auditVerificationReason(err); reason != "" {
				conflict = conflict.WithDetails(map[string]any{"reason": reason})
			}
			httpapi.WriteError(w, r, conflict)
			return
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrClosed) {
			httpapi.WriteError(w, r, apperr.Unavailable("audit chain verification unavailable"))
			return
		}
		httpapi.WriteError(w, r, apperr.Internal("audit chain verification failed").WithCause(err))
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, verifyAuditChainResponse{
		Verified: true,
		ChainID:  chainID,
	})
}

// auditVerificationReason returns a controlled reason only for typed audit
// chain integrity failures. Arbitrary operational error messages are never
// surfaced through the API.
func auditVerificationReason(err error) string {
	if err == nil {
		return ""
	}
	var integrity *events.ChainIntegrityError
	if !errors.As(err, &integrity) {
		return ""
	}
	reason := "audit chain integrity violation"
	if integrity.Reason != "" {
		reason += ": " + integrity.Reason
	}
	if integrity.EventID != "" {
		reason = fmt.Sprintf("audit chain integrity violation (%s) at event %s (seq %d)",
			orDefault(integrity.Reason, "invalid chain"), integrity.EventID, integrity.Seq)
	}
	return reason
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func decodeStoreRows(res *[]surrealdb.QueryResult[any], err error) ([]map[string]any, error) {
	if err != nil {
		return nil, err
	}
	if res == nil || len(*res) == 0 {
		return nil, fmt.Errorf("query returned no result")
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

func intRowValue(v any) (int, bool) {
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

func stringRowValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
