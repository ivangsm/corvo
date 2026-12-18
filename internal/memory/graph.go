package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

const (
	minTraverseDepth = 1
	maxTraverseDepth = 4
	// Bounds prevent unbounded fanout graph traversals.
	maxTraverseEdgesPerHop = 1000
	maxTraverseNodes       = 5000
	maxTraverseEdges       = 10000
)

// Traverse performs bounded breadth-first traversal from the start anchor over
// active edges only. depth must be between 1 and 4 inclusive; direction must be
// "out", "in", or "both"; optional relations filters edges to the given
// validated relations (empty means all relations).
//
// Nodes excludes the start anchor and contains every other anchor reached within
// depth hops. Edges contains every traversed active edge (including edges that
// close a cycle), deduplicated by edge ID. Both Nodes and Edges are returned in
// ascending ID order and are non-nil. Traversals are bounded per hop and in
// total nodes/edges; exceeding a bound returns apperr.Conflict. If the start
// anchor does not exist, an empty result is returned.
func (s *Service) Traverse(ctx context.Context, actor events.Actor, orgID, projectID string, start AnchorRef, depth int, direction string, relations []string) (GraphResult, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return GraphResult{}, err
	}
	if err := requireNonBlankID("project_id", projectID); err != nil {
		return GraphResult{}, err
	}
	startKind, err := validateAnchorKind("start.kind", start.Kind)
	if err != nil {
		return GraphResult{}, err
	}
	startRef, err := requiredToken("start.ref", start.Ref)
	if err != nil {
		return GraphResult{}, err
	}
	if depth < minTraverseDepth || depth > maxTraverseDepth {
		return GraphResult{}, apperr.Invalid("depth must be between 1 and 4")
	}
	dir := strings.ToLower(strings.TrimSpace(direction))
	switch dir {
	case "out", "in", "both":
	default:
		return GraphResult{}, apperr.Invalid("direction must be one of out, in, both")
	}
	relationFilter := make([]string, 0, len(relations))
	if len(relations) > 0 {
		seen := make(map[string]struct{}, len(relations))
		for i, raw := range relations {
			rel, err := validateRelation(raw)
			if err != nil {
				if ae, ok := apperr.As(err); ok {
					return GraphResult{}, apperr.Invalid(fmt.Sprintf("relations[%d]: %s", i, ae.Message))
				}
				return GraphResult{}, err
			}
			if _, ok := seen[rel]; ok {
				continue
			}
			seen[rel] = struct{}{}
			relationFilter = append(relationFilter, rel)
		}
	}

	if _, err := s.projectRead(ctx, orgID, projectID); err != nil {
		return GraphResult{}, err
	}
	st, err := s.requireStore()
	if err != nil {
		return GraphResult{}, err
	}
	cleanStart := AnchorRef{Kind: startKind, Ref: startRef}
	startRows, err := queryRows(ctx, st,
		`SELECT `+anchorProjection+` FROM anchor
			WHERE org_id = $org_id AND project_id = $project_id AND kind = $kind AND ref = $ref LIMIT 1;`,
		map[string]any{"org_id": orgID, "project_id": projectID, "kind": startKind, "ref": startRef})
	if err != nil {
		return GraphResult{}, fmt.Errorf("memory: read start anchor: %w", err)
	}
	if len(startRows) == 0 {
		return GraphResult{Start: cleanStart, Nodes: make([]Anchor, 0), Edges: make([]Edge, 0)}, nil
	}
	startAnchor, err := decodeAnchor(startRows[0])
	if err != nil {
		return GraphResult{}, err
	}

	visitedAnchors := map[string]bool{startAnchor.ID: true}
	discovered := make(map[string]bool)
	visitedEdges := make(map[string]bool)
	edges := make([]Edge, 0)
	frontier := []string{startAnchor.ID}

	for hop := 0; hop < depth && len(frontier) > 0; hop++ {
		vars := map[string]any{
			"org_id":     orgID,
			"project_id": projectID,
			"frontier":   frontier,
		}
		var cond string
		switch dir {
		case "out":
			cond = `from_anchor_id IN $frontier`
		case "in":
			cond = `to_anchor_id IN $frontier`
		case "both":
			cond = `(from_anchor_id IN $frontier OR to_anchor_id IN $frontier)`
		}
		if len(relationFilter) > 0 {
			cond += ` AND relation IN $relations`
			vars["relations"] = relationFilter
		}
		vars["limit"] = maxTraverseEdgesPerHop + 1
		query := `SELECT ` + edgeProjection + ` FROM knowledge_edge
			WHERE org_id = $org_id AND project_id = $project_id AND active = true AND ` + cond + `
			ORDER BY id ASC LIMIT $limit;`
		rows, err := queryRows(ctx, st, query, vars)
		if err != nil {
			return GraphResult{}, fmt.Errorf("memory: traverse edges: %w", err)
		}
		if len(rows) > maxTraverseEdgesPerHop {
			return GraphResult{}, apperr.Conflict("graph traversal exceeds maximum edges per hop")
		}
		nextFrontier := make([]string, 0)
		for _, row := range rows {
			edge, err := decodeEdge(row)
			if err != nil {
				return GraphResult{}, err
			}
			if !visitedEdges[edge.ID] {
				visitedEdges[edge.ID] = true
				edges = append(edges, edge)
			}
			var candidates []string
			switch dir {
			case "out":
				candidates = []string{edge.ToAnchorID}
			case "in":
				candidates = []string{edge.FromAnchorID}
			case "both":
				candidates = []string{edge.FromAnchorID, edge.ToAnchorID}
			}
			for _, candidate := range candidates {
				if visitedAnchors[candidate] {
					continue
				}
				visitedAnchors[candidate] = true
				nextFrontier = append(nextFrontier, candidate)
				if candidate != startAnchor.ID {
					discovered[candidate] = true
					if len(discovered) > maxTraverseNodes {
						return GraphResult{}, apperr.Conflict("graph traversal exceeds maximum node limit")
					}
				}
			}
		}
		if len(edges) > maxTraverseEdges {
			return GraphResult{}, apperr.Conflict("graph traversal exceeds maximum edge limit")
		}
		frontier = nextFrontier
	}

	nodes := make([]Anchor, 0, len(discovered))
	if len(discovered) > 0 {
		ids := make([]string, 0, len(discovered))
		for anchorID := range discovered {
			ids = append(ids, anchorID)
		}
		sort.Strings(ids)
		anchorRows, err := queryRows(ctx, st,
			`SELECT `+anchorProjection+` FROM anchor
				WHERE org_id = $org_id AND project_id = $project_id AND record::id(id) IN $ids
				ORDER BY id ASC;`,
			map[string]any{"org_id": orgID, "project_id": projectID, "ids": ids})
		if err != nil {
			return GraphResult{}, fmt.Errorf("memory: read traversed anchors: %w", err)
		}
		for _, row := range anchorRows {
			anchor, err := decodeAnchor(row)
			if err != nil {
				return GraphResult{}, err
			}
			if anchor.ID == startAnchor.ID {
				continue
			}
			nodes = append(nodes, anchor)
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })

	return GraphResult{Start: cleanStart, Nodes: nodes, Edges: edges}, nil
}
