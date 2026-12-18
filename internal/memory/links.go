package memory

import (
	"context"
	"fmt"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
)

const memoryEdgeSource = "memory.store"

func normalizeLinks(in []LinkInput) ([]LinkInput, error) {
	out := make([]LinkInput, 0, len(in))
	index := make(map[string]int, len(in))
	for i, raw := range in {
		toKind, err := requiredToken(fmt.Sprintf("links[%d].to_kind", i), raw.ToKind)
		if err != nil {
			return nil, err
		}
		toRef, err := requiredToken(fmt.Sprintf("links[%d].to_ref", i), raw.ToRef)
		if err != nil {
			return nil, err
		}
		relation, err := validateRelation(raw.Relation)
		if err != nil {
			return nil, err
		}
		if err := requiredText(fmt.Sprintf("links[%d].evidence", i), raw.Evidence); err != nil {
			return nil, err
		}
		cleaned := LinkInput{ToKind: toKind, ToRef: toRef, Relation: relation, Evidence: raw.Evidence}
		key := toKind + "\x00" + toRef + "\x00" + relation
		if pos, ok := index[key]; ok {
			// Duplicate inputs targeting the same anchor and relation collapse to
			// one edge; the last evidence wins.
			out[pos].Evidence = raw.Evidence
			continue
		}
		index[key] = len(out)
		out = append(out, cleaned)
	}
	return out, nil
}

func getAnchorTx(ctx context.Context, tx *store.Tx, orgID, projectID, kind, ref string) (Anchor, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+anchorProjection+` FROM anchor
			WHERE org_id = $org_id AND project_id = $project_id AND kind = $kind AND ref = $ref LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "kind": kind, "ref": ref})
	if err != nil {
		return Anchor{}, false, fmt.Errorf("memory: read anchor: %w", err)
	}
	if len(rows) == 0 {
		return Anchor{}, false, nil
	}
	anchor, err := decodeAnchor(rows[0])
	if err != nil {
		return Anchor{}, false, err
	}
	return anchor, true, nil
}

func getAnchorByIDTx(ctx context.Context, tx *store.Tx, anchorID string) (Anchor, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+anchorProjection+` FROM anchor WHERE record::id(id) = $id LIMIT 1;`,
		map[string]any{"id": anchorID})
	if err != nil {
		return Anchor{}, false, fmt.Errorf("memory: read anchor: %w", err)
	}
	if len(rows) == 0 {
		return Anchor{}, false, nil
	}
	anchor, err := decodeAnchor(rows[0])
	if err != nil {
		return Anchor{}, false, err
	}
	return anchor, true, nil
}

func ensureAnchorTx(ctx context.Context, tx *store.Tx, orgID, workspaceID, projectID, kind, ref string) (Anchor, error) {
	existing, found, err := getAnchorTx(ctx, tx, orgID, projectID, kind, ref)
	if err != nil {
		return Anchor{}, err
	}
	if found {
		return existing, nil
	}
	anchorID, err := newID(id.PrefixAnchor)
	if err != nil {
		return Anchor{}, err
	}
	if err := tx.Exec(ctx,
		`CREATE anchor SET
			id = $id,
			org_id = $org_id,
			workspace_id = $workspace_id,
			project_id = $project_id,
			kind = $kind,
			ref = $ref,
			label = NONE;`,
		map[string]any{
			"id":           anchorID,
			"org_id":       orgID,
			"workspace_id": workspaceID,
			"project_id":   projectID,
			"kind":         kind,
			"ref":          ref,
		}); err != nil {
		return Anchor{}, fmt.Errorf("memory: create anchor: %w", err)
	}
	anchor, found, err := getAnchorByIDTx(ctx, tx, anchorID)
	if err != nil {
		return Anchor{}, err
	}
	if !found {
		return Anchor{}, fmt.Errorf("memory: anchor %s not found after create", anchorID)
	}
	return anchor, nil
}

func anchorsByIDsTx(ctx context.Context, tx *store.Tx, orgID, projectID string, ids []string) (map[string]Anchor, error) {
	out := make(map[string]Anchor, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, anchorID := range ids {
		if _, ok := seen[anchorID]; ok {
			continue
		}
		seen[anchorID] = struct{}{}
		unique = append(unique, anchorID)
	}
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+anchorProjection+` FROM anchor
			WHERE org_id = $org_id AND project_id = $project_id AND record::id(id) IN $ids;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "ids": unique})
	if err != nil {
		return nil, fmt.Errorf("memory: read anchors: %w", err)
	}
	for _, row := range rows {
		anchor, err := decodeAnchor(row)
		if err != nil {
			return nil, err
		}
		out[anchor.ID] = anchor
	}
	return out, nil
}

func activeOutgoingEdgesTx(ctx context.Context, tx *store.Tx, orgID, projectID, fromAnchorID string) ([]Edge, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+edgeProjection+` FROM knowledge_edge
			WHERE org_id = $org_id AND project_id = $project_id
				AND from_anchor_id = $from_anchor_id AND active = true
			ORDER BY id ASC;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "from_anchor_id": fromAnchorID})
	if err != nil {
		return nil, fmt.Errorf("memory: read active outgoing edges: %w", err)
	}
	out := make([]Edge, 0, len(rows))
	for _, row := range rows {
		edge, err := decodeEdge(row)
		if err != nil {
			return nil, err
		}
		out = append(out, edge)
	}
	return out, nil
}

func getEdgeByIDTx(ctx context.Context, tx *store.Tx, edgeID string) (Edge, bool, error) {
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+edgeProjection+` FROM knowledge_edge WHERE record::id(id) = $id LIMIT 1;`,
		map[string]any{"id": edgeID})
	if err != nil {
		return Edge{}, false, fmt.Errorf("memory: read edge: %w", err)
	}
	if len(rows) == 0 {
		return Edge{}, false, nil
	}
	edge, err := decodeEdge(rows[0])
	if err != nil {
		return Edge{}, false, err
	}
	return edge, true, nil
}

func createEdgeTx(ctx context.Context, tx *store.Tx, scope projectScope, orgID, projectID, fromAnchorID, toAnchorID, relation, evidence, source string) (Edge, error) {
	edgeID, err := newID(id.PrefixEdge)
	if err != nil {
		return Edge{}, err
	}
	if err := tx.Exec(ctx,
		`CREATE knowledge_edge SET
			id = $id,
			org_id = $org_id,
			workspace_id = $workspace_id,
			project_id = $project_id,
			from_anchor_id = $from_anchor_id,
			to_anchor_id = $to_anchor_id,
			relation = $relation,
			evidence = $evidence,
			source = $source,
			active = true;`,
		map[string]any{
			"id":             edgeID,
			"org_id":         orgID,
			"workspace_id":   scope.WorkspaceID,
			"project_id":     projectID,
			"from_anchor_id": fromAnchorID,
			"to_anchor_id":   toAnchorID,
			"relation":       relation,
			"evidence":       evidence,
			"source":         source,
		}); err != nil {
		return Edge{}, fmt.Errorf("memory: create edge: %w", err)
	}
	edge, found, err := getEdgeByIDTx(ctx, tx, edgeID)
	if err != nil {
		return Edge{}, err
	}
	if !found {
		return Edge{}, fmt.Errorf("memory: edge %s not found after create", edgeID)
	}
	return edge, nil
}

func replaceMemoryLinksTx(ctx context.Context, tx *store.Tx, scope projectScope, orgID, projectID, fromAnchorID string, desired []LinkInput) error {
	existingEdges, err := activeOutgoingEdgesTx(ctx, tx, orgID, projectID, fromAnchorID)
	if err != nil {
		return err
	}
	used := make(map[string]bool, len(existingEdges))
	for _, link := range desired {
		toAnchor, err := ensureAnchorTx(ctx, tx, orgID, scope.WorkspaceID, projectID, link.ToKind, link.ToRef)
		if err != nil {
			return err
		}
		matchIdx := -1
		for i, edge := range existingEdges {
			if used[edge.ID] {
				continue
			}
			if edge.ToAnchorID == toAnchor.ID && edge.Relation == link.Relation {
				matchIdx = i
				break
			}
		}
		if matchIdx >= 0 {
			edge := existingEdges[matchIdx]
			used[edge.ID] = true
			if edge.Evidence != link.Evidence {
				if err := tx.Exec(ctx,
					`UPDATE knowledge_edge SET evidence = $evidence, updated_at = time::now()
						WHERE record::id(id) = $id;`,
					map[string]any{"id": edge.ID, "evidence": link.Evidence}); err != nil {
					return fmt.Errorf("memory: update edge evidence: %w", err)
				}
			}
			continue
		}
		if _, err := createEdgeTx(ctx, tx, scope, orgID, projectID, fromAnchorID, toAnchor.ID, link.Relation, link.Evidence, memoryEdgeSource); err != nil {
			return err
		}
	}
	for _, edge := range existingEdges {
		if used[edge.ID] {
			continue
		}
		if err := tx.Exec(ctx,
			`UPDATE knowledge_edge SET active = false, updated_at = time::now()
				WHERE record::id(id) = $id;`,
			map[string]any{"id": edge.ID}); err != nil {
			return fmt.Errorf("memory: retire replaced edge: %w", err)
		}
	}
	return nil
}

// LinkEdge upserts both anchors and returns an active edge between them. If an
// active edge with the same from/to/relation already exists, it is reused and
// its evidence/source are updated when they differ; otherwise a new edge is
// created. Both anchors, the edge, the audit event, and the outbox event commit
// in one transaction.
func (s *Service) LinkEdge(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID string, from, to AnchorRef, relation, evidence, source string) (Edge, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return Edge{}, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return Edge{}, err
	}
	fromKind, err := requiredToken("from.kind", from.Kind)
	if err != nil {
		return Edge{}, err
	}
	fromRef, err := requiredToken("from.ref", from.Ref)
	if err != nil {
		return Edge{}, err
	}
	toKind, err := requiredToken("to.kind", to.Kind)
	if err != nil {
		return Edge{}, err
	}
	toRef, err := requiredToken("to.ref", to.Ref)
	if err != nil {
		return Edge{}, err
	}
	cleanRelation, err := validateRelation(relation)
	if err != nil {
		return Edge{}, err
	}
	if err := requiredText("evidence", evidence); err != nil {
		return Edge{}, err
	}
	cleanSource, err := requiredToken("source", source)
	if err != nil {
		return Edge{}, err
	}

	var result Edge
	err = s.withTx(ctx, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		fromAnchor, err := ensureAnchorTx(ctx, tx, orgID, scope.WorkspaceID, projectID, fromKind, fromRef)
		if err != nil {
			return err
		}
		toAnchor, err := ensureAnchorTx(ctx, tx, orgID, scope.WorkspaceID, projectID, toKind, toRef)
		if err != nil {
			return err
		}

		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+edgeProjection+` FROM knowledge_edge
				WHERE org_id = $org_id AND project_id = $project_id
					AND from_anchor_id = $from_anchor_id AND to_anchor_id = $to_anchor_id
					AND relation = $relation AND active = true
				ORDER BY id ASC LIMIT 1;`,
			map[string]any{
				"org_id":         orgID,
				"project_id":     projectID,
				"from_anchor_id": fromAnchor.ID,
				"to_anchor_id":   toAnchor.ID,
				"relation":       cleanRelation,
			})
		if err != nil {
			return fmt.Errorf("memory: read active edge: %w", err)
		}

		var edge Edge
		createdEdge := false
		if len(rows) > 0 {
			existing, err := decodeEdge(rows[0])
			if err != nil {
				return err
			}
			if existing.Evidence != evidence || existing.Source != cleanSource {
				if err := tx.Exec(ctx,
					`UPDATE knowledge_edge SET evidence = $evidence, source = $source, updated_at = time::now()
						WHERE record::id(id) = $id;`,
					map[string]any{"id": existing.ID, "evidence": evidence, "source": cleanSource}); err != nil {
					return fmt.Errorf("memory: update edge: %w", err)
				}
				updated, found, err := getEdgeByIDTx(ctx, tx, existing.ID)
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("memory: edge %s not found after update", existing.ID)
				}
				edge = updated
			} else {
				edge = existing
			}
		} else {
			edge, err = createEdgeTx(ctx, tx, scope, orgID, projectID, fromAnchor.ID, toAnchor.ID, cleanRelation, evidence, cleanSource)
			if err != nil {
				return err
			}
			createdEdge = true
		}

		payload := map[string]any{
			"organization_id": orgID,
			"workspace_id":    scope.WorkspaceID,
			"project_id":      projectID,
			"edge_id":         edge.ID,
			"from_anchor_id":  fromAnchor.ID,
			"to_anchor_id":    toAnchor.ID,
			"from_kind":       fromKind,
			"from_ref":        fromRef,
			"to_kind":         toKind,
			"to_ref":          toRef,
			"relation":        cleanRelation,
			"source":          cleanSource,
			"active":          edge.Active,
			"created":         createdEdge,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      scope.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "graph.edge.link",
			ResourceType:     "knowledge_edge",
			ResourceID:       edge.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         payload,
			Outbox: &events.OutboxInput{
				EventType:  "graph.edge.linked",
				EntityType: "knowledge_edge",
				EntityID:   edge.ID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		result = edge
		return nil
	})
	if err != nil {
		return Edge{}, err
	}
	return result, nil
}

// RetireEdge marks an edge in orgID/projectID inactive and is idempotent: an
// already inactive edge is returned as a successful no-op with changed=false in
// the audit payload. The audit and outbox events commit in the same transaction.
func (s *Service) RetireEdge(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID, edgeID string) error {
	if err := requireActorOrg(actor, orgID); err != nil {
		return err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return err
	}
	cleanEdgeID, err := requiredToken("edge_id", edgeID)
	if err != nil {
		return err
	}
	return s.withTx(ctx, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+edgeProjection+` FROM knowledge_edge
				WHERE record::id(id) = $id AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
			map[string]any{"id": cleanEdgeID, "org_id": orgID, "project_id": projectID})
		if err != nil {
			return fmt.Errorf("memory: read edge: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound("edge not found")
		}
		edge, err := decodeEdge(rows[0])
		if err != nil {
			return err
		}
		changed := false
		if edge.Active {
			if err := tx.Exec(ctx,
				`UPDATE knowledge_edge SET active = false, updated_at = time::now()
					WHERE record::id(id) = $id;`,
				map[string]any{"id": edge.ID}); err != nil {
				return fmt.Errorf("memory: retire edge: %w", err)
			}
			updated, found, err := getEdgeByIDTx(ctx, tx, edge.ID)
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("memory: edge %s not found after retire", edge.ID)
			}
			edge = updated
			changed = true
		}
		payload := map[string]any{
			"organization_id": orgID,
			"workspace_id":    scope.WorkspaceID,
			"project_id":      projectID,
			"edge_id":         edge.ID,
			"from_anchor_id":  edge.FromAnchorID,
			"to_anchor_id":    edge.ToAnchorID,
			"relation":        edge.Relation,
			"active":          false,
			"changed":         changed,
		}
		if _, err := s.w.RecordTx(ctx, tx, events.RecordParams{
			OrgID:            orgID,
			WorkspaceID:      scope.WorkspaceID,
			ProjectID:        projectID,
			ActorPrincipalID: actor.PrincipalID,
			ActorKind:        actor.Kind,
			Action:           "graph.edge.retire",
			ResourceType:     "knowledge_edge",
			ResourceID:       edge.ID,
			Outcome:          "success",
			RequestID:        meta.RequestID,
			TraceID:          meta.TraceID,
			Metadata:         payload,
			Outbox: &events.OutboxInput{
				EventType:  "graph.edge.retired",
				EntityType: "knowledge_edge",
				EntityID:   edge.ID,
				Payload:    payload,
			},
		}); err != nil {
			return err
		}
		return nil
	})
}
