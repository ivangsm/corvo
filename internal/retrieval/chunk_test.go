package retrieval

import (
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChunkTextDeterministicLosslessAndBounded(t *testing.T) {
	words := make([]string, 0, 900)
	for i := 0; i < 900; i++ {
		words = append(words, "word"+strings.Repeat("x", i%7))
	}
	content := strings.Join(words, " ") + "\n\nfinal paragraph punctuation, preserved."

	first := chunkText(content)
	second := chunkText(content)
	if len(first) != len(second) {
		t.Fatalf("chunk counts differ: %d vs %d", len(first), len(second))
	}
	if len(first) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(first))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("chunk %d nondeterministic", i)
		}
		if strings.TrimSpace(first[i]) == "" {
			t.Fatalf("chunk %d is empty", i)
		}
		if utf8.RuneCountInString(first[i]) > maxChunkChars {
			t.Fatalf("chunk %d exceeds max chars: %d", i, utf8.RuneCountInString(first[i]))
		}
		fields := strings.Fields(first[i])
		if len(fields) > maxChunkWords {
			t.Fatalf("chunk %d has %d words, want <= %d", i, len(fields), maxChunkWords)
		}
		if estimateTokens(first[i]) <= 0 {
			t.Fatalf("chunk %d token estimate not positive", i)
		}
	}
	var gotFields []string
	for _, chunk := range first {
		gotFields = append(gotFields, strings.Fields(chunk)...)
	}
	wantFields := strings.Fields(content)
	if len(gotFields) != len(wantFields) {
		t.Fatalf("lost fields: got %d want %d", len(gotFields), len(wantFields))
	}
	for i := range wantFields {
		if gotFields[i] != wantFields[i] {
			t.Fatalf("field %d = %q, want %q", i, gotFields[i], wantFields[i])
		}
	}

	giant := strings.Repeat("a", maxChunkChars*2+17)
	pieces := chunkText(giant)
	if len(pieces) != 3 {
		t.Fatalf("giant word pieces = %d, want 3", len(pieces))
	}
	if strings.Join(pieces, "") != giant {
		t.Fatalf("giant word split lost characters")
	}
	for i, piece := range pieces {
		if utf8.RuneCountInString(piece) > maxChunkChars {
			t.Fatalf("giant piece %d too large: %d", i, len(piece))
		}
	}
	if got := chunkText("  \n\t "); got != nil {
		t.Fatalf("whitespace chunking = %#v, want nil", got)
	}
}

func TestSanitizeQueryTokensAndSnippet(t *testing.T) {
	tokens := sanitizeQueryTokens("  Webhook, RETRY!! webhook -- idempotencia_993  ")
	want := []string{"webhook", "retry", "idempotencia", "993"}
	if len(tokens) != len(want) {
		t.Fatalf("tokens = %#v, want %#v", tokens, want)
	}
	for i := range want {
		if tokens[i] != want[i] {
			t.Fatalf("tokens = %#v, want %#v", tokens, want)
		}
	}
	if got := sanitizeQueryTokens("!!! ??? ,,,"); got != nil {
		t.Fatalf("punctuation-only tokens = %#v, want nil", got)
	}

	long := strings.Repeat("filler ", 60) + "retry token in the middle " + strings.Repeat("tail ", 80)
	snippet := buildSnippet(long, []string{"retry", "token"}, maxSnippetRunes)
	if snippet == "" {
		t.Fatalf("empty snippet")
	}
	if n := utf8.RuneCountInString(snippet); n > maxSnippetRunes {
		t.Fatalf("snippet runes = %d, want <= %d", n, maxSnippetRunes)
	}
	if !strings.Contains(snippet, "retry") {
		t.Fatalf("snippet missing matched term: %q", snippet)
	}
	if again := buildSnippet(long, []string{"retry", "token"}, maxSnippetRunes); again != snippet {
		t.Fatalf("snippet nondeterministic")
	}
	first := buildSnippet(long, []string{"absent"}, maxSnippetRunes)
	if n := utf8.RuneCountInString(first); n > maxSnippetRunes {
		t.Fatalf("first-window snippet runes = %d", n)
	}
	if !strings.HasPrefix(first, "filler") {
		t.Fatalf("no-match snippet should start at beginning: %q", first)
	}
	if got := buildSnippet("short", []string{"short"}, maxSnippetRunes); got != "short" {
		t.Fatalf("short snippet = %q", got)
	}
}

func TestEstimateTokens(t *testing.T) {
	if estimateTokens("") != 0 || estimateTokens("   \n") != 0 {
		t.Fatalf("blank text must estimate to zero tokens")
	}
	if got := estimateTokens("abcd"); got != 1 {
		t.Fatalf("abcd estimate = %d, want 1", got)
	}
	if got := estimateTokens("abcde"); got != 2 {
		t.Fatalf("abcde estimate = %d, want 2", got)
	}
}

func TestFuseRRFWeightedAndDeterministic(t *testing.T) {
	lexRank1, lexRank2 := 1, 2
	vecRank1, vecRank2 := 1, 2
	lexical := []SearchHit{
		{ChunkID: "lex1", Text: "a", LexicalRank: &lexRank1},
		{ChunkID: "shared", Text: "b", LexicalRank: &lexRank2},
	}
	vector := []SearchHit{
		{ChunkID: "shared", Text: "b", VectorRank: &vecRank1},
		{ChunkID: "vec2", Text: "c", VectorRank: &vecRank2},
	}
	hits := fuseRRF(lexical, vector, 10)
	if len(hits) != 3 {
		t.Fatalf("fused hits = %d, want 3 (deduped)", len(hits))
	}
	wantOrder := []string{"shared", "vec2", "lex1"}
	for i, id := range wantOrder {
		if hits[i].ChunkID != id {
			t.Fatalf("hit[%d] = %s, want %s (scores: %+v)", i, hits[i].ChunkID, id, hits)
		}
	}
	wantShared := 0.35/(60+2) + 0.65/(60+1)
	wantVec2 := 0.65 / (60 + 2)
	wantLex1 := 0.35 / (60 + 1)
	if math.Abs(hits[0].Score-wantShared) > 1e-12 {
		t.Fatalf("shared score = %v, want %v", hits[0].Score, wantShared)
	}
	if math.Abs(hits[1].Score-wantVec2) > 1e-12 {
		t.Fatalf("vec2 score = %v, want %v", hits[1].Score, wantVec2)
	}
	if math.Abs(hits[2].Score-wantLex1) > 1e-12 {
		t.Fatalf("lex1 score = %v, want %v", hits[2].Score, wantLex1)
	}
	if hits[0].LexicalRank == nil || *hits[0].LexicalRank != 2 ||
		hits[0].VectorRank == nil || *hits[0].VectorRank != 1 {
		t.Fatalf("shared ranks = %v/%v, want 2/1", hits[0].LexicalRank, hits[0].VectorRank)
	}
	if hits[1].LexicalRank != nil || hits[1].VectorRank == nil || *hits[1].VectorRank != 2 {
		t.Fatalf("vec2 ranks = %v/%v", hits[1].LexicalRank, hits[1].VectorRank)
	}
	if hits[2].LexicalRank == nil || *hits[2].LexicalRank != 1 || hits[2].VectorRank != nil {
		t.Fatalf("lex1 ranks = %v/%v", hits[2].LexicalRank, hits[2].VectorRank)
	}
	limited := fuseRRF(lexical, vector, 2)
	if len(limited) != 2 || limited[0].ChunkID != "shared" || limited[1].ChunkID != "vec2" {
		t.Fatalf("limited fused = %+v", limited)
	}
	empty := fuseRRF(nil, nil, 10)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty fuse = %#v, want non-nil empty", empty)
	}
}
