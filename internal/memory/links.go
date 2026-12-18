package memory

import (
	"context"
	"fmt"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/store"
)

const memoryEdgeSource = "memory.store"

// allowedAnchorKinds is the closed set of typed knowledge-graph anchor kinds.
// Kinds are normalized case-insensitively to their lowercase canonical form.
var allowedAnchorKinds = map[string]struct{}{
	"memory":   {},
	"task":     {},
	"handoff":  {},
	"file":     {},
	"symbol":   {},
	"service":  {},
	"artifact": {},
}

func validateAnchorKind(field, raw string) (string, error) {
	kind, err := requiredToken(field, raw)
	if err != nil {
		return "", err
	}
	normalized := strings.ToLower(kind)
	if _, ok := allowedAnchorKinds[normalized]; !ok {
		return "", apperr.Invalid(fmt.Sprintf("%s must be one of memory, task, handoff, file, symbol, service, artifact", field))
	}
	return normalized, nil
}

func normalizeLinks(in []LinkInput) ([]LinkInput, error) {
	out := make([]LinkInput, 0, len(in))
	index := make(map[string]int, len(in))
	for i, raw := range in {
		toKind, err := validateAnchorKind(fmt.Sprintf("links[%d].to_kind", i), raw.ToKind)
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
		`SELECT `+anchorProjection+` FROM anchor WHERE id = type::record('anchor', $id) LIMIT 1;`,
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

type anchorSpec struct {
	Kind string
	Ref  string
}

func anchorSpecKey(kind, ref string) string {
	return kind + "\x00" + ref
}

func findAnchorsTx(ctx context.Context, tx *store.Tx, orgID, projectID string, specs []anchorSpec) (map[string]Anchor, error) {
	out := make(map[string]Anchor, len(specs))
	if len(specs) == 0 {
		return out, nil
	}
	seenKind := make(map[string]struct{}, len(specs))
	seenRef := make(map[string]struct{}, len(specs))
	kinds := make([]string, 0, len(specs))
	refs := make([]string, 0, len(specs))
	for _, spec := range specs {
		if _, ok := seenKind[spec.Kind]; !ok {
			seenKind[spec.Kind] = struct{}{}
			kinds = append(kinds, spec.Kind)
		}
		if _, ok := seenRef[spec.Ref]; !ok {
			seenRef[spec.Ref] = struct{}{}
			refs = append(refs, spec.Ref)
		}
	}
	rows, err := queryRowsTx(ctx, tx,
		`SELECT `+anchorProjection+` FROM anchor
			WHERE org_id = $org_id AND project_id = $project_id
				AND kind IN $kinds AND ref IN $refs;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "kinds": kinds, "refs": refs})
	if err != nil {
		return nil, fmt.Errorf("memory: read anchors: %w", err)
	}
	for _, row := range rows {
		anchor, err := decodeAnchor(row)
		if err != nil {
			return nil, err
		}
		out[anchorSpecKey(anchor.Kind, anchor.Ref)] = anchor
	}
	return out, nil
}

// ensureAnchorsTx resolves all requested (kind, ref) anchors with one lookup
// and at most one batch insert plus one read, instead of one lookup/insert/read
// cycle per anchor.
func ensureAnchorsTx(ctx context.Context, tx *store.Tx, orgID, workspaceID, projectID string, specs []anchorSpec) (map[string]Anchor, error) {
	if len(specs) == 0 {
		return map[string]Anchor{}, nil
	}
	uniqueSpecs := make([]anchorSpec, 0, len(specs))
	seen := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		key := anchorSpecKey(spec.Kind, spec.Ref)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		uniqueSpecs = append(uniqueSpecs, spec)
	}
	anchors, err := findAnchorsTx(ctx, tx, orgID, projectID, uniqueSpecs)
	if err != nil {
		return nil, err
	}
	missing := make([]anchorSpec, 0)
	rows := make([]map[string]any, 0)
	missingIDs := make(map[string]string)
	for _, spec := range uniqueSpecs {
		key := anchorSpecKey(spec.Kind, spec.Ref)
		if _, ok := anchors[key]; ok {
			continue
		}
		anchorID, err := newID(id.PrefixAnchor)
		if err != nil {
			return nil, err
		}
		missing = append(missing, spec)
		missingIDs[key] = anchorID
		rows = append(rows, map[string]any{
			"id":           anchorID,
			"org_id":       orgID,
			"workspace_id": workspaceID,
			"project_id":   projectID,
			"kind":         spec.Kind,
			"ref":          spec.Ref,
		})
	}
	if len(rows) == 0 {
		return anchors, nil
	}
	if err := tx.Exec(ctx, `INSERT INTO anchor $rows;`, map[string]any{"rows": rows}); err != nil {
		return nil, fmt.Errorf("memory: create anchors: %w", err)
	}
	created, err := findAnchorsTx(ctx, tx, orgID, projectID, missing)
	if err != nil {
		return nil, err
	}
	for _, spec := range missing {
		key := anchorSpecKey(spec.Kind, spec.Ref)
		anchor, ok := created[key]
		if !ok {
			return nil, fmt.Errorf("memory: anchor %s not found after create", missingIDs[key])
		}
		anchors[key] = anchor
	}
	return anchors, nil
}

func ensureAnchorTx(ctx context.Context, tx *store.Tx, orgID, workspaceID, projectID, kind, ref string) (Anchor, error) {
	anchors, err := ensureAnchorsTx(ctx, tx, orgID, workspaceID, projectID, []anchorSpec{{Kind: kind, Ref: ref}})
	if err != nil {
		return Anchor{}, err
	}
	return anchors[anchorSpecKey(kind, ref)], nil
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
		`SELECT `+edgeProjection+` FROM knowledge_edge WHERE id = type::record('knowledge_edge', $id) LIMIT 1;`,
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
	rows, err := queryRowsTx(ctx, tx,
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
			active = true RETURN AFTER;`,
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
		})
	if err != nil {
		return Edge{}, fmt.Errorf("memory: create edge: %w", err)
	}
	if len(rows) != 1 {
		return Edge{}, fmt.Errorf("memory: edge %s not found after create", edgeID)
	}
	return decodeEdge(store.NormalizeRow(rows[0]))
}

func retireEdgesTx(ctx context.Context, tx *store.Tx, edgeIDs []string) error {
	if len(edgeIDs) == 0 {
		return nil
	}
	placeholders := make([]string, len(edgeIDs))
	vars := make(map[string]any, len(edgeIDs))
	for i, edgeID := range edgeIDs {
		name := fmt.Sprintf("edge_id_%d", i)
		vars[name] = edgeID
		placeholders[i] = "type::record('knowledge_edge', $" + name + ")"
	}
	if err := tx.Exec(ctx,
		`UPDATE knowledge_edge SET active = false, updated_at = time::now()
			WHERE id IN [`+strings.Join(placeholders, ", ")+`];`, vars); err != nil {
		return fmt.Errorf("memory: retire replaced edge: %w", err)
	}
	return nil
}

func replaceMemoryLinksTx(ctx context.Context, tx *store.Tx, scope projectScope, orgID, projectID, fromAnchorID string, desired []LinkInput) error {
	existingEdges, err := activeOutgoingEdgesTx(ctx, tx, orgID, projectID, fromAnchorID)
	if err != nil {
		return err
	}
	specs := make([]anchorSpec, 0, len(desired))
	for _, link := range desired {
		specs = append(specs, anchorSpec{Kind: link.ToKind, Ref: link.ToRef})
	}
	anchorByKey, err := ensureAnchorsTx(ctx, tx, orgID, scope.WorkspaceID, projectID, specs)
	if err != nil {
		return err
	}
	used := make(map[string]bool, len(existingEdges))
	newEdgeRows := make([]map[string]any, 0)
	for _, link := range desired {
		toAnchor := anchorByKey[anchorSpecKey(link.ToKind, link.ToRef)]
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
				if _, err := queryRowsTx(ctx, tx,
					`UPDATE knowledge_edge SET evidence = $evidence, updated_at = time::now()
						WHERE id = type::record('knowledge_edge', $id) RETURN AFTER;`,
					map[string]any{"id": edge.ID, "evidence": link.Evidence}); err != nil {
					return fmt.Errorf("memory: update edge evidence: %w", err)
				}
			}
			continue
		}
		edgeID, err := newID(id.PrefixEdge)
		if err != nil {
			return err
		}
		newEdgeRows = append(newEdgeRows, map[string]any{
			"id":             edgeID,
			"org_id":         orgID,
			"workspace_id":   scope.WorkspaceID,
			"project_id":     projectID,
			"from_anchor_id": fromAnchorID,
			"to_anchor_id":   toAnchor.ID,
			"relation":       link.Relation,
			"evidence":       link.Evidence,
			"source":         memoryEdgeSource,
			"active":         true,
		})
	}
	if len(newEdgeRows) > 0 {
		if err := tx.Exec(ctx, `INSERT INTO knowledge_edge $rows;`, map[string]any{"rows": newEdgeRows}); err != nil {
			return fmt.Errorf("memory: create edges: %w", err)
		}
	}
	retireIDs := make([]string, 0)
	for _, edge := range existingEdges {
		if used[edge.ID] {
			continue
		}
		retireIDs = append(retireIDs, edge.ID)
	}
	return retireEdgesTx(ctx, tx, retireIDs)
}

// LinkEdge upserts both anchors and returns an active edge between them. If an
// active edge with the same from/to/relation already exists, it is reused and
// its evidence/source are updated when they differ; otherwise a new edge is
// created. Both anchors, the edge, the audit event, and the outbox event commit
// in one transaction.
func (s *Service) LinkEdge(ctx context.Context, actor events.Actor, meta events.Meta, orgID, projectID string, from, to AnchorRef, relation, evidence, source string) (Edge, error) {
	evidence, _ = redact.String(evidence)
	source, _ = redact.String(source)
	if err := requireActorOrg(actor, orgID); err != nil {
		return Edge{}, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return Edge{}, err
	}
	fromKind, err := validateAnchorKind("from.kind", from.Kind)
	if err != nil {
		return Edge{}, err
	}
	fromRef, err := requiredToken("from.ref", from.Ref)
	if err != nil {
		return Edge{}, err
	}
	toKind, err := validateAnchorKind("to.kind", to.Kind)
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
	err = s.withTx(ctx, orgID, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		anchorMap, err := ensureAnchorsTx(ctx, tx, orgID, scope.WorkspaceID, projectID, []anchorSpec{
			{Kind: fromKind, Ref: fromRef},
			{Kind: toKind, Ref: toRef},
		})
		if err != nil {
			return err
		}
		fromAnchor := anchorMap[anchorSpecKey(fromKind, fromRef)]
		toAnchor := anchorMap[anchorSpecKey(toKind, toRef)]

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
				updatedRows, err := queryRowsTx(ctx, tx,
					`UPDATE knowledge_edge SET evidence = $evidence, source = $source, updated_at = time::now()
						WHERE id = type::record('knowledge_edge', $id) RETURN AFTER;`,
					map[string]any{"id": existing.ID, "evidence": evidence, "source": cleanSource})
				if err != nil {
					return fmt.Errorf("memory: update edge: %w", err)
				}
				if len(updatedRows) != 1 {
					return fmt.Errorf("memory: edge %s not found after update", existing.ID)
				}
				updated, err := decodeEdge(store.NormalizeRow(updatedRows[0]))
				if err != nil {
					return err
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
	return s.withTx(ctx, orgID, func(tx *store.Tx) error {
		scope, err := projectTx(ctx, tx, orgID, projectID)
		if err != nil {
			return err
		}
		rows, err := queryRowsTx(ctx, tx,
			`SELECT `+edgeProjection+` FROM knowledge_edge
				WHERE id = type::record('knowledge_edge', $id) AND org_id = $org_id AND project_id = $project_id LIMIT 1;`,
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
			updatedRows, err := queryRowsTx(ctx, tx,
				`UPDATE knowledge_edge SET active = false, updated_at = time::now()
					WHERE id = type::record('knowledge_edge', $id) RETURN AFTER;`,
				map[string]any{"id": edge.ID})
			if err != nil {
				return fmt.Errorf("memory: retire edge: %w", err)
			}
			if len(updatedRows) != 1 {
				return fmt.Errorf("memory: edge %s not found after retire", edge.ID)
			}
			updated, err := decodeEdge(store.NormalizeRow(updatedRows[0]))
			if err != nil {
				return err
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
