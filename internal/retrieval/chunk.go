package retrieval

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxChunkWords    = 400
	maxChunkChars    = 1600
	maxSnippetRunes  = 200
	tokenCharsApprox = 4
)

// estimateTokens approximates token count from UTF-8 rune length at ~4 runes
// per token. Empty or whitespace-only text estimates to zero.
func estimateTokens(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return 0
	}
	return (n + tokenCharsApprox - 1) / tokenCharsApprox
}

type wordSpan struct {
	start int // byte offset in original content
	end   int
}

// chunkText deterministically splits content into ordered chunks bounded by
// roughly maxChunkWords words and maxChunkChars characters. Original word
// order and all non-whitespace characters are preserved. Never returns empty
// chunks.
func chunkText(content string) []string {
	spans := scanWordSpans(content)
	if len(spans) == 0 {
		return nil
	}
	// Precompute cumulative rune offsets at each span boundary once so the
	// sliding-window scan below is O(total runes) instead of O(words * chars).
	startRunes := make([]int, len(spans))
	endRunes := make([]int, len(spans))
	totalRunes := 0
	prevByte := 0
	for i, span := range spans {
		totalRunes += utf8.RuneCountInString(content[prevByte:span.start])
		startRunes[i] = totalRunes
		totalRunes += utf8.RuneCountInString(content[span.start:span.end])
		endRunes[i] = totalRunes
		prevByte = span.end
	}
	chunks := make([]string, 0, len(spans)/maxChunkWords+1)

	startSpan := 0
	for startSpan < len(spans) {
		endSpan := startSpan
		for endSpan < len(spans) {
			chunkRunes := endRunes[endSpan] - startRunes[startSpan]
			if endSpan > startSpan && (endSpan-startSpan >= maxChunkWords || chunkRunes > maxChunkChars) {
				break
			}
			// A single oversized word is split below into bounded pieces.
			if endSpan == startSpan && chunkRunes > maxChunkChars {
				break
			}
			endSpan++
		}
		if endSpan == startSpan {
			// Single oversized token: split it by runes into maxChunkChars pieces.
			span := spans[startSpan]
			piece := content[span.start:span.end]
			pieces := splitRunes(piece, maxChunkChars)
			for _, p := range pieces {
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					chunks = append(chunks, trimmed)
				}
			}
			startSpan++
			continue
		}
		chunk := strings.TrimSpace(content[spans[startSpan].start:spans[endSpan-1].end])
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		startSpan = endSpan
	}
	return chunks
}

func splitRunes(text string, maxRunes int) []string {
	if maxRunes <= 0 {
		return []string{text}
	}
	runes := []rune(text)
	out := make([]string, 0, (len(runes)+maxRunes-1)/maxRunes)
	for len(runes) > 0 {
		n := maxRunes
		if n > len(runes) {
			n = len(runes)
		}
		out = append(out, string(runes[:n]))
		runes = runes[n:]
	}
	return out
}

func scanWordSpans(content string) []wordSpan {
	spans := make([]wordSpan, 0, len(content)/5+1)
	start := -1
	for i, r := range content {
		if unicode.IsSpace(r) {
			if start >= 0 {
				spans = append(spans, wordSpan{start: start, end: i})
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		spans = append(spans, wordSpan{start: start, end: len(content)})
	}
	return spans
}

// sanitizeQueryTokens extracts lowercase alphanumeric terms, preserving order
// and dropping duplicates. It returns nil when no safe term remains.
func sanitizeQueryTokens(query string) []string {
	tokens := make([]string, 0, 8)
	seen := make(map[string]struct{}, 8)
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		token := b.String()
		b.Reset()
		if _, ok := seen[token]; ok {
			return
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	for _, r := range query {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		flush()
	}
	flush()
	if len(tokens) == 0 {
		return nil
	}
	return tokens
}

// buildSnippet returns a deterministic excerpt of at most maxRunes runes,
// centered around the earliest occurrence of any term when present.
func buildSnippet(text string, terms []string, maxRunes int) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	rs := []rune(trimmed)
	if len(rs) <= maxRunes {
		return trimmed
	}
	if maxRunes <= 3 {
		return string(rs[:maxRunes])
	}

	lower := strings.ToLower(trimmed)
	match := -1
	for _, term := range terms {
		if term == "" {
			continue
		}
		idx := strings.Index(lower, strings.ToLower(term))
		if idx < 0 {
			continue
		}
		pos := utf8.RuneCountInString(trimmed[:idx])
		if match < 0 || pos < match {
			match = pos
		}
	}

	center := match
	if center < 0 {
		center = 0
	}
	start := center - maxRunes/5
	if match < 0 {
		start = 0
	}
	if start < 0 {
		start = 0
	}
	if start+maxRunes > len(rs) {
		start = len(rs) - maxRunes
	}
	leading := start > 0
	trailing := start+maxRunes < len(rs)
	budget := maxRunes
	if leading {
		budget -= 3
	}
	if trailing {
		budget -= 3
	}
	if budget < 1 {
		budget = 1
	}
	if match < 0 {
		start = 0
	} else {
		start = center - budget/4
		if start < 0 {
			start = 0
		}
		if start+budget > len(rs) {
			start = len(rs) - budget
		}
	}
	leading = start > 0
	trailing = start+budget < len(rs)
	out := string(rs[start : start+budget])
	if leading {
		out = "..." + out
	}
	if trailing {
		out = out + "..."
	}
	outRunes := []rune(out)
	if len(outRunes) > maxRunes {
		out = string(outRunes[:maxRunes])
	}
	return out
}

func isFiniteVector(vec []float64, dims int) bool {
	if len(vec) != dims {
		return false
	}
	for _, v := range vec {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func cloneVector(vec []float64) []float64 {
	out := make([]float64, len(vec))
	copy(out, vec)
	return out
}
