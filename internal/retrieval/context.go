package retrieval

import (
	"context"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

const (
	defaultContextMaxTokens   = 1000
	defaultContextMaxSnippets = 10
)

// BuildContextPack runs Search and greedily selects cited snippets in search
// order until the token budget or snippet limit would be exceeded. A zero
// budget field uses a sensible default (1000 tokens, 10 snippets); negative
// values are invalid. Omitted counts every search hit not cited, and Truncated
// is true when Omitted > 0. Degraded search results and warnings are preserved
// on the pack.
func (s *Service) BuildContextPack(ctx context.Context, actor events.Actor, orgID, projectID string, req SearchRequest, budget ContextBudget) (ContextPack, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return ContextPack{}, err
	}
	if budget.MaxTokens < 0 {
		return ContextPack{}, apperr.Invalid("max_tokens must not be negative")
	}
	if budget.MaxSnippets < 0 {
		return ContextPack{}, apperr.Invalid("max_snippets must not be negative")
	}
	maxTokens := budget.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultContextMaxTokens
	}
	maxSnippets := budget.MaxSnippets
	if maxSnippets == 0 {
		maxSnippets = defaultContextMaxSnippets
	}

	result, err := s.Search(ctx, actor, orgID, projectID, req)
	if err != nil {
		return ContextPack{}, err
	}

	pack := ContextPack{
		Query:        req.Query,
		BudgetTokens: maxTokens,
		Citations:    make([]Citation, 0, len(result.Hits)),
		Degraded:     result.Degraded,
		Warnings:     append([]string(nil), result.Warnings...),
	}
	terms := sanitizeQueryTokens(req.Query)
	for _, hit := range result.Hits {
		if len(pack.Citations) >= maxSnippets {
			pack.OmittedBySnippetLimit = len(result.Hits) - len(pack.Citations)
			break
		}
		snippet := hit.Snippet
		if snippet == "" {
			snippet = buildSnippet(hit.Text, terms, maxSnippetRunes)
		}
		cost := estimateTokens(snippet)
		if pack.UsedTokens+cost > maxTokens {
			pack.OmittedByBudget = len(result.Hits) - len(pack.Citations)
			break
		}
		// Only the budgeted snippet is returned; Text is left empty to avoid
		// duplicating the full chunk in serialized context payloads.
		pack.Citations = append(pack.Citations, Citation{
			ChunkID:      hit.ChunkID,
			MemoryID:     hit.MemoryID,
			MemoryKey:    hit.MemoryKey,
			RevisionSeq:  hit.RevisionSeq,
			RevisionHash: hit.RevisionHash,
			ChunkIndex:   hit.ChunkIndex,
			Snippet:      snippet,
			Score:        hit.Score,
		})
		pack.UsedTokens += cost
	}
	pack.Omitted = len(result.Hits) - len(pack.Citations)
	pack.Truncated = pack.Omitted > 0
	return pack, nil
}
