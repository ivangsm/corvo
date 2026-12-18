package memory

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestInvalidInputsCreateNoRows(t *testing.T) {
	svc, s := newTestService(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)

	blankSlate := []string{"memory_entry", "memory_revision", "anchor", "knowledge_edge", "audit_event", "outbox_event"}
	assertEmpty := func(label string) {
		t.Helper()
		for _, table := range blankSlate {
			if n := countRows(t, s, table); n != 0 {
				t.Fatalf("%s: %s rows = %d, want 0", label, table, n)
			}
		}
	}

	storeCases := []struct {
		name string
		mut  func(*StoreInput)
	}{
		{"missing key", func(in *StoreInput) { in.Key = "  " }},
		{"control key", func(in *StoreInput) { in.Key = "bad\nkey" }},
		{"empty content", func(in *StoreInput) { in.Content = "  \n " }},
		{"missing digest", func(in *StoreInput) { in.Digest = " " }},
		{"control digest", func(in *StoreInput) { in.Digest = "sha\n256" }},
		{"missing author principal", func(in *StoreInput) { in.AuthorPrincipalID = "" }},
		{"missing author kind", func(in *StoreInput) { in.AuthorKind = " " }},
		{"missing workspace", func(in *StoreInput) { in.WorkspaceID = "" }},
		{"missing project", func(in *StoreInput) { in.ProjectID = " " }},
		{"link empty to_kind", func(in *StoreInput) {
			in.Links = []LinkInput{{ToKind: "", ToRef: "r", Relation: "supports", Evidence: "ev"}}
		}},
		{"link empty to_ref", func(in *StoreInput) {
			in.Links = []LinkInput{{ToKind: "file", ToRef: " ", Relation: "supports", Evidence: "ev"}}
		}},
		{"link invalid relation", func(in *StoreInput) {
			in.Links = []LinkInput{{ToKind: "file", ToRef: "r", Relation: "bogus", Evidence: "ev"}}
		}},
		{"link empty evidence", func(in *StoreInput) {
			in.Links = []LinkInput{{ToKind: "file", ToRef: "r", Relation: "supports", Evidence: " "}}
		}},
		{"link unknown to_kind", func(in *StoreInput) {
			in.Links = []LinkInput{{ToKind: "doc", ToRef: "r", Relation: "supports", Evidence: "ev"}}
		}},
		{"link control to_kind", func(in *StoreInput) {
			in.Links = []LinkInput{{ToKind: "file\n", ToRef: "r", Relation: "supports", Evidence: "ev"}}
		}},
	}
	for _, tc := range storeCases {
		t.Run("store_"+tc.name, func(t *testing.T) {
			in := baseStoreInput(f, "key", "content", "digest")
			tc.mut(&in)
			if _, err := svc.Store(ctx, f.Actor, metaFor("bad_store"), in); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
				t.Fatalf("Store error = %v, want invalid_argument", err)
			}
			assertEmpty(tc.name)
		})
	}

	// Valid baseline for invalid read/edge/traversal cases.
	if _, err := svc.Store(ctx, f.Actor, metaFor("seed"), baseStoreInput(f, "key", "content", "digest")); err != nil {
		t.Fatalf("seed Store: %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("seed_link"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "task", Ref: "A"}, AnchorRef{Kind: "task", Ref: "B"}, "supports", "ev", "manual"); err != nil {
		t.Fatalf("seed LinkEdge: %v", err)
	}
	before := map[string]int{}
	for _, table := range blankSlate {
		before[table] = countRows(t, s, table)
	}

	if _, err := svc.Get(ctx, f.Actor, f.OrgID, f.ProjectID, " "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Get empty key error = %v", err)
	}
	if _, err := svc.Get(ctx, f.Actor, f.OrgID, " ", "key"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Get empty project error = %v", err)
	}
	if _, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, ""); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("History empty key error = %v", err)
	}
	if _, err := svc.ListManifest(ctx, f.Actor, f.OrgID, ""); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("ListManifest empty project error = %v", err)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("bad_archive"), f.OrgID, f.ProjectID, "key", " "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Archive empty reason error = %v", err)
	}
	if _, err := svc.Archive(ctx, f.Actor, metaFor("bad_archive_key"), f.OrgID, f.ProjectID, " ", "reason"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Archive empty key error = %v", err)
	}
	if err := svc.RetireEdge(ctx, f.Actor, metaFor("bad_retire"), f.OrgID, f.ProjectID, " "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("RetireEdge empty id error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_link"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "task", Ref: "A"}, AnchorRef{Kind: "task", Ref: "B"}, "supports", "ev", " "); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge empty source error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_from_kind"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "doc", Ref: "A"}, AnchorRef{Kind: "task", Ref: "B"}, "supports", "ev", "manual"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge unknown from kind error = %v", err)
	}
	if _, err := svc.LinkEdge(ctx, f.Actor, metaFor("bad_to_kind"), f.OrgID, f.ProjectID,
		AnchorRef{Kind: "task", Ref: "A"}, AnchorRef{Kind: "ticket", Ref: "B"}, "supports", "ev", "manual"); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("LinkEdge unknown to kind error = %v", err)
	}
	for _, tc := range []struct {
		name  string
		start AnchorRef
		depth int
		dir   string
		rels  []string
	}{
		{"empty start kind", AnchorRef{Ref: "A"}, 1, "out", nil},
		{"unknown start kind", AnchorRef{Kind: "doc", Ref: "A"}, 1, "out", nil},
		{"empty start ref", AnchorRef{Kind: "task"}, 1, "out", nil},
		{"depth low", AnchorRef{Kind: "task", Ref: "A"}, 0, "out", nil},
		{"depth high", AnchorRef{Kind: "task", Ref: "A"}, 5, "out", nil},
		{"bad direction", AnchorRef{Kind: "task", Ref: "A"}, 1, "up", nil},
		{"bad relation filter", AnchorRef{Kind: "task", Ref: "A"}, 1, "out", []string{"bogus"}},
	} {
		t.Run("traverse_"+tc.name, func(t *testing.T) {
			if _, err := svc.Traverse(ctx, f.Actor, f.OrgID, f.ProjectID, tc.start, tc.depth, tc.dir, tc.rels); !apperr.IsCode(err, apperr.CodeInvalidArgument) {
				t.Fatalf("Traverse error = %v", err)
			}
		})
	}
	for _, table := range blankSlate {
		if got := countRows(t, s, table); got != before[table] {
			t.Fatalf("invalid inputs changed %s rows: %d -> %d", table, before[table], got)
		}
	}
}
