package memory

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestStoreLinksPreserveReplaceClearAndSnapshot(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	in := baseStoreInput(f, "links/key", "v1", "sha256:v1")
	in.Links = []LinkInput{
		{ToKind: " FILE ", ToRef: "design", Relation: "supports", Evidence: "EV1"},
		{ToKind: "file", ToRef: "design", Relation: "supports", Evidence: "EV2"},
		{ToKind: "artifact", ToRef: "T-1", Relation: "custom:depends-on", Evidence: "EV3"},
	}
	res1, err := svc.Store(ctx, f.Actor, metaFor("links_create"), in)
	if err != nil {
		t.Fatalf("Store with links: %v", err)
	}
	if len(res1.Links) != 2 {
		t.Fatalf("links after create = %d, want 2: %+v", len(res1.Links), res1.Links)
	}
	const expectedSnapshot1 = `[{"to_kind":"artifact","to_ref":"T-1","relation":"custom:depends-on","evidence":"EV3"},{"to_kind":"file","to_ref":"design","relation":"supports","evidence":"EV2"}]`
	if res1.Revision.LinksJSON == nil || *res1.Revision.LinksJSON != expectedSnapshot1 {
		got := "<nil>"
		if res1.Revision.LinksJSON != nil {
			got = *res1.Revision.LinksJSON
		}
		t.Fatalf("links_json = %s, want %s", got, expectedSnapshot1)
	}
	for i, edge := range res1.Links {
		if !edge.Active || edge.Source != memoryEdgeSource || edge.OrgID != f.OrgID || edge.ProjectID != f.ProjectID {
			t.Fatalf("link[%d] = %+v", i, edge)
		}
		if i > 0 && res1.Links[i-1].ID >= edge.ID {
			t.Fatalf("links not ordered by id: %q >= %q", res1.Links[i-1].ID, edge.ID)
		}
	}
	if countRows(t, s, "anchor") != 3 {
		t.Fatalf("anchors after create = %d, want 3", countRows(t, s, "anchor"))
	}
	if countRows(t, s, "knowledge_edge") != 2 {
		t.Fatalf("edges after create = %d, want 2", countRows(t, s, "knowledge_edge"))
	}

	// Update with nil Links preserves every active outgoing edge.
	in2 := baseStoreInput(f, "links/key", "v2", "sha256:v2")
	in2.ExpectedParentHash = strPtr(res1.Memory.HeadHash)
	in2.Links = nil
	res2, err := svc.Store(ctx, f.Actor, metaFor("links_preserve"), in2)
	if err != nil {
		t.Fatalf("Store preserve links: %v", err)
	}
	if len(res2.Links) != 2 || res2.Revision.LinksJSON == nil || *res2.Revision.LinksJSON != expectedSnapshot1 {
		t.Fatalf("preserved links = %d, snapshot=%v", len(res2.Links), res2.Revision.LinksJSON)
	}

	// An edge created through LinkEdge from the memory anchor is included by a nil update.
	manualEdge, err := svc.LinkEdge(ctx, f.Actor, metaFor("manual_link"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "memory", Ref: "links/key"}, AnchorRef{Kind: "SERVICE", Ref: "9"},
		"relates_to", "manual evidence", "manual")
	if err != nil {
		t.Fatalf("LinkEdge from memory anchor: %v", err)
	}
	if manualEdge.Source != "manual" || !manualEdge.Active {
		t.Fatalf("manual edge = %+v", manualEdge)
	}
	in3 := baseStoreInput(f, "links/key", "v3", "sha256:v3")
	in3.ExpectedParentHash = strPtr(res2.Memory.HeadHash)
	res3, err := svc.Store(ctx, f.Actor, metaFor("links_preserve_manual"), in3)
	if err != nil {
		t.Fatalf("Store preserve manual link: %v", err)
	}
	if len(res3.Links) != 3 {
		t.Fatalf("links after preserving manual edge = %d, want 3", len(res3.Links))
	}
	const expectedSnapshot3 = `[{"to_kind":"artifact","to_ref":"T-1","relation":"custom:depends-on","evidence":"EV3"},{"to_kind":"file","to_ref":"design","relation":"supports","evidence":"EV2"},{"to_kind":"service","to_ref":"9","relation":"relates_to","evidence":"manual evidence"}]`
	if res3.Revision.LinksJSON == nil || *res3.Revision.LinksJSON != expectedSnapshot3 {
		t.Fatalf("links_json after manual edge = %v, want %s", res3.Revision.LinksJSON, expectedSnapshot3)
	}

	// Non-nil Links replaces the set: updates matching edge evidence, adds new
	// edges, and retires active outgoing edges not in the new set.
	in4 := baseStoreInput(f, "links/key", "v4", "sha256:v4")
	in4.ExpectedParentHash = strPtr(res3.Memory.HeadHash)
	in4.Links = []LinkInput{
		{ToKind: "file", ToRef: "design", Relation: "supports", Evidence: "EV2-updated"},
		{ToKind: "symbol", ToRef: "S-9", Relation: "derived_from", Evidence: "EV4"},
	}
	res4, err := svc.Store(ctx, f.Actor, metaFor("links_replace"), in4)
	if err != nil {
		t.Fatalf("Store replace links: %v", err)
	}
	if len(res4.Links) != 2 {
		t.Fatalf("replaced active links = %d, want 2", len(res4.Links))
	}
	const expectedSnapshot4 = `[{"to_kind":"file","to_ref":"design","relation":"supports","evidence":"EV2-updated"},{"to_kind":"symbol","to_ref":"S-9","relation":"derived_from","evidence":"EV4"}]`
	if res4.Revision.LinksJSON == nil || *res4.Revision.LinksJSON != expectedSnapshot4 {
		t.Fatalf("replaced links_json = %v, want %s", res4.Revision.LinksJSON, expectedSnapshot4)
	}
	if countRows(t, s, "knowledge_edge") != 4 {
		t.Fatalf("total edges after replace = %d, want 4", countRows(t, s, "knowledge_edge"))
	}
	activeRows := requireRows(t, s,
		`SELECT record::id(id) AS id, relation, evidence, active FROM knowledge_edge
		WHERE org_id = $org AND project_id = $proj AND active = true;`,
		map[string]any{"org": f.OrgID, "proj": f.ProjectID})
	if len(activeRows) != 2 {
		t.Fatalf("active edges after replace = %d, want 2: %#v", len(activeRows), activeRows)
	}
	retiredRows := requireRows(t, s,
		`SELECT evidence, active FROM knowledge_edge
		WHERE org_id = $org AND project_id = $proj AND active = false ORDER BY evidence ASC;`,
		map[string]any{"org": f.OrgID, "proj": f.ProjectID})
	if len(retiredRows) != 2 || retiredRows[0]["evidence"] != "EV3" || retiredRows[1]["evidence"] != "manual evidence" {
		t.Fatalf("retired edges after replace = %#v", retiredRows)
	}

	// Non-nil empty Links clears every active outgoing edge.
	in5 := baseStoreInput(f, "links/key", "v5", "sha256:v5")
	in5.ExpectedParentHash = strPtr(res4.Memory.HeadHash)
	in5.Links = []LinkInput{}
	res5, err := svc.Store(ctx, f.Actor, metaFor("links_clear"), in5)
	if err != nil {
		t.Fatalf("Store clear links: %v", err)
	}
	if res5.Links == nil || len(res5.Links) != 0 {
		t.Fatalf("cleared links = %#v, want non-nil empty", res5.Links)
	}
	if res5.Revision.LinksJSON == nil || *res5.Revision.LinksJSON != "[]" {
		t.Fatalf("cleared links_json = %v, want []", res5.Revision.LinksJSON)
	}
	activeRows = requireRows(t, s,
		`SELECT record::id(id) AS id FROM knowledge_edge
		WHERE org_id = $org AND project_id = $proj AND active = true;`,
		map[string]any{"org": f.OrgID, "proj": f.ProjectID})
	if len(activeRows) != 0 {
		t.Fatalf("active edges after clear = %d, want 0", len(activeRows))
	}
	history, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "links/key")
	if err != nil {
		t.Fatalf("History after link revisions: %v", err)
	}
	if len(history) != 5 {
		t.Fatalf("history len = %d, want 5", len(history))
	}
	for i, want := range []string{
		expectedSnapshot1, expectedSnapshot1, expectedSnapshot3, expectedSnapshot4, "[]",
	} {
		if history[i].LinksJSON == nil {
			t.Fatalf("history[%d].LinksJSON nil", i)
		}
		if *history[i].LinksJSON != want {
			t.Fatalf("history[%d].LinksJSON = %s, want %s", i, *history[i].LinksJSON, want)
		}
	}
	for i := range history {
		var parsed []LinkInput
		if err := json.Unmarshal([]byte(*history[i].LinksJSON), &parsed); err != nil {
			t.Fatalf("history[%d].LinksJSON invalid JSON: %v", i, err)
		}
	}
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestGraphLinkRetireAndTraverse(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	a := AnchorRef{Kind: "task", Ref: "A"}
	b := AnchorRef{Kind: "task", Ref: "B"}
	c := AnchorRef{Kind: "task", Ref: "C"}
	d := AnchorRef{Kind: "file", Ref: "D"}
	e := AnchorRef{Kind: "task", Ref: "E"}

	link := func(from, to AnchorRef, relation, evidence, source string) Edge {
		t.Helper()
		edge, err := svc.LinkEdge(ctx, f.Actor, metaFor("link_"+from.Ref+"_"+to.Ref), f.OrgID, f.ProjectID, from, to, relation, evidence, source)
		if err != nil {
			t.Fatalf("LinkEdge(%s->%s): %v", from.Ref, to.Ref, err)
		}
		return edge
	}
	eAB := link(a, b, "supports", "EV_AB", "manual")
	eBC := link(b, c, "contradicts", "EV_BC", "manual")
	eCA := link(c, a, "supports", "EV_CA", "manual")
	eAD := link(a, d, "custom:depends-on", "EV_AD", "manual")
	eBD := link(b, d, "derived_from", "EV_BD", "manual")
	eAE := link(a, e, "supports", "EV_AE", "manual")

	// Duplicate active triple reuses the edge and updates evidence/source.
	eAB2 := link(a, b, "supports", "EV_AB_UPDATED", "manual2")
	if eAB2.ID != eAB.ID || eAB2.Evidence != "EV_AB_UPDATED" || eAB2.Source != "manual2" {
		t.Fatalf("duplicate LinkEdge returned %+v, original %+v", eAB2, eAB)
	}
	activeAB := requireRows(t, s,
		`SELECT record::id(id) AS id FROM knowledge_edge
		WHERE from_anchor_id = $from AND to_anchor_id = $to AND relation = 'supports' AND active = true;`,
		map[string]any{"from": eAB.FromAnchorID, "to": eAB.ToAnchorID})
	if len(activeAB) != 1 {
		t.Fatalf("active duplicate edges = %d, want 1", len(activeAB))
	}
	if countRows(t, s, "anchor") != 5 {
		t.Fatalf("anchors = %d, want 5", countRows(t, s, "anchor"))
	}

	if err := svc.RetireEdge(ctx, f.Actor, metaFor("retire_ae"), f.OrgID, f.ProjectID, eAE.ID); err != nil {
		t.Fatalf("RetireEdge eAE: %v", err)
	}
	// RetireEdge is idempotent and still audits with changed=false.
	if err := svc.RetireEdge(ctx, f.Actor, metaFor("retire_ae_again"), f.OrgID, f.ProjectID, eAE.ID); err != nil {
		t.Fatalf("second RetireEdge eAE: %v", err)
	}
	aeRows := requireRows(t, s, `SELECT active FROM knowledge_edge WHERE record::id(id) = $id;`, map[string]any{"id": eAE.ID})
	if len(aeRows) != 1 || aeRows[0]["active"] != false {
		t.Fatalf("retired edge row = %#v", aeRows)
	}
	if err := svc.RetireEdge(ctx, f.Actor, metaFor("retire_missing"), f.OrgID, f.ProjectID, mustID(t, "edg")); !apperr.IsCode(err, apperr.CodeNotFound) {
		t.Fatalf("RetireEdge missing error = %v, want not_found", err)
	}

	refsOf := func(nodes []Anchor) map[string]bool {
		t.Helper()
		out := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			if out[n.Ref] {
				t.Fatalf("duplicate node ref %q", n.Ref)
			}
			out[n.Ref] = true
		}
		return out
	}
	idsOfEdges := func(edges []Edge) map[string]bool {
		t.Helper()
		out := make(map[string]bool, len(edges))
		for i, edge := range edges {
			if !edge.Active {
				t.Fatalf("traversal returned inactive edge %+v", edge)
			}
			if out[edge.ID] {
				t.Fatalf("duplicate edge %q", edge.ID)
			}
			if i > 0 && edges[i-1].ID >= edge.ID {
				t.Fatalf("edges not sorted by ID: %q >= %q", edges[i-1].ID, edge.ID)
			}
			out[edge.ID] = true
		}
		return out
	}
	nodesSortedByID := func(nodes []Anchor) {
		t.Helper()
		for i := 1; i < len(nodes); i++ {
			if nodes[i-1].ID >= nodes[i].ID {
				t.Fatalf("nodes not sorted by ID: %q >= %q", nodes[i-1].ID, nodes[i].ID)
			}
		}
	}
	expectGraph := func(label string, g GraphResult, wantStart AnchorRef, wantNodes []string, wantEdges map[string]bool) {
		t.Helper()
		if g.Nodes == nil || g.Edges == nil {
			t.Fatalf("%s: nodes/edges must be non-nil", label)
		}
		nodesSortedByID(g.Nodes)
		gotNodes := refsOf(g.Nodes)
		if len(gotNodes) != len(wantNodes) {
			t.Fatalf("%s: nodes = %v, want %v", label, gotNodes, wantNodes)
		}
		for _, ref := range wantNodes {
			if !gotNodes[ref] {
				t.Fatalf("%s: missing node %s in %v", label, ref, gotNodes)
			}
		}
		gotEdges := idsOfEdges(g.Edges)
		if len(gotEdges) != len(wantEdges) {
			t.Fatalf("%s: edges = %d (%v), want %d", label, len(gotEdges), gotEdges, len(wantEdges))
		}
		for id := range wantEdges {
			if !gotEdges[id] {
				t.Fatalf("%s: missing edge %s in %v", label, id, gotEdges)
			}
		}
		if g.Start != wantStart {
			t.Fatalf("%s: start = %+v, want %+v", label, g.Start, wantStart)
		}
	}

	g, err := svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 1, "out", nil)
	if err != nil {
		t.Fatalf("Traverse out depth1: %v", err)
	}
	expectGraph("out d1", g, a, []string{"B", "D"}, map[string]bool{eAB.ID: true, eAD.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 2, "out", nil)
	if err != nil {
		t.Fatalf("Traverse out depth2: %v", err)
	}
	expectGraph("out d2", g, a, []string{"B", "C", "D"}, map[string]bool{eAB.ID: true, eAD.ID: true, eBC.ID: true, eBD.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 3, "out", nil)
	if err != nil {
		t.Fatalf("Traverse out depth3: %v", err)
	}
	expectGraph("out d3 cycle", g, a, []string{"B", "C", "D"}, map[string]bool{eAB.ID: true, eAD.ID: true, eBC.ID: true, eBD.ID: true, eCA.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 1, "in", nil)
	if err != nil {
		t.Fatalf("Traverse in depth1: %v", err)
	}
	expectGraph("in d1", g, a, []string{"C"}, map[string]bool{eCA.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 1, "both", nil)
	if err != nil {
		t.Fatalf("Traverse both depth1: %v", err)
	}
	expectGraph("both d1", g, a, []string{"B", "C", "D"}, map[string]bool{eAB.ID: true, eAD.ID: true, eCA.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, d, 2, "both", nil)
	if err != nil {
		t.Fatalf("Traverse both from D: %v", err)
	}
	expectGraph("both d2 from D", g, d, []string{"A", "B", "C"}, map[string]bool{eAB.ID: true, eBC.ID: true, eCA.ID: true, eAD.ID: true, eBD.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 3, "out", []string{"supports"})
	if err != nil {
		t.Fatalf("Traverse relation filter: %v", err)
	}
	expectGraph("out d3 supports", g, a, []string{"B"}, map[string]bool{eAB.ID: true})

	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, 1, "out", []string{"custom:depends-on"})
	if err != nil {
		t.Fatalf("Traverse custom relation filter: %v", err)
	}
	expectGraph("out d1 custom", g, a, []string{"D"}, map[string]bool{eAD.ID: true})

	// Unknown start anchor returns an empty non-nil graph.
	g, err = svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, AnchorRef{Kind: "task", Ref: "missing"}, 2, "both", nil)
	if err != nil {
		t.Fatalf("Traverse missing start: %v", err)
	}
	if g.Nodes == nil || g.Edges == nil || len(g.Nodes) != 0 || len(g.Edges) != 0 {
		t.Fatalf("missing start graph = %#v", g)
	}

	// Invalid traversal parameters and link inputs.
	for _, tc := range []struct {
		name      string
		depth     int
		direction string
		relations []string
	}{
		{"depth zero", 0, "out", nil},
		{"depth five", 5, "out", nil},
		{"direction bad", 1, "sideways", nil},
		{"direction empty", 1, " ", nil},
		{"relation bad", 1, "out", []string{"bogus"}},
		{"relation custom empty", 1, "out", []string{"custom:"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, a, tc.depth, tc.direction, tc.relations); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
				t.Fatalf("Traverse error = %v, want invalid_argument", err)
			}
		})
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_rel"), f.OrgID, f.ProjectID, a, b, "bogus", "ev", "src"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge invalid relation error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_ev"), f.OrgID, f.ProjectID, a, b, "supports", "  ", "src"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge empty evidence error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_src"), f.OrgID, f.ProjectID, a, b, "supports", "ev", " "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge empty source error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_from"), f.OrgID, f.ProjectID, AnchorRef{}, b, "supports", "ev", "src"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge empty from error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_to"), f.OrgID, f.ProjectID, a, AnchorRef{Kind: "task"}, "supports", "ev", "src"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge empty to ref error = %v", err)
	}
	if countRows(t, s, "anchor") != 5 || countRows(t, s, "knowledge_edge") != 6 {
		t.Fatalf("invalid inputs created rows: anchors=%d edges=%d", countRows(t, s, "anchor"), countRows(t, s, "knowledge_edge"))
	}
	// Ensure evidence and source never leak into audit/outbox.
	for _, table := range []string{"audit_event", "outbox_event"} {
		column := "metadata_json"
		if table == "outbox_event" {
			column = "payload_json"
		}
		for _, row := range requireRows(t, s, `SELECT `+column+` FROM `+table+`;`, nil) {
			text := stringValue(row[column])
			if strings.Contains(text, "EV_AB_UPDATED") || strings.Contains(text, "EV_AE") {
				t.Fatalf("%s leaked edge evidence/source: %s", table, text)
			}
		}
	}
	if err := events.VerifyChain(ctx, s, "project:"+f.ProjectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}
