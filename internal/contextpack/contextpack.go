// Package contextpack implements Corvo's deterministic, budgeted context bundle
// composer. It assembles a single bundle from three prioritized sources:
//
//  1. effective instructions (highest priority),
//  2. active lessons,
//  3. memory citations for an optional query (lowest priority).
//
// The package is a pure engine component: it has no database access and talks
// to its dependencies exclusively through the Retriever, InstructionLister,
// and LessonLister interfaces. Every omission caused by the token budget is
// counted, every skipped dependency is reported as a warning with Degraded set,
// and UsedTokens never exceeds BudgetTokens.
package contextpack

import (
	"context"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/retrieval"
)

const (
	// DefaultTotalTokens is the token budget applied when Budget.TotalTokens is
	// zero.
	DefaultTotalTokens = 1000
	// DefaultTokensPerSnippet scales the automatic snippet cap with the
	// remaining token budget when Budget.MaxMemorySnippets is zero.
	DefaultTokensPerSnippet = 50

	// tokenCharsApprox is the number of runes approximated per token.
	tokenCharsApprox = 4
	// minRetrievalLimit is the minimum search limit requested from the
	// retriever so that snippet capping happens inside the budgeted context
	// pack rather than truncating the candidate search too early.
	minRetrievalLimit = 20
	// retrievalMaxLimit mirrors the maximum search limit accepted by the
	// retrieval service (retrieval.maxLimit is unexported), preventing the
	// composer from issuing a search request retrieval would reject.
	retrievalMaxLimit = 50
)

// Retriever is the memory retrieval dependency used to build budgeted citation
// packs. It matches *retrieval.Service.BuildContextPack.
type Retriever interface {
	BuildContextPack(ctx context.Context, actor events.Actor, orgID, projectID string, req retrieval.SearchRequest, budget retrieval.ContextBudget) (retrieval.ContextPack, error)
}

// InstructionLister is the effective-instruction dependency. It matches
// *instructions.Service.ListEffective.
type InstructionLister interface {
	ListEffective(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]instructions.EffectiveInstruction, error)
}

// LessonLister is the active-lesson dependency. It matches
// *learning.Service.ListActiveLessons.
type LessonLister interface {
	ListActiveLessons(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]learning.Lesson, error)
}

// Budget configures the context bundle limits. Zero values select the package
// defaults (DefaultTotalTokens, DefaultMaxMemorySnippets); negative values are
// invalid.
type Budget struct {
	TotalTokens       int
	MaxMemorySnippets int
}

// Bundle is the composed context envelope. Instructions, Lessons, and
// Citations are always non-nil. Omitted counts report items excluded by the
// token budget, Truncated is true when anything was omitted or the retrieval
// pack reported truncation, and Degraded is true when the retrieval pack was
// degraded or a needed dependency was not configured.
type Bundle struct {
	Instructions        []instructions.EffectiveInstruction `json:"instructions"`
	Lessons             []learning.Lesson                   `json:"lessons"`
	Citations           []retrieval.Citation                `json:"citations"`
	UsedTokens          int                                 `json:"used_tokens"`
	BudgetTokens        int                                 `json:"budget_tokens"`
	OmittedInstructions int                                 `json:"omitted_instructions"`
	OmittedLessons      int                                 `json:"omitted_lessons"`
	OmittedCitations    int                                 `json:"omitted_citations"`
	// OmittedCitationsByBudget and OmittedCitationsBySnippetLimit split the
	// omitted citation count by the limiting factor.
	OmittedCitationsByBudget       int      `json:"omitted_citations_by_budget,omitempty"`
	OmittedCitationsBySnippetLimit int      `json:"omitted_citations_by_snippet_limit,omitempty"`
	Truncated                      bool     `json:"truncated"`
	Degraded                       bool     `json:"degraded"`
	Warnings                       []string `json:"warnings,omitempty"`
}

// Service composes budgeted context bundles from its injected dependencies.
// Any dependency may be nil; nil dependencies are skipped with a warning and
// Degraded set instead of panicking.
type Service struct {
	retriever    Retriever
	instructions InstructionLister
	lessons      LessonLister
}

// New returns a context pack Service backed by the supplied dependencies.
// Dependencies are optional and may be nil.
func New(retriever Retriever, instructionLister InstructionLister, lessonLister LessonLister) *Service {
	return &Service{
		retriever:    retriever,
		instructions: instructionLister,
		lessons:      lessonLister,
	}
}

// EstimateTokens deterministically approximates the token count of text at
// roughly 4 runes per token: (runeCount + 3) / 4, rounded up. Empty text
// estimates to 0. Runes, not bytes, are counted so multi-byte text is measured
// consistently.
func EstimateTokens(text string) int {
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return 0
	}
	return (n + tokenCharsApprox - 1) / tokenCharsApprox
}

// Build composes a context bundle for the requested scope and query.
//
// Validation: ctx, orgID, and projectID must be non-nil/nonblank; negative
// budget values return apperr.Invalid. workspaceID is optional. A blank query
// is valid and skips memory retrieval (useful for instructions/lessons-only
// bundles); it does not produce a warning or Degraded unless retrieval was
// otherwise required.
//
// Missing dependencies are handled without panicking: a nil instruction lister
// or lesson lister is skipped with a warning and Degraded set. A nil retriever
// is skipped with a warning and Degraded set only when the query is nonblank.
//
// Budgeting: instructions are loaded first in the priority order returned by
// ListEffective and cost EstimateTokens(Title)+EstimateTokens(Body) each.
// Lessons follow in the scope-specific order returned by ListActiveLessons and
// cost EstimateTokens(Title)+EstimateTokens(Rule)+EstimateTokens(Condition)
// each. Both categories are processed greedily in order: an item that does not
// fit the remaining token budget is counted as omitted and skipped, and later
// items are still considered so smaller lower-cost items can use the remaining
// budget. Included items preserve their original input order.
//
// Memory retrieval then runs with the remaining token budget and the configured
// snippet cap. Its citations are appended in retrieval order and its UsedTokens
// are added to the bundle. If the retriever reports a negative UsedTokens or
// more UsedTokens than the remaining budget, Build fails with an internal error
// rather than returning an over-budget bundle.
//
// The retrieval request uses Limit = min(50, max(20, MaxMemorySnippets*2)),
// which keeps the candidate search wide enough for the snippet cap while
// staying within retrieval's accepted limit range. Retrieval warnings are
// appended after composer warnings in order; retrieval Omitted is added to
// OmittedCitations and retrieval Truncated/Degraded are propagated. The bundle
// is Truncated when any omitted counter is positive or the retrieval pack is
// truncated.
//
// Errors from dependencies (including context cancellation) are returned as-is
// with a zero Bundle and no partial result.
func (s *Service) Build(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID, query string, budget Budget) (Bundle, error) {
	if ctx == nil {
		return Bundle{}, apperr.Invalid("contextpack: context is required")
	}
	if strings.TrimSpace(orgID) == "" {
		return Bundle{}, apperr.Invalid("contextpack: org_id is required")
	}
	if strings.TrimSpace(projectID) == "" {
		return Bundle{}, apperr.Invalid("contextpack: project_id is required")
	}
	if budget.TotalTokens < 0 {
		return Bundle{}, apperr.Invalid("contextpack: total_tokens must not be negative")
	}
	if budget.MaxMemorySnippets < 0 {
		return Bundle{}, apperr.Invalid("contextpack: max_memory_snippets must not be negative")
	}
	if s == nil {
		return Bundle{}, apperr.Internal("contextpack: service is not configured")
	}

	totalTokens := budget.TotalTokens
	if totalTokens == 0 {
		totalTokens = DefaultTotalTokens
	}
	maxSnippets := budget.MaxMemorySnippets

	bundle := Bundle{
		Instructions: make([]instructions.EffectiveInstruction, 0),
		Lessons:      make([]learning.Lesson, 0),
		Citations:    make([]retrieval.Citation, 0),
		BudgetTokens: totalTokens,
	}

	if err := ctx.Err(); err != nil {
		return Bundle{}, err
	}

	// Instructions and lessons are independent reads: fetch them concurrently,
	// cancel sibling work on the first error, and still apply the deterministic
	// instruction-then-lesson budget precedence below. Memory retrieval stays
	// dependent on the remaining budget after both are accounted for.
	var (
		instrItems  []instructions.EffectiveInstruction
		lessonItems []learning.Lesson
		instrErr    error
		lessonErr   error
	)
	instrMissing := s.instructions == nil
	lessonMissing := s.lessons == nil
	if !instrMissing || !lessonMissing {
		childCtx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		if !instrMissing {
			wg.Add(1)
			go func() {
				defer wg.Done()
				instrItems, instrErr = s.instructions.ListEffective(childCtx, actor, orgID, workspaceID, projectID)
				if instrErr != nil {
					cancel()
				}
			}()
		}
		if !lessonMissing {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lessonItems, lessonErr = s.lessons.ListActiveLessons(childCtx, actor, orgID, workspaceID, projectID)
				if lessonErr != nil {
					cancel()
				}
			}()
		}
		wg.Wait()
		cancel()
		if err := ctx.Err(); err != nil {
			return Bundle{}, err
		}
		if instrErr != nil {
			if errors.Is(instrErr, context.Canceled) && lessonErr != nil && !errors.Is(lessonErr, context.Canceled) {
				return Bundle{}, lessonErr
			}
			return Bundle{}, instrErr
		}
		if lessonErr != nil {
			return Bundle{}, lessonErr
		}
	}

	// 1. Instructions.
	if instrMissing {
		bundle.Warnings = append(bundle.Warnings, "contextpack: instructions dependency is not configured; instruction listing skipped")
		bundle.Degraded = true
	} else {
		for _, item := range instrItems {
			cost := EstimateTokens(item.Instruction.Title) + EstimateTokens(item.Instruction.Body)
			if cost > totalTokens-bundle.UsedTokens {
				bundle.OmittedInstructions++
				continue
			}
			bundle.Instructions = append(bundle.Instructions, item)
			bundle.UsedTokens += cost
		}
	}

	// 2. Lessons.
	if err := ctx.Err(); err != nil {
		return Bundle{}, err
	}
	if lessonMissing {
		bundle.Warnings = append(bundle.Warnings, "contextpack: lessons dependency is not configured; lesson listing skipped")
		bundle.Degraded = true
	} else {
		for _, item := range lessonItems {
			cost := EstimateTokens(item.Title) + EstimateTokens(item.Rule) + EstimateTokens(item.Condition)
			if cost > totalTokens-bundle.UsedTokens {
				bundle.OmittedLessons++
				continue
			}
			bundle.Lessons = append(bundle.Lessons, item)
			bundle.UsedTokens += cost
		}
	}

	// 3. Memory citations.
	if err := ctx.Err(); err != nil {
		return Bundle{}, err
	}
	if strings.TrimSpace(query) == "" {
		bundle.Truncated = bundle.OmittedInstructions > 0 ||
			bundle.OmittedLessons > 0 ||
			bundle.OmittedCitations > 0
		return bundle, nil
	}
	if s.retriever == nil {
		bundle.Warnings = append(bundle.Warnings, "contextpack: retriever dependency is not configured; memory retrieval skipped")
		bundle.Degraded = true
		return bundle, nil
	}

	remaining := totalTokens - bundle.UsedTokens
	if remaining <= 0 {
		bundle.Warnings = append(bundle.Warnings, "contextpack: no token budget remaining for memory retrieval; memory retrieval skipped")
		bundle.Truncated = true
		return bundle, nil
	}
	if maxSnippets == 0 {
		maxSnippets = remaining / DefaultTokensPerSnippet
		if maxSnippets < 1 {
			maxSnippets = 1
		}
		if maxSnippets > retrievalMaxLimit {
			maxSnippets = retrievalMaxLimit
		}
	}
	limit := max(minRetrievalLimit, maxSnippets*2)
	if limit > retrievalMaxLimit {
		limit = retrievalMaxLimit
	}
	req := retrieval.SearchRequest{
		OrgID:       orgID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Query:       query,
		Limit:       limit,
	}
	pack, err := s.retriever.BuildContextPack(ctx, actor, orgID, projectID, req, retrieval.ContextBudget{
		MaxTokens:   remaining,
		MaxSnippets: maxSnippets,
	})
	if err != nil {
		return Bundle{}, err
	}
	if pack.UsedTokens < 0 || pack.UsedTokens > remaining {
		return Bundle{}, apperr.Internal("retrieval exceeded context budget")
	}

	bundle.Citations = append(bundle.Citations, pack.Citations...)
	bundle.UsedTokens += pack.UsedTokens
	bundle.OmittedCitations += pack.Omitted
	bundle.OmittedCitationsByBudget += pack.OmittedByBudget
	bundle.OmittedCitationsBySnippetLimit += pack.OmittedBySnippetLimit
	bundle.Warnings = append(bundle.Warnings, pack.Warnings...)
	bundle.Degraded = bundle.Degraded || pack.Degraded
	bundle.Truncated = bundle.OmittedInstructions > 0 ||
		bundle.OmittedLessons > 0 ||
		bundle.OmittedCitations > 0 ||
		pack.Truncated
	return bundle, nil
}
