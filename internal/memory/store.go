package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/store"
)

// Store creates a memory key or appends a revision to an existing key.
//
// On an existing key, ExpectedParentHash must equal the current head_hash unless
// Forced is true. A stale or missing expected parent hash returns
// apperr.StaleRevision with actionable details (current_hash, actual_head_hash,
// expected_parent_hash, current_content, diff). On an absent key,
// ExpectedParentHash must be nil or empty; Forced is ignored for creation and
// the genesis revision is always forced=false. Revision seq starts at 1, with
// parent_hash "" for the genesis revision and the previous revision hash after
// that.
//
// Links nil preserves existing active outgoing edges from the memory anchor.
// Links non-nil (including an empty slice) replaces the active outgoing edge set
// with the normalized, deduplicated input links. Links is always non-nil in the
// result.
func (s *Service) Store(ctx context.Context, actor events.Actor, meta events.Meta, in StoreInput) (StoreResult, error) {
	if err := requireActorOrg(actor, in.OrgID); err != nil {
		return StoreResult{}, err
	}
	if err := requireNonBlankID("project_id", in.ProjectID); err != nil {
		return StoreResult{}, err
	}
	if err := requireNonBlankID("workspace_id", in.WorkspaceID); err != nil {
		return StoreResult{}, err
	}
	key, err := requiredToken("key", in.Key)
	if err != nil {
		return StoreResult{}, err
	}
	if in.SkipRedaction && !events.IsAdminActor(actor) {
		return StoreResult{}, apperr.Forbidden("administrative human role (owner or admin) is required for skip_redaction")
	}
	redacted := false
	if !in.SkipRedaction {
		var changed bool
		in.Content, changed = redact.String(in.Content)
		redacted = redacted || changed
		in.Rationale, changed = redact.String(in.Rationale)
		redacted = redacted || changed
	}
	if err := requiredText("content", in.Content); err != nil {
		return StoreResult{}, err
	}
	digest, err := requiredToken("digest", in.Digest)
	if err != nil {
		return StoreResult{}, err
	}
	authorID, err := requiredToken("author_principal_id", in.AuthorPrincipalID)
	if err != nil {
		return StoreResult{}, err
	}
	authorKind, err := requiredToken("author_kind", in.AuthorKind)
	if err != nil {
		return StoreResult{}, err
	}
	linksProvided := in.Links != nil
	var normalizedLinks []LinkInput
	if linksProvided {
		normalizedLinks, err = normalizeLinks(in.Links)
		if err != nil {
			return StoreResult{}, err
		}
		if !in.SkipRedaction {
			for i := range normalizedLinks {
				var changed bool
				normalizedLinks[i].Evidence, changed = redact.String(normalizedLinks[i].Evidence)
				redacted = redacted || changed
			}
		}
	}

	var result StoreResult
	err = s.withTx(ctx, in.OrgID, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, in.OrgID, in.ProjectID)
		if err != nil {
			return err
		}
		if scope.WorkspaceID != in.WorkspaceID {
			return apperr.NotFound("project not found")
		}

		existing, found, err := getMemoryTx(ctx, tx, in.OrgID, in.ProjectID, key)
		if err != nil {
			return err
		}

		var (
			memoryID   string
			parentHash string
			seq        int
			oldHead    string
			created    bool
			forced     bool
		)
		if found {
			if existing.Archived {
				return apperr.Conflict("memory is archived; restore it before updating")
			}
			memoryID = existing.ID
			parentHash = existing.HeadHash
			seq = existing.Revision + 1
			oldHead = existing.HeadHash
			if !in.Forced {
				if in.ExpectedParentHash == nil || strings.TrimSpace(*in.ExpectedParentHash) == "" {
					return staleRevisionError(fmt.Sprintf(
						"memory %q head hash mismatch: expected_parent_hash is required to update existing memory (current head %s); re-read the memory or pass forced=true to overwrite",
						key, existing.HeadHash), key, existing.HeadHash, "", existing.Content, in.Content)
				}
				if *in.ExpectedParentHash != existing.HeadHash {
					return staleRevisionError(fmt.Sprintf(
						"memory %q revision is stale: expected_parent_hash %s does not match current head %s; re-read current content and retry with the current head hash, or pass forced=true to overwrite",
						key, *in.ExpectedParentHash, existing.HeadHash), key, existing.HeadHash, *in.ExpectedParentHash, existing.Content, in.Content)
				}
			}
			forced = in.Forced
			created = false
		} else {
			if in.ExpectedParentHash != nil && strings.TrimSpace(*in.ExpectedParentHash) != "" {
				return staleRevisionError(fmt.Sprintf(
					"memory %q does not exist; omit expected_parent_hash to create it", key),
					key, "", *in.ExpectedParentHash, "", in.Content)
			}
			memoryID, err = newID(id.PrefixMemory)
			if err != nil {
				return err
			}
			parentHash = genesisParentHash
			seq = 1
			oldHead = ""
			forced = false
			created = true
		}

		memoryAnchor, err := ensureAnchorTx(ctx, tx, in.OrgID, scope.WorkspaceID, in.ProjectID, "memory", key)
		if err != nil {
			return err
		}
		if linksProvided {
			if err := replaceMemoryLinksTx(ctx, tx, scope, in.OrgID, in.ProjectID, memoryAnchor.ID, normalizedLinks); err != nil {
				return err
			}
		}

		effectiveEdges, err := activeOutgoingEdgesTx(ctx, tx, in.OrgID, in.ProjectID, memoryAnchor.ID)
		if err != nil {
			return err
		}
		toIDs := make([]string, 0, len(effectiveEdges))
		for _, edge := range effectiveEdges {
			toIDs = append(toIDs, edge.ToAnchorID)
		}
		anchorMap, err := anchorsByIDsTx(ctx, tx, in.OrgID, in.ProjectID, toIDs)
		if err != nil {
			return err
		}
		linksSnapshot, err := snapshotLinks(effectiveEdges, anchorMap)
		if err != nil {
			return err
		}
		hash, err := computeRevisionHash(revisionHashParams{
			MemoryID:          memoryID,
			Key:               key,
			ProjectID:         in.ProjectID,
			Seq:               seq,
			ParentHash:        parentHash,
			Content:           in.Content,
			Digest:            digest,
			Rationale:         in.Rationale,
			AuthorPrincipalID: authorID,
			AuthorKind:        authorKind,
			Forced:            forced,
			LinksJSON:         linksSnapshot,
		})
		if err != nil {
			return apperr.Invalid(fmt.Sprintf("memory: compute revision hash: %v", err))
		}
		revisionID, err := newID(id.PrefixRevision)
		if err != nil {
			return err
		}

		var memoryRows []map[string]any
		if created {
			memoryRows, err = queryRowsTx(ctx, tx,
				`CREATE memory_entry SET
					id = $id,
					org_id = $org_id,
					workspace_id = $workspace_id,
					project_id = $project_id,
					key = $key,
					content = $content,
					digest = $digest,
					head_hash = $head_hash,
					revision = $revision,
					archived = false,
					created_by = $actor_id,
					updated_by = $actor_id RETURN AFTER;`,
				map[string]any{
					"id":           memoryID,
					"org_id":       in.OrgID,
					"workspace_id": scope.WorkspaceID,
					"project_id":   in.ProjectID,
					"key":          key,
					"content":      in.Content,
					"digest":       digest,
					"head_hash":    hash,
					"revision":     seq,
					"actor_id":     actor.PrincipalID,
				})
			if err != nil {
				return fmt.Errorf("memory: create memory entry: %w", err)
			}
		} else {
			memoryRows, err = queryRowsTx(ctx, tx,
				`UPDATE memory_entry SET
					content = $content,
					digest = $digest,
					head_hash = $head_hash,
					revision = $revision,
					updated_by = $actor_id,
					updated_at = time::now()
				WHERE id = type::record('memory_entry', $id) RETURN AFTER;`,
				map[string]any{
					"id":        memoryID,
					"content":   in.Content,
					"digest":    digest,
					"head_hash": hash,
					"revision":  seq,
					"actor_id":  actor.PrincipalID,
				})
			if err != nil {
				return fmt.Errorf("memory: update memory entry: %w", err)
			}
		}
		if len(memoryRows) != 1 {
			return fmt.Errorf("memory: memory entry %s not found after store", memoryID)
		}
		memory, err := decodeMemory(store.NormalizeRow(memoryRows[0]))
		if err != nil {
			return err
		}

		revisionRows, err := queryRowsTx(ctx, tx,
			`CREATE memory_revision SET
				id = $id,
				org_id = $org_id,
				workspace_id = $workspace_id,
				project_id = $project_id,
				memory_id = $memory_id,
				parent_hash = $parent_hash,
				hash = $hash,
				content = $content,
				digest = $digest,
				rationale = $rationale,
				author_principal_id = $author_principal_id,
				author_kind = $author_kind,
				seq = $seq,
				forced = $forced,
				links_json = $links_json RETURN AFTER;`,
			map[string]any{
				"id":                  revisionID,
				"org_id":              in.OrgID,
				"workspace_id":        scope.WorkspaceID,
				"project_id":          in.ProjectID,
				"memory_id":           memoryID,
				"parent_hash":         parentHash,
				"hash":                hash,
				"content":             in.Content,
				"digest":              digest,
				"rationale":           in.Rationale,
				"author_principal_id": authorID,
				"author_kind":         authorKind,
				"seq":                 seq,
				"forced":              forced,
				"links_json":          linksSnapshot,
			})
		if err != nil {
			return fmt.Errorf("memory: create memory revision: %w", err)
		}
		if len(revisionRows) != 1 {
			return fmt.Errorf("memory: revision %s not found after store", revisionID)
		}
		revision, err := decodeRevision(store.NormalizeRow(revisionRows[0]))
		if err != nil {
			return err
		}

		metaPayload := map[string]any{
			"organization_id":     in.OrgID,
			"workspace_id":        scope.WorkspaceID,
			"project_id":          in.ProjectID,
			"memory_id":           memoryID,
			"revision_id":         revisionID,
			"key":                 key,
			"revision":            seq,
			"hash":                hash,
			"digest":              digest,
			"created":             created,
			"forced":              forced,
			"author_principal_id": authorID,
			"author_kind":         authorKind,
			"link_count":          len(effectiveEdges),
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            in.OrgID,
			WorkspaceID:      scope.WorkspaceID,
			ProjectID:        in.ProjectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "memory.store",
			ResourceType:     "memory",
			ResourceID:       memoryID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			BeforeHash:       oldHead,
			AfterHash:        hash,
			Metadata:         metaPayload,
			Outbox: &events.OutboxInput{
				EventType:  "memory.stored",
				EntityType: "memory",
				EntityID:   memoryID,
				Payload:    metaPayload,
			},
		}); err != nil {
			return err
		}

		result = StoreResult{
			Memory:   memory,
			Revision: revision,
			Created:  created,
			Links:    effectiveEdges,
			Redacted: redacted,
		}
		return nil
	})
	if err != nil {
		return StoreResult{}, err
	}
	return result, nil
}

func staleRevisionError(message, key, currentHash, expectedHash, currentContent, proposedContent string) error {
	details := map[string]any{
		"key":                  key,
		"current_hash":         currentHash,
		"actual_head_hash":     currentHash,
		"expected_parent_hash": expectedHash,
		"current_content":      currentContent,
		"diff":                 lineDiff(currentContent, proposedContent),
	}
	return apperr.StaleRevision(message).WithDetails(details)
}

// Get returns the current head of a memory key, including archived entries.
func (s *Service) Get(ctx context.Context, actor events.Actor, orgID, projectID, key string) (Memory, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Memory{}, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return Memory{}, err
	}
	cleanKey, err := requiredToken("key", key)
	if err != nil {
		return Memory{}, err
	}
	if _, err := s.projectRead(ctx, orgID, projectID); err != nil {
		return Memory{}, err
	}
	st, err := s.requireStore()
	if err != nil {
		return Memory{}, err
	}
	rows, err := queryRows(ctx, st,
		`SELECT `+memoryProjection+` FROM memory_entry
			WHERE org_id = $org_id AND project_id = $project_id AND key = $key LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "key": cleanKey})
	if err != nil {
		return Memory{}, fmt.Errorf("memory: read memory entry: %w", err)
	}
	if len(rows) == 0 {
		return Memory{}, apperr.NotFound("memory not found")
	}
	return decodeMemory(rows[0])
}

// History returns every revision for a memory key ordered by seq ASC after
// verifying the contiguous sequence, parent_hash chain, recomputed hashes, and
// that the memory head matches the latest revision. The returned slice is
// non-nil.
func (s *Service) History(ctx context.Context, actor events.Actor, orgID, projectID, key string) ([]Revision, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return nil, err
	}
	cleanKey, err := requiredToken("key", key)
	if err != nil {
		return nil, err
	}
	if _, err := s.projectRead(ctx, orgID, projectID); err != nil {
		return nil, err
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, err
	}
	memRows, err := queryRows(ctx, st,
		`SELECT `+memoryProjection+` FROM memory_entry
			WHERE org_id = $org_id AND project_id = $project_id AND key = $key LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "key": cleanKey})
	if err != nil {
		return nil, fmt.Errorf("memory: read memory entry: %w", err)
	}
	if len(memRows) == 0 {
		return nil, apperr.NotFound("memory not found")
	}
	memory, err := decodeMemory(memRows[0])
	if err != nil {
		return nil, err
	}
	rows, err := queryRows(ctx, st,
		`SELECT `+revisionProjection+` FROM memory_revision
			WHERE org_id = $org_id AND project_id = $project_id AND memory_id = $memory_id
			ORDER BY seq ASC;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "memory_id": memory.ID})
	if err != nil {
		return nil, fmt.Errorf("memory: read memory revisions: %w", err)
	}
	revisions := make([]Revision, 0, len(rows))
	for _, row := range rows {
		rev, err := decodeRevision(row)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, rev)
	}
	if len(revisions) == 0 {
		return nil, integrityError("memory %s has no revisions", memory.ID)
	}
	expectedSeq := 1
	prevHash := genesisParentHash
	for _, rev := range revisions {
		if rev.Seq != expectedSeq {
			return nil, integrityError("memory %s revision %s has seq %d, want %d", memory.ID, rev.ID, rev.Seq, expectedSeq)
		}
		if rev.ParentHash != prevHash {
			return nil, integrityError("memory %s revision %s has parent_hash %q, want %q", memory.ID, rev.ID, rev.ParentHash, prevHash)
		}
		if rev.MemoryID != memory.ID || rev.OrgID != orgID || rev.ProjectID != projectID {
			return nil, integrityError("memory %s revision %s scope mismatch", memory.ID, rev.ID)
		}
		linksJSON := "[]"
		if rev.LinksJSON != nil {
			linksJSON = *rev.LinksJSON
		}
		if !json.Valid([]byte(linksJSON)) {
			return nil, integrityError("memory %s revision %s has invalid links_json", memory.ID, rev.ID)
		}
		computed, err := computeRevisionHash(revisionHashParams{
			MemoryID:          rev.MemoryID,
			Key:               memory.Key,
			ProjectID:         rev.ProjectID,
			Seq:               rev.Seq,
			ParentHash:        rev.ParentHash,
			Content:           rev.Content,
			Digest:            rev.Digest,
			Rationale:         rev.Rationale,
			AuthorPrincipalID: rev.AuthorPrincipalID,
			AuthorKind:        rev.AuthorKind,
			Forced:            rev.Forced,
			LinksJSON:         linksJSON,
		})
		if err != nil {
			return nil, integrityError("memory %s revision %s recompute hash: %v", memory.ID, rev.ID, err)
		}
		if rev.Hash != computed {
			return nil, integrityError("memory %s revision %s hash mismatch: stored %q, computed %q", memory.ID, rev.ID, rev.Hash, computed)
		}
		prevHash = rev.Hash
		expectedSeq++
	}
	last := revisions[len(revisions)-1]
	if memory.HeadHash != last.Hash {
		return nil, integrityError("memory %s head_hash %q does not match latest revision hash %q", memory.ID, memory.HeadHash, last.Hash)
	}
	if memory.Revision != last.Seq {
		return nil, integrityError("memory %s revision %d does not match latest revision seq %d", memory.ID, memory.Revision, last.Seq)
	}
	if memory.Content != last.Content || memory.Digest != last.Digest {
		return nil, integrityError("memory %s head content/digest does not match latest revision", memory.ID)
	}
	return revisions, nil
}

func integrityError(format string, args ...any) error {
	return apperr.Internal("memory history integrity check failed").WithCause(fmt.Errorf(format, args...))
}

// Archive marks a non-archived memory key archived. It requires a non-empty
// reason and does not create a new revision. Archiving an already archived key
// returns apperr.Conflict.
func (s *Service) Archive(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID, key, reason string) (Memory, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Memory{}, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return Memory{}, err
	}
	cleanKey, err := requiredToken("key", key)
	if err != nil {
		return Memory{}, err
	}
	if strings.TrimSpace(reason) == "" {
		return Memory{}, apperr.Invalid("reason is required")
	}
	cleanReason := strings.TrimSpace(reason)

	var result Memory
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		existing, found, err := getMemoryTx(ctx, tx, orgID, projectID, cleanKey)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFound("memory not found")
		}
		if existing.Archived {
			return apperr.Conflict("memory is already archived")
		}
		rows, err := queryRowsTx(ctx, tx,
			`UPDATE memory_entry SET archived = true, updated_by = $actor_id, updated_at = time::now()
				WHERE id = type::record('memory_entry', $id) RETURN AFTER;`,
			map[string]any{"id": existing.ID, "actor_id": actor.PrincipalID})
		if err != nil {
			return fmt.Errorf("memory: archive memory entry: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("memory: memory entry %s not found after archive", existing.ID)
		}
		updated, err := decodeMemory(store.NormalizeRow(rows[0]))
		if err != nil {
			return err
		}
		payload := map[string]any{
			"organization_id": orgID,
			"workspace_id":    scope.WorkspaceID,
			"project_id":      projectID,
			"memory_id":       updated.ID,
			"key":             updated.Key,
			"revision":        updated.Revision,
			"head_hash":       updated.HeadHash,
			"reason":          cleanReason,
			"archived":        true,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      scope.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "memory.archive",
			ResourceType:     "memory",
			ResourceID:       updated.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         payload,
			Outbox: &events.OutboxInput{
				EventType:  "memory.archived",
				EntityType: "memory",
				EntityID:   updated.ID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return Memory{}, err
	}
	return result, nil
}

// Restore clears the archived flag on a memory key. Restoring a key that is not
// archived returns apperr.Conflict.
func (s *Service) Restore(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID, key string) (Memory, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Memory{}, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return Memory{}, err
	}
	cleanKey, err := requiredToken("key", key)
	if err != nil {
		return Memory{}, err
	}

	var result Memory
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		existing, found, err := getMemoryTx(ctx, tx, orgID, projectID, cleanKey)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFound("memory not found")
		}
		if !existing.Archived {
			return apperr.Conflict("memory is not archived")
		}
		rows, err := queryRowsTx(ctx, tx,
			`UPDATE memory_entry SET archived = false, updated_by = $actor_id, updated_at = time::now()
				WHERE id = type::record('memory_entry', $id) RETURN AFTER;`,
			map[string]any{"id": existing.ID, "actor_id": actor.PrincipalID})
		if err != nil {
			return fmt.Errorf("memory: restore memory entry: %w", err)
		}
		if len(rows) != 1 {
			return fmt.Errorf("memory: memory entry %s not found after restore", existing.ID)
		}
		updated, err := decodeMemory(store.NormalizeRow(rows[0]))
		if err != nil {
			return err
		}
		payload := map[string]any{
			"organization_id": orgID,
			"workspace_id":    scope.WorkspaceID,
			"project_id":      projectID,
			"memory_id":       updated.ID,
			"key":             updated.Key,
			"revision":        updated.Revision,
			"head_hash":       updated.HeadHash,
			"archived":        false,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      scope.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "memory.restore",
			ResourceType:     "memory",
			ResourceID:       updated.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         payload,
			Outbox: &events.OutboxInput{
				EventType:  "memory.restored",
				EntityType: "memory",
				EntityID:   updated.ID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return Memory{}, err
	}
	return result, nil
}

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

// ListManifest returns compact summaries of non-archived memory keys ordered by
// key ASC. The returned slice is always non-nil. An optional limit defaults to
// 200 and is capped at 200.
func (s *Service) ListManifest(ctx context.Context, actor events.Actor, orgID, projectID string, limit ...int) ([]ManifestEntry, error) {
	items, _, err := s.ListManifestPage(ctx, actor, orgID, projectID, normalizeListLimitArg(limit), 0)
	return items, err
}

// ListManifestPage returns one ordered page of compact non-archived memory
// summaries and reports whether more entries exist after this page.
func (s *Service) ListManifestPage(ctx context.Context, actor events.Actor, orgID, projectID string, limit, offset int) ([]ManifestEntry, bool, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return nil, false, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return nil, false, err
	}
	if _, err := s.projectRead(ctx, orgID, projectID); err != nil {
		return nil, false, err
	}
	st, err := s.requireStore()
	if err != nil {
		return nil, false, err
	}
	limit = normalizeListLimitArg([]int{limit})
	if offset < 0 {
		return nil, false, apperr.Invalid("offset must not be negative")
	}
	rows, err := queryRows(ctx, st,
		`SELECT `+manifestProjection+` FROM memory_entry
			WHERE org_id = $org_id AND project_id = $project_id AND archived = false
			ORDER BY key ASC LIMIT $limit START $offset;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "limit": limit + 1, "offset": offset})
	if err != nil {
		return nil, false, fmt.Errorf("memory: list manifest: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	out := make([]ManifestEntry, 0, len(rows))
	for _, row := range rows {
		rev, ok := intValue(row["revision"])
		if !ok {
			return nil, false, fmt.Errorf("memory: decode manifest revision: unexpected %T", row["revision"])
		}
		out = append(out, ManifestEntry{
			ID:        stringValue(row["id"]),
			Key:       stringValue(row["key"]),
			Digest:    stringValue(row["digest"]),
			Revision:  rev,
			HeadHash:  stringValue(row["head_hash"]),
			UpdatedAt: stringValue(row["updated_at"]),
		})
	}
	return out, hasMore, nil
}

func getMemoryTx(ctx context.Context, tx *store.Tx, orgID, projectID, key string) (Memory, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+memoryProjection+` FROM memory_entry
			WHERE org_id = $org_id AND project_id = $project_id AND key = $key LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "key": key})
	if err != nil {
		return Memory{}, false, fmt.Errorf("memory: read memory entry: %w", err)
	}
	if len(rows) == 0 {
		return Memory{}, false, nil
	}
	mem, err := decodeMemory(rows[0])
	if err != nil {
		return Memory{}, false, err
	}
	return mem, true, nil
}

func getMemoryByIDTx(ctx context.Context, tx *store.Tx, memoryID string) (Memory, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+memoryProjection+` FROM memory_entry WHERE id = type::record('memory_entry', $id) LIMIT 1;`,
		map[string]any{"id": memoryID})
	if err != nil {
		return Memory{}, false, fmt.Errorf("memory: read memory entry: %w", err)
	}
	if len(rows) == 0 {
		return Memory{}, false, nil
	}
	mem, err := decodeMemory(rows[0])
	if err != nil {
		return Memory{}, false, err
	}
	return mem, true, nil
}
