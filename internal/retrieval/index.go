package retrieval

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/store"
)

var (
	// ErrIndexStale marks an indexing attempt whose revision is no longer the
	// current memory head.
	ErrIndexStale = errors.New("retrieval: memory revision is stale")
	// ErrIndexArchived marks an indexing attempt for an archived memory.
	ErrIndexArchived = errors.New("retrieval: memory is archived")
)

type embeddingPlan struct {
	statuses []string
	vectors  [][]float64
	model    string
	embedded int
	failed   int
	degraded bool
}

func (s *Service) planEmbeddings(ctx context.Context, texts []string) (embeddingPlan, error) {
	n := len(texts)
	plan := embeddingPlan{
		statuses: make([]string, n),
		vectors:  make([][]float64, n),
	}
	for i := range plan.statuses {
		plan.statuses[i] = statusFailed
	}
	if s.embedder == nil {
		for i := range plan.statuses {
			plan.statuses[i] = statusPending
		}
		plan.degraded = true
		return plan, nil
	}
	plan.model = s.embedder.Model()
	if s.embedder.Dimensions() != VectorDimensions {
		plan.failed = n
		plan.degraded = true
		return plan, nil
	}
	embedded, err := s.embedder.Embed(ctx, append([]string(nil), texts...))
	if err != nil {
		plan.failed = n
		plan.degraded = true
		return plan, fmt.Errorf("retrieval: embed chunks: %w", err)
	}
	if len(embedded) != n {
		plan.failed = n
		plan.degraded = true
		return plan, nil
	}
	for i := range texts {
		if !isFiniteVector(embedded[i], VectorDimensions) {
			plan.failed++
			continue
		}
		plan.statuses[i] = statusReady
		plan.vectors[i] = cloneVector(embedded[i])
		plan.embedded++
	}
	plan.degraded = plan.embedded != n
	return plan, nil
}

type chunkDraft struct {
	id        string
	vectorID  string
	index     int
	text      string
	tokens    int
	status    string
	vector    []float64
	hasVector bool
}

// IndexMemory atomically replaces the stored chunks and vectors for memoryID
// with the chunks of the given revision. Embedding failures degrade the
// result (pending/failed chunk statuses, no vector rows) but do not fail the
// index operation. The previous chunks and vectors remain intact if the
// transaction fails or is rolled back.
func (s *Service) IndexMemory(ctx context.Context, actor events.Actor, meta events.Meta, orgID, workspaceID, projectID, memoryID, memoryKey string, revisionSeq int, revisionHash, content string) (IndexResult, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return IndexResult{}, err
	}
	if _, err := requiredToken("workspace_id", workspaceID); err != nil {
		return IndexResult{}, err
	}
	if _, err := requiredToken("project_id", projectID); err != nil {
		return IndexResult{}, err
	}
	if _, err := requiredToken("memory_id", memoryID); err != nil {
		return IndexResult{}, err
	}
	key, err := requiredToken("memory_key", memoryKey)
	if err != nil {
		return IndexResult{}, err
	}
	if revisionSeq <= 0 {
		return IndexResult{}, apperr.Invalid("revision_seq must be greater than zero")
	}
	hash, err := requiredToken("revision_hash", revisionHash)
	if err != nil {
		return IndexResult{}, err
	}
	if strings.TrimSpace(content) == "" {
		return IndexResult{}, apperr.Invalid("content is required")
	}
	if len(content) > maxContentBytes {
		return IndexResult{}, apperr.Invalid(fmt.Sprintf("content exceeds maximum size of %d bytes", maxContentBytes))
	}

	scope, err := s.projectRead(ctx, orgID, projectID)
	if err != nil {
		return IndexResult{}, err
	}
	if scope.WorkspaceID != workspaceID {
		return IndexResult{}, apperr.NotFound("project not found")
	}

	if existing, ok, err := s.upToDateIndex(ctx, orgID, projectID, memoryID, key, revisionSeq, hash); err != nil {
		return IndexResult{}, err
	} else if ok {
		return existing, nil
	}

	texts := chunkText(content)
	if len(texts) == 0 {
		return IndexResult{}, apperr.Invalid("content is required")
	}
	plan, err := s.planEmbeddings(ctx, texts)
	if err != nil {
		return IndexResult{}, err
	}

	drafts := make([]chunkDraft, len(texts))
	for i, text := range texts {
		chunkID, err := newID(chunkIDPrefix)
		if err != nil {
			return IndexResult{}, err
		}
		draft := chunkDraft{
			id:     chunkID,
			index:  i,
			text:   text,
			tokens: estimateTokens(text),
			status: plan.statuses[i],
		}
		if plan.statuses[i] == statusReady {
			vectorID, err := newID(vectorIDPrefix)
			if err != nil {
				return IndexResult{}, err
			}
			draft.vectorID = vectorID
			draft.vector = plan.vectors[i]
			draft.hasVector = true
		}
		drafts[i] = draft
	}

	var result IndexResult
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		txScope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		if txScope.WorkspaceID != workspaceID {
			return apperr.NotFound("project not found")
		}

		// Validate inside the transaction that the memory is still active and
		// that this revision is still the current head before replacing chunks.
		memRows, err := queryRowsTx(ctx, tx,
			`SELECT archived, revision, head_hash FROM memory_entry
				WHERE id = type::record('memory_entry', $id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
			map[string]any{"id": memoryID, "org_id": orgID, "project_id": projectID})
		if err != nil {
			return fmt.Errorf("retrieval: validate memory revision: %w", err)
		}
		if len(memRows) > 0 {
			archived, ok := memRows[0]["archived"].(bool)
			if !ok {
				return fmt.Errorf("retrieval: decode memory archived: unexpected %T", memRows[0]["archived"])
			}
			if archived {
				return apperr.Conflict("memory is archived").WithCause(ErrIndexArchived)
			}
			rev, ok := intValue(memRows[0]["revision"])
			if !ok {
				return fmt.Errorf("retrieval: decode memory revision: unexpected %T", memRows[0]["revision"])
			}
			if rev != revisionSeq || stringValue(memRows[0]["head_hash"]) != hash {
				return apperr.Conflict("memory revision is stale").WithCause(ErrIndexStale)
			}
		}

		if err := tx.Exec(ctx,
			`DELETE memory_chunk_vector WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id;`,
			map[string]any{"org_id": orgID, "project_id": projectID, "memory_id": memoryID}); err != nil {
			return fmt.Errorf("retrieval: delete previous vectors: %w", err)
		}
		if err := tx.Exec(ctx,
			`DELETE memory_chunk WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id;`,
			map[string]any{"org_id": orgID, "project_id": projectID, "memory_id": memoryID}); err != nil {
			return fmt.Errorf("retrieval: delete previous chunks: %w", err)
		}

		chunkPayload := make([]map[string]any, 0, len(drafts))
		vectorPayload := make([]map[string]any, 0, len(drafts))
		for _, draft := range drafts {
			chunkPayload = append(chunkPayload, map[string]any{
				"id":               draft.id,
				"org_id":           orgID,
				"workspace_id":     workspaceID,
				"project_id":       projectID,
				"memory_id":        memoryID,
				"memory_key":       key,
				"revision_seq":     revisionSeq,
				"revision_hash":    hash,
				"chunk_index":      draft.index,
				"text":             draft.text,
				"token_estimate":   draft.tokens,
				"embedding_status": draft.status,
			})
			if !draft.hasVector {
				continue
			}
			vectorPayload = append(vectorPayload, map[string]any{
				"id":              draft.vectorID,
				"chunk_id":        draft.id,
				"org_id":          orgID,
				"workspace_id":    workspaceID,
				"project_id":      projectID,
				"memory_id":       memoryID,
				"memory_key":      key,
				"revision_seq":    revisionSeq,
				"revision_hash":   hash,
				"chunk_index":     draft.index,
				"text":            draft.text,
				"embedding":       draft.vector,
				"embedding_model": plan.model,
				"dimensions":      VectorDimensions,
			})
		}
		if err := tx.Exec(ctx, `INSERT INTO memory_chunk $rows;`, map[string]any{"rows": chunkPayload}); err != nil {
			return fmt.Errorf("retrieval: insert chunks: %w", err)
		}
		if len(vectorPayload) > 0 {
			if err := tx.Exec(ctx, `INSERT INTO memory_chunk_vector $rows;`, map[string]any{"rows": vectorPayload}); err != nil {
				return fmt.Errorf("retrieval: insert chunk vectors: %w", err)
			}
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+chunkProjection+` FROM memory_chunk
				WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id
				ORDER BY chunk_index ASC;`,
			map[string]any{"org_id": orgID, "project_id": projectID, "memory_id": memoryID})
		if err != nil {
			return fmt.Errorf("retrieval: read indexed chunks: %w", err)
		}
		if len(rows) != len(drafts) {
			return fmt.Errorf("retrieval: expected %d indexed chunks, found %d", len(drafts), len(rows))
		}
		chunks := make([]Chunk, 0, len(rows))
		for _, row := range rows {
			chunk, err := decodeChunk(row)
			if err != nil {
				return err
			}
			chunks = append(chunks, chunk)
		}

		metadata := map[string]any{
			"organization_id": orgID,
			"workspace_id":    workspaceID,
			"project_id":      projectID,
			"memory_id":       memoryID,
			"memory_key":      key,
			"key":             key,
			"revision_seq":    revisionSeq,
			"revision_hash":   hash,
			"chunk_count":     len(chunks),
			"embedded_count":  plan.embedded,
			"failed_count":    plan.failed,
			"degraded":        plan.degraded,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      workspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           actionMemoryIndex,
			ResourceType:     "memory",
			ResourceID:       memoryID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			AfterHash:        hash,
			Metadata:         metadata,
			Outbox: &events.OutboxInput{
				EventType:  "memory.indexed",
				EntityType: "memory",
				EntityID:   memoryID,
				Payload:    metadata,
			},
		}); err != nil {
			return err
		}

		result = IndexResult{
			MemoryID:     memoryID,
			MemoryKey:    key,
			RevisionSeq:  revisionSeq,
			RevisionHash: hash,
			Chunks:       chunks,
			Embedded:     plan.embedded,
			Failed:       plan.failed,
			Degraded:     plan.degraded,
		}
		return nil
	})
	if err != nil {
		return IndexResult{}, err
	}
	return result, nil
}

// upToDateIndex reports whether the stored chunks already match the requested
// revision (and have ready vectors when an embedder is configured), avoiding
// redundant embedding calls and chunk rewrites on replay.
func (s *Service) upToDateIndex(ctx context.Context, orgID, projectID, memoryID, key string, revisionSeq int, hash string) (IndexResult, bool, error) {
	st, err := s.requireStore()
	if err != nil {
		return IndexResult{}, false, err
	}
	memRows, err := queryRows(ctx, st,
		`SELECT archived, revision, head_hash FROM memory_entry
			WHERE id = type::record('memory_entry', $id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
		map[string]any{"id": memoryID, "org_id": orgID, "project_id": projectID})
	if err != nil {
		return IndexResult{}, false, fmt.Errorf("retrieval: validate memory revision: %w", err)
	}
	if len(memRows) > 0 {
		archived, ok := memRows[0]["archived"].(bool)
		if !ok {
			return IndexResult{}, false, fmt.Errorf("retrieval: decode memory archived: unexpected %T", memRows[0]["archived"])
		}
		if archived {
			return IndexResult{}, false, apperr.Conflict("memory is archived").WithCause(ErrIndexArchived)
		}
		rev, ok := intValue(memRows[0]["revision"])
		if !ok {
			return IndexResult{}, false, fmt.Errorf("retrieval: decode memory revision: unexpected %T", memRows[0]["revision"])
		}
		if rev != revisionSeq || stringValue(memRows[0]["head_hash"]) != hash {
			return IndexResult{}, false, apperr.Conflict("memory revision is stale").WithCause(ErrIndexStale)
		}
	}
	rows, err := queryRows(ctx, st,
		`SELECT `+chunkProjection+` FROM memory_chunk
			WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id
			ORDER BY chunk_index ASC;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "memory_id": memoryID})
	if err != nil {
		return IndexResult{}, false, fmt.Errorf("retrieval: read existing chunks: %w", err)
	}
	if len(rows) == 0 {
		return IndexResult{}, false, nil
	}
	chunks := make([]Chunk, 0, len(rows))
	allReady := true
	for _, row := range rows {
		chunk, err := decodeChunk(row)
		if err != nil {
			return IndexResult{}, false, err
		}
		if chunk.RevisionSeq != revisionSeq || chunk.RevisionHash != hash {
			return IndexResult{}, false, nil
		}
		if chunk.EmbeddingStatus != statusReady {
			allReady = false
		}
		chunks = append(chunks, chunk)
	}
	if s.embedder != nil {
		if s.embedder.Dimensions() != VectorDimensions || !allReady {
			return IndexResult{}, false, nil
		}
	}
	embedded, failed := 0, 0
	for _, chunk := range chunks {
		switch chunk.EmbeddingStatus {
		case statusReady:
			embedded++
		case statusFailed:
			failed++
		}
	}
	degraded := s.embedder == nil || failed > 0 || (s.embedder != nil && embedded != len(chunks))
	return IndexResult{
		MemoryID:     memoryID,
		MemoryKey:    key,
		RevisionSeq:  revisionSeq,
		RevisionHash: hash,
		Chunks:       chunks,
		Embedded:     embedded,
		Failed:       failed,
		Degraded:     degraded,
	}, true, nil
}
