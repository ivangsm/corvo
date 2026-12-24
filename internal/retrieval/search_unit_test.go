package retrieval

import (
	"reflect"
	"strings"
	"testing"
)

func TestBuildFTSMatchCapsClausesAndPrioritizesOriginals(t *testing.T) {
	terms := make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		terms = append(terms, "term"+string(rune('a'+(i%26)))+string(rune('0'+(i/26))))
	}
	matchExpr, scoreExpr, vars := buildFTSMatch(terms)
	if len(vars) != maxFTSClauses {
		t.Fatalf("vars len = %d, want %d", len(vars), maxFTSClauses)
	}
	if strings.Count(matchExpr, "@") != maxFTSClauses*2 {
		t.Fatalf("matchExpr ref count mismatch: %s", matchExpr)
	}
	if strings.Count(scoreExpr, "search::score(") != maxFTSClauses {
		t.Fatalf("scoreExpr count mismatch: %s", scoreExpr)
	}
	for i := 0; i < maxFTSClauses; i++ {
		if got := vars["term_"+string(rune('0'+i))]; i < 10 && got != terms[i] {
			t.Fatalf("term_%d = %q, want original %q", i, got, terms[i])
		}
	}
}

func TestExpandQueryTokens(t *testing.T) {
	cases := []struct {
		name   string
		tokens []string
		want   []string
	}{
		{
			name:   "singular expands to plural variants",
			tokens: []string{"webhook", "flor", "documento"},
			want: []string{
				"webhook", "webhooks", "webhookes",
				"flor", "flors", "flores",
				"documento", "documentos", "documentoes",
			},
		},
		{
			name:   "plural strips spanish endings",
			tokens: []string{"webhooks", "flores"},
			want:   []string{"webhooks", "webhook", "flores", "flor"},
		},
		{
			name:   "short tokens are not expanded",
			tokens: []string{"sol", "es", "de"},
			want:   []string{"sol", "es", "de"},
		},
		{
			name:   "duplicates and existing variants are deduplicated in order",
			tokens: []string{"token", "tokens", "token"},
			want:   []string{"token", "tokens", "tokenes"},
		},
		{
			name:   "empty tokens are ignored",
			tokens: []string{"", "rojo", ""},
			want:   []string{"rojo", "rojos", "rojoes"},
		},
		{
			name:   "rune length governs expansion",
			tokens: []string{"ñandú"},
			want:   []string{"ñandú", "ñandús", "ñandúes"},
		},
		{
			name:   "no tokens",
			tokens: nil,
			want:   []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := expandQueryTokens(tc.tokens)
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("expandQueryTokens(%v) = %v, want %v", tc.tokens, got, tc.want)
			}
		})
	}
}

func TestFinalizeHitsDeduplicatesByMemory(t *testing.T) {
	hits := []SearchHit{
		{ChunkID: "chk_1", MemoryID: "mem_1", MemoryKey: "docs/a", Text: "alpha unique", Score: 0.9},
		{ChunkID: "chk_2", MemoryID: "mem_1", MemoryKey: "docs/a", Text: "alpha other chunk", Score: 0.8},
		{ChunkID: "chk_3", MemoryID: "mem_2", MemoryKey: "docs/b", Text: "beta unique", Score: 0.7},
	}
	got := finalizeHits(hits, []string{"alpha"}, 10)
	if len(got) != 2 {
		t.Fatalf("finalizeHits returned %d hits, want 2: %+v", len(got), got)
	}
	if got[0].ChunkID != "chk_1" || got[1].ChunkID != "chk_3" {
		t.Fatalf("finalizeHits order = [%s %s], want [chk_1 chk_3]", got[0].ChunkID, got[1].ChunkID)
	}
	if got[0].Score != 0.9 || got[1].Score != 0.7 {
		t.Fatalf("finalizeHits modified scores: %+v", got)
	}
}

func TestFinalizeHitsDeduplicatesMirrorContentAcrossKeys(t *testing.T) {
	hits := []SearchHit{
		{ChunkID: "chk_b", MemoryID: "mem_1", MemoryKey: "mirror/b", Text: "same shared text", Score: 0.8},
		{ChunkID: "chk_a", MemoryID: "mem_2", MemoryKey: "mirror/a", Text: "  same shared text\n", Score: 0.8},
		{ChunkID: "chk_c", MemoryID: "mem_3", MemoryKey: "mirror/c", Text: "different text", Score: 0.7},
	}
	got := finalizeHits(hits, nil, 10)
	if len(got) != 2 {
		t.Fatalf("finalizeHits returned %d hits, want 2: %+v", len(got), got)
	}
	if got[0].ChunkID != "chk_a" || got[1].ChunkID != "chk_c" {
		t.Fatalf("finalizeHits kept chunks [%s %s], want [chk_a chk_c]", got[0].ChunkID, got[1].ChunkID)
	}
}

func TestFinalizeHitsKeyMatchBoostAndOrdering(t *testing.T) {
	terms := []string{"auth", "token", "retry", "extra", "ab", "token"}
	hits := []SearchHit{
		// Four matching terms, capped at three -> 0.5 * 1.75 = 0.875.
		{ChunkID: "chk_1", MemoryID: "mem_1", MemoryKey: "docs/auth-token-retry-extra", Text: "one", Score: 0.5},
		// No matching key terms.
		{ChunkID: "chk_2", MemoryID: "mem_2", MemoryKey: "docs/plain-key", Text: "two", Score: 1.0},
		// One matching term -> 0.5 * 1.25 = 0.625.
		{ChunkID: "chk_3", MemoryID: "mem_3", MemoryKey: "docs/TOKEN", Text: "three", Score: 0.5},
		// Short term "ab" is ignored so no boost.
		{ChunkID: "chk_4", MemoryID: "mem_4", MemoryKey: "docs/ab", Text: "four", Score: 0.75},
	}
	got := finalizeHits(hits, terms, 10)
	wantOrder := []string{"chk_2", "chk_1", "chk_4", "chk_3"}
	gotOrder := make([]string, len(got))
	for i, hit := range got {
		gotOrder[i] = hit.ChunkID
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("finalizeHits order = %v, want %v", gotOrder, wantOrder)
	}
	wantScores := map[string]float64{"chk_1": 0.5, "chk_2": 1.0, "chk_3": 0.5, "chk_4": 0.75}
	for _, hit := range got {
		if hit.Score != wantScores[hit.ChunkID] {
			t.Fatalf("finalizeHits changed score for %s to %v, want %v", hit.ChunkID, hit.Score, wantScores[hit.ChunkID])
		}
	}
}

func TestFinalizeHitsDeterministicTieBreakAndLimit(t *testing.T) {
	hits := []SearchHit{
		{ChunkID: "chk_b", MemoryID: "mem_b", MemoryKey: "docs/b", Text: "text b", Score: 0.5},
		{ChunkID: "chk_a", MemoryID: "mem_a", MemoryKey: "docs/a", Text: "text a", Score: 0.5},
		{ChunkID: "chk_c", MemoryID: "mem_c", MemoryKey: "docs/c", Text: "text c", Score: 0.5},
	}
	got := finalizeHits(hits, nil, 10)
	wantOrder := []string{"chk_a", "chk_b", "chk_c"}
	gotOrder := make([]string, len(got))
	for i, hit := range got {
		gotOrder[i] = hit.ChunkID
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("finalizeHits order = %v, want %v", gotOrder, wantOrder)
	}
	limited := finalizeHits(hits, nil, 2)
	if len(limited) != 2 || limited[0].ChunkID != "chk_a" || limited[1].ChunkID != "chk_b" {
		t.Fatalf("finalizeHits limit = %+v, want [chk_a chk_b]", limited)
	}
}

func TestFetchWindowHelpers(t *testing.T) {
	initialCases := []struct {
		limit int
		want  int
	}{
		{limit: 1, want: 50},
		{limit: 5, want: 50},
		{limit: 10, want: 50},
		{limit: 25, want: 50},
		{limit: 26, want: 104},
		{limit: 50, want: 200},
		{limit: maxFetchWindow + 100, want: maxFetchWindow},
	}
	for _, tc := range initialCases {
		if got := initialFetchWindow(tc.limit); got != tc.want {
			t.Fatalf("initialFetchWindow(%d) = %d, want %d", tc.limit, got, tc.want)
		}
	}

	nextCases := []struct {
		current int
		limit   int
		want    int
	}{
		{current: 7, limit: 5, want: 14},
		{current: 3, limit: 1, want: 6},
		{current: 1, limit: 10, want: 11},
		{current: maxFetchWindow / 2, limit: 50, want: maxFetchWindow},
		{current: maxFetchWindow, limit: 50, want: maxFetchWindow},
	}
	for _, tc := range nextCases {
		if got := nextFetchWindow(tc.current, tc.limit); got != tc.want {
			t.Fatalf("nextFetchWindow(%d, %d) = %d, want %d", tc.current, tc.limit, got, tc.want)
		}
	}
}

func TestAdaptiveHitsSmallLimitUsesSingleBoundedWindow(t *testing.T) {
	var windows []int
	fetch := func(window int) ([]SearchHit, bool, error) {
		windows = append(windows, window)
		hits := make([]SearchHit, 0, 5)
		for i := 0; i < 5; i++ {
			hits = append(hits, SearchHit{
				ChunkID:   "chk_" + string(rune('a'+i)),
				MemoryID:  "mem_" + string(rune('a'+i)),
				MemoryKey: "docs/" + string(rune('a'+i)),
				Text:      "unique " + string(rune('a'+i)),
				Score:     1 - float64(i)*0.1,
			})
		}
		return hits, len(hits) < window, nil
	}
	got, err := adaptiveHits(5, fetch, func(hits []SearchHit) []SearchHit {
		return finalizeHits(hits, nil, 5)
	})
	if err != nil {
		t.Fatalf("adaptiveHits error: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("adaptiveHits returned %d hits, want 5", len(got))
	}
	if !reflect.DeepEqual(windows, []int{maxLimit}) {
		t.Fatalf("adaptiveHits requested windows %v, want [%d]", windows, maxLimit)
	}
}

func TestAdaptiveHitsGrowsAfterDedupeAndStopsWhenExhausted(t *testing.T) {
	var windows []int
	fetch := func(window int) ([]SearchHit, bool, error) {
		windows = append(windows, window)
		if window == initialFetchWindow(5) {
			hits := make([]SearchHit, 0, window)
			for i := 0; i < window; i++ {
				// Only two distinct memories among the initial window.
				mem := "mem_a"
				key := "docs/a"
				if i%2 == 1 {
					mem = "mem_b"
					key = "docs/b"
				}
				hits = append(hits, SearchHit{
					ChunkID:   "chk_init_" + string(rune('a'+i)),
					MemoryID:  mem,
					MemoryKey: key,
					Text:      "init text " + string(rune('a'+i)),
					Score:     1 - float64(i)*0.01,
				})
			}
			return hits, false, nil
		}
		hits := make([]SearchHit, 0, 5)
		for i := 0; i < 5; i++ {
			hits = append(hits, SearchHit{
				ChunkID:   "chk_next_" + string(rune('a'+i)),
				MemoryID:  "mem_next_" + string(rune('a'+i)),
				MemoryKey: "docs/next/" + string(rune('a'+i)),
				Text:      "next unique " + string(rune('a'+i)),
				Score:     0.9 - float64(i)*0.01,
			})
		}
		return hits, true, nil
	}
	got, err := adaptiveHits(5, fetch, func(hits []SearchHit) []SearchHit {
		return finalizeHits(hits, nil, 5)
	})
	if err != nil {
		t.Fatalf("adaptiveHits error: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("adaptiveHits returned %d hits, want 5: %+v", len(got), got)
	}
	if !reflect.DeepEqual(windows, []int{initialFetchWindow(5), nextFetchWindow(initialFetchWindow(5), 5)}) {
		t.Fatalf("adaptiveHits windows = %v", windows)
	}

	exhaustedFetch := func(window int) ([]SearchHit, bool, error) {
		hits := []SearchHit{
			{ChunkID: "chk_x", MemoryID: "mem_x", MemoryKey: "docs/x", Text: "x", Score: 0.5},
			{ChunkID: "chk_y", MemoryID: "mem_y", MemoryKey: "docs/y", Text: "y", Score: 0.4},
		}
		return hits, true, nil
	}
	limited, err := adaptiveHits(5, exhaustedFetch, func(hits []SearchHit) []SearchHit {
		return finalizeHits(hits, nil, 5)
	})
	if err != nil {
		t.Fatalf("adaptiveHits exhausted error: %v", err)
	}
	if len(limited) != 2 {
		t.Fatalf("adaptiveHits exhausted returned %d hits, want 2", len(limited))
	}
}
