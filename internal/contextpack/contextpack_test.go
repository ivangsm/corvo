package contextpack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/retrieval"
)

// Compile-time checks that the production services satisfy the composer
// dependency contracts.
var (
	_ Retriever         = (*retrieval.Service)(nil)
	_ InstructionLister = (*instructions.Service)(nil)
	_ LessonLister      = (*learning.Service)(nil)
)

type stubInstructions struct {
	items     []instructions.EffectiveInstruction
	err       error
	called    bool
	actor     events.Actor
	orgID     string
	workspace string
	projectID string
}

func (s *stubInstructions) ListEffective(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]instructions.EffectiveInstruction, error) {
	s.called = true
	s.actor = actor
	s.orgID = orgID
	s.workspace = workspaceID
	s.projectID = projectID
	if s.err != nil {
		return nil, s.err
	}
	return s.items, nil
}

type stubLessons struct {
	items     []learning.Lesson
	err       error
	called    bool
	actor     events.Actor
	orgID     string
	workspace string
	projectID string
}

func (s *stubLessons) ListActiveLessons(ctx context.Context, actor events.Actor, orgID, workspaceID, projectID string) ([]learning.Lesson, error) {
	s.called = true
	s.actor = actor
	s.orgID = orgID
	s.workspace = workspaceID
	s.projectID = projectID
	if s.err != nil {
		return nil, s.err
	}
	return s.items, nil
}

type stubRetriever struct {
	pack      retrieval.ContextPack
	err       error
	called    bool
	actor     events.Actor
	orgID     string
	projectID string
	req       retrieval.SearchRequest
	budget    retrieval.ContextBudget
}

func (s *stubRetriever) BuildContextPack(ctx context.Context, actor events.Actor, orgID, projectID string, req retrieval.SearchRequest, budget retrieval.ContextBudget) (retrieval.ContextPack, error) {
	s.called = true
	s.actor = actor
	s.orgID = orgID
	s.projectID = projectID
	s.req = req
	s.budget = budget
	if s.err != nil {
		return retrieval.ContextPack{}, s.err
	}
	return s.pack, nil
}

func effItem(id, title, body string, rank int) instructions.EffectiveInstruction {
	return instructions.EffectiveInstruction{
		Instruction: instructions.Instruction{
			ID:       id,
			Title:    title,
			Body:     body,
			Priority: instructions.PriorityNormal,
		},
		PrecedenceRank: rank,
		Reason:         "test",
	}
}

func lessItem(id, title, rule, condition string) learning.Lesson {
	return learning.Lesson{
		ID:        id,
		Title:     title,
		Rule:      rule,
		Condition: condition,
	}
}

func citationItem(id, snippet string) retrieval.Citation {
	return retrieval.Citation{
		ChunkID:      "chunk_" + id,
		MemoryID:     "mem_" + id,
		MemoryKey:    "key/" + id,
		RevisionSeq:  1,
		RevisionHash: "hash_" + id,
		ChunkIndex:   0,
		Text:         "text " + id,
		Snippet:      snippet,
		Score:        0.9,
	}
}

func instructionCost(item instructions.EffectiveInstruction) int {
	return EstimateTokens(item.Instruction.Title) + EstimateTokens(item.Instruction.Body)
}

func lessonCost(item learning.Lesson) int {
	return EstimateTokens(item.Title) + EstimateTokens(item.Rule) + EstimateTokens(item.Condition)
}

func ids[T any](items []T, id func(T) string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, id(item))
	}
	return out
}

func TestEstimateTokensDeterministic(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"", 0},
		{"a", 1},
		{"abcd", 1},
		{"abcde", 2},
		{"abcdefgh", 2},
		{"abcdefghi", 3},
		{"你好世界", 1},  // 4 runes, not 12 bytes
		{"你好世界啊", 2}, // 5 runes
		{strings.Repeat("x", 100), 25},
	}
	for _, tc := range cases {
		got := EstimateTokens(tc.text)
		if got != tc.want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", tc.text, got, tc.want)
		}
		if again := EstimateTokens(tc.text); again != got {
			t.Errorf("EstimateTokens(%q) not deterministic: %d then %d", tc.text, got, again)
		}
	}
}

func TestBuildFullBundleOrderBudgetAndRequest(t *testing.T) {
	actor := events.Actor{PrincipalID: "agent_1", OrgID: "org_1", Kind: "agent", Role: "member"}
	instr := []instructions.EffectiveInstruction{
		effItem("instr_1", "Title One", strings.Repeat("a", 40), 1),
		effItem("instr_2", "Title Two", strings.Repeat("b", 10), 2),
	}
	lessons := []learning.Lesson{
		lessItem("lesson_1", "Lesson One", strings.Repeat("c", 20), "always"),
		lessItem("lesson_2", "Lesson Two", strings.Repeat("d", 8), "when testing"),
	}
	cits := []retrieval.Citation{
		citationItem("cit_1", "snippet one"),
		citationItem("cit_2", "snippet two"),
	}
	packUsed := EstimateTokens(cits[0].Snippet) + EstimateTokens(cits[1].Snippet)
	pack := retrieval.ContextPack{
		Query:        "how to test",
		BudgetTokens: 500,
		UsedTokens:   packUsed,
		Truncated:    false,
		Omitted:      0,
		Citations:    cits,
	}

	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: lessons}
	retStub := &stubRetriever{pack: pack}

	instrTokens := instructionCost(instr[0]) + instructionCost(instr[1])
	lessonTokens := lessonCost(lessons[0]) + lessonCost(lessons[1])
	total := instrTokens + lessonTokens + packUsed + 5
	s := New(retStub, instrStub, lessonStub)

	bundle, err := s.Build(context.Background(), actor, "org_1", "ws_1", "proj_1", "how to test", Budget{
		TotalTokens:       total,
		MaxMemorySnippets: 4,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if !instrStub.called || !lessonStub.called || !retStub.called {
		t.Fatalf("dependencies not all called: instr=%v lessons=%v retriever=%v", instrStub.called, lessonStub.called, retStub.called)
	}
	if !reflect.DeepEqual(instrStub.actor, actor) || instrStub.orgID != "org_1" || instrStub.workspace != "ws_1" || instrStub.projectID != "proj_1" {
		t.Fatalf("ListEffective args mismatch: %+v", instrStub)
	}
	if !reflect.DeepEqual(lessonStub.actor, actor) || lessonStub.orgID != "org_1" || lessonStub.workspace != "ws_1" || lessonStub.projectID != "proj_1" {
		t.Fatalf("ListActiveLessons args mismatch: %+v", lessonStub)
	}

	wantLimit := 20 // min(50, max(20, 4*2))
	wantReq := retrieval.SearchRequest{
		OrgID:       "org_1",
		WorkspaceID: "ws_1",
		ProjectID:   "proj_1",
		Query:       "how to test",
		Limit:       wantLimit,
	}
	if !reflect.DeepEqual(retStub.actor, actor) || retStub.orgID != "org_1" || retStub.projectID != "proj_1" || !reflect.DeepEqual(retStub.req, wantReq) {
		t.Fatalf("retriever args mismatch: actor=%+v org=%q project=%q req=%+v", retStub.actor, retStub.orgID, retStub.projectID, retStub.req)
	}
	wantRetBudget := retrieval.ContextBudget{MaxTokens: total - instrTokens - lessonTokens, MaxSnippets: 4}
	if retStub.budget != wantRetBudget {
		t.Fatalf("retriever budget = %+v, want %+v", retStub.budget, wantRetBudget)
	}

	if got := ids(bundle.Instructions, func(i instructions.EffectiveInstruction) string { return i.Instruction.ID }); !reflect.DeepEqual(got, []string{"instr_1", "instr_2"}) {
		t.Fatalf("instruction order = %v", got)
	}
	if got := ids(bundle.Lessons, func(l learning.Lesson) string { return l.ID }); !reflect.DeepEqual(got, []string{"lesson_1", "lesson_2"}) {
		t.Fatalf("lesson order = %v", got)
	}
	if got := ids(bundle.Citations, func(c retrieval.Citation) string { return c.ChunkID }); !reflect.DeepEqual(got, []string{"chunk_cit_1", "chunk_cit_2"}) {
		t.Fatalf("citation order = %v", got)
	}
	wantUsed := instrTokens + lessonTokens + packUsed
	if bundle.UsedTokens != wantUsed || bundle.BudgetTokens != total || bundle.UsedTokens > bundle.BudgetTokens {
		t.Fatalf("bundle tokens = used %d budget %d, want used %d budget %d", bundle.UsedTokens, bundle.BudgetTokens, wantUsed, total)
	}
	if bundle.OmittedInstructions != 0 || bundle.OmittedLessons != 0 || bundle.OmittedCitations != 0 {
		t.Fatalf("unexpected omissions: %+v", bundle)
	}
	if bundle.Truncated || bundle.Degraded || bundle.Warnings != nil {
		t.Fatalf("unexpected flags: %+v", bundle)
	}
}

func TestBuildPrioritizesInstructionsThenLessonsThenCitations(t *testing.T) {
	bigBody := strings.Repeat("z", 400) // 100 tokens
	instr := []instructions.EffectiveInstruction{
		effItem("instr_1", "I1", "short body", 1),
		effItem("instr_2", "I2", bigBody, 2),
	}
	lessons := []learning.Lesson{
		lessItem("lesson_1", "L1", "rule", "cond"),
		lessItem("lesson_2", "L2", bigBody, bigBody),
	}
	cits := []retrieval.Citation{
		citationItem("cit_1", "one"),
		citationItem("cit_2", "two"),
	}
	retUsed := 4
	pack := retrieval.ContextPack{
		Query:        "q",
		BudgetTokens: retUsed,
		UsedTokens:   retUsed,
		Truncated:    true,
		Omitted:      2,
		Citations:    cits,
		Degraded:     true,
		Warnings:     []string{"retrieval warning 1", "retrieval warning 2"},
	}

	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: lessons}
	retStub := &stubRetriever{pack: pack}

	total := instructionCost(instr[0]) + lessonCost(lessons[0]) + retUsed
	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: total})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if got := ids(bundle.Instructions, func(i instructions.EffectiveInstruction) string { return i.Instruction.ID }); !reflect.DeepEqual(got, []string{"instr_1"}) {
		t.Fatalf("instructions = %v, want [instr_1]", got)
	}
	if got := ids(bundle.Lessons, func(l learning.Lesson) string { return l.ID }); !reflect.DeepEqual(got, []string{"lesson_1"}) {
		t.Fatalf("lessons = %v, want [lesson_1]", got)
	}
	if len(bundle.Citations) != 2 {
		t.Fatalf("citations = %d, want 2", len(bundle.Citations))
	}
	wantDefaultSnippets := retUsed / DefaultTokensPerSnippet
	if wantDefaultSnippets < 1 {
		wantDefaultSnippets = 1
	}
	if retStub.budget.MaxTokens != retUsed || retStub.budget.MaxSnippets != wantDefaultSnippets {
		t.Fatalf("retriever budget = %+v, want MaxTokens %d MaxSnippets %d", retStub.budget, retUsed, wantDefaultSnippets)
	}
	if bundle.UsedTokens != total || bundle.BudgetTokens != total {
		t.Fatalf("tokens used=%d budget=%d, want %d", bundle.UsedTokens, bundle.BudgetTokens, total)
	}
	if bundle.OmittedInstructions != 1 || bundle.OmittedLessons != 1 || bundle.OmittedCitations != 2 {
		t.Fatalf("omissions = instr %d lessons %d citations %d", bundle.OmittedInstructions, bundle.OmittedLessons, bundle.OmittedCitations)
	}
	if !bundle.Truncated || !bundle.Degraded {
		t.Fatalf("expected truncated and degraded: %+v", bundle)
	}
	if !reflect.DeepEqual(bundle.Warnings, pack.Warnings) {
		t.Fatalf("warnings = %v, want %v", bundle.Warnings, pack.Warnings)
	}
}

func TestBuildSkipsOversizedItemsAndIncludesLaterSmallerOnes(t *testing.T) {
	huge := strings.Repeat("h", 4000) // 1000 tokens, larger than the whole budget
	instr := []instructions.EffectiveInstruction{
		effItem("instr_huge", "Huge", huge, 1),
		effItem("instr_small", "Small", "tiny", 2),
	}
	lessons := []learning.Lesson{
		lessItem("lesson_huge", "Huge", huge, huge),
		lessItem("lesson_small", "Small", "rule", "cond"),
	}
	cit := citationItem("cit_1", "snippet")
	retUsed := 2
	pack := retrieval.ContextPack{UsedTokens: retUsed, Citations: []retrieval.Citation{cit}}

	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: lessons}
	retStub := &stubRetriever{pack: pack}
	total := instructionCost(instr[1]) + lessonCost(lessons[1]) + retUsed

	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: total})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := ids(bundle.Instructions, func(i instructions.EffectiveInstruction) string { return i.Instruction.ID }); !reflect.DeepEqual(got, []string{"instr_small"}) {
		t.Fatalf("instructions = %v, want [instr_small]", got)
	}
	if got := ids(bundle.Lessons, func(l learning.Lesson) string { return l.ID }); !reflect.DeepEqual(got, []string{"lesson_small"}) {
		t.Fatalf("lessons = %v, want [lesson_small]", got)
	}
	if len(bundle.Citations) != 1 {
		t.Fatalf("citations = %d, want 1", len(bundle.Citations))
	}
	if bundle.OmittedInstructions != 1 || bundle.OmittedLessons != 1 || bundle.OmittedCitations != 0 {
		t.Fatalf("omissions = instr %d lessons %d citations %d", bundle.OmittedInstructions, bundle.OmittedLessons, bundle.OmittedCitations)
	}
	if bundle.UsedTokens != total || bundle.UsedTokens > bundle.BudgetTokens {
		t.Fatalf("tokens used=%d budget=%d, want %d", bundle.UsedTokens, bundle.BudgetTokens, total)
	}
	if !bundle.Truncated {
		t.Fatalf("expected truncated=true")
	}
}

func TestBuildExactFitIsIncluded(t *testing.T) {
	instr := []instructions.EffectiveInstruction{
		effItem("instr_1", "I1", strings.Repeat("a", 40), 1),
		effItem("instr_2", "I2", "will not fit", 2),
	}
	cost := instructionCost(instr[0])
	instrStub := &stubInstructions{items: instr}
	retStub := &stubRetriever{pack: retrieval.ContextPack{UsedTokens: 0}}
	bundle, err := New(retStub, instrStub, nil).Build(context.Background(), events.Actor{}, "org", "", "proj", "", Budget{TotalTokens: cost})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(bundle.Instructions) != 1 || bundle.OmittedInstructions != 1 {
		t.Fatalf("instructions=%d omitted=%d", len(bundle.Instructions), bundle.OmittedInstructions)
	}
	if bundle.UsedTokens != cost || bundle.UsedTokens > bundle.BudgetTokens {
		t.Fatalf("used=%d budget=%d", bundle.UsedTokens, bundle.BudgetTokens)
	}
	if retStub.called {
		t.Fatalf("retriever must not be called for blank query")
	}
	// Nil lessons dependency still degrades the response.
	if !bundle.Degraded || len(bundle.Warnings) != 1 || !strings.Contains(bundle.Warnings[0], "lessons") {
		t.Fatalf("nil lessons should warn and degrade: %+v", bundle)
	}
}

func TestBuildZeroRemainingBudgetSkipsRetriever(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "I1", strings.Repeat("a", 40), 1)}
	cost := instructionCost(instr[0])
	instrStub := &stubInstructions{items: instr}
	retStub := &stubRetriever{pack: retrieval.ContextPack{UsedTokens: 0, Citations: []retrieval.Citation{}}}
	lessonStub := &stubLessons{items: []learning.Lesson{}}

	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: cost})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if retStub.called {
		t.Fatalf("retriever must not be called when remaining budget is zero")
	}
	if bundle.UsedTokens != cost || bundle.BudgetTokens != cost || bundle.UsedTokens > bundle.BudgetTokens {
		t.Fatalf("unexpected bundle tokens: %+v", bundle)
	}
	if !bundle.Truncated || len(bundle.Warnings) == 0 {
		t.Fatalf("zero remaining budget should truncate with warning: %+v", bundle)
	}
	if bundle.Citations == nil || len(bundle.Citations) != 0 {
		t.Fatalf("zero remaining budget citations = %#v, want empty non-nil", bundle.Citations)
	}
}

func TestBuildBlankQueryTruncatedOnOmissions(t *testing.T) {
	instr := []instructions.EffectiveInstruction{
		effItem("instr_1", "I1", strings.Repeat("a", 40), 1),
		effItem("instr_2", "I2", "will not fit", 2),
	}
	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: []learning.Lesson{}}
	retStub := &stubRetriever{err: errors.New("must not be called")}
	cost := instructionCost(instr[0])

	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "", Budget{TotalTokens: cost})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if retStub.called {
		t.Fatalf("retriever called for blank query")
	}
	if bundle.OmittedInstructions != 1 || !bundle.Truncated {
		t.Fatalf("blank query omitted=%d truncated=%v, want omitted=1 truncated=true", bundle.OmittedInstructions, bundle.Truncated)
	}
	if bundle.UsedTokens > bundle.BudgetTokens {
		t.Fatalf("used=%d exceeds budget=%d", bundle.UsedTokens, bundle.BudgetTokens)
	}
}

func TestBuildDefaults(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "Title", strings.Repeat("a", 16), 1)}
	lessons := []learning.Lesson{lessItem("lesson_1", "Title", "Rule", "Cond")}
	pack := retrieval.ContextPack{
		UsedTokens: 7,
		Citations:  []retrieval.Citation{citationItem("c1", "snippet")},
	}
	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: lessons}
	retStub := &stubRetriever{pack: pack}

	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "ws", "proj", "query", Budget{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if bundle.BudgetTokens != DefaultTotalTokens {
		t.Fatalf("BudgetTokens = %d, want %d", bundle.BudgetTokens, DefaultTotalTokens)
	}
	wantRemaining := DefaultTotalTokens - instructionCost(instr[0]) - lessonCost(lessons[0])
	if retStub.budget.MaxTokens != wantRemaining {
		t.Fatalf("retriever MaxTokens = %d, want %d", retStub.budget.MaxTokens, wantRemaining)
	}
	wantCap := wantRemaining / DefaultTokensPerSnippet
	if wantCap < 1 {
		wantCap = 1
	}
	if retStub.budget.MaxSnippets != wantCap {
		t.Fatalf("retriever MaxSnippets = %d, want %d", retStub.budget.MaxSnippets, wantCap)
	}
	wantLimit := max(20, wantCap*2)
	if wantLimit > 50 {
		wantLimit = 50
	}
	if retStub.req.Limit != wantLimit {
		t.Fatalf("retriever Limit = %d, want %d", retStub.req.Limit, wantLimit)
	}
	if bundle.UsedTokens != instructionCost(instr[0])+lessonCost(lessons[0])+7 {
		t.Fatalf("UsedTokens = %d", bundle.UsedTokens)
	}
}

func TestBuildInputValidation(t *testing.T) {
	valid := []struct {
		name string
		call func() (Bundle, error)
	}{
		{"nil context", func() (Bundle, error) {
			return New(&stubRetriever{}, &stubInstructions{}, &stubLessons{}).Build(nil, events.Actor{}, "org", "", "proj", "q", Budget{})
		}},
		{"blank org", func() (Bundle, error) {
			return New(&stubRetriever{}, &stubInstructions{}, &stubLessons{}).Build(context.Background(), events.Actor{}, "   ", "", "proj", "q", Budget{})
		}},
		{"empty org", func() (Bundle, error) {
			return New(&stubRetriever{}, &stubInstructions{}, &stubLessons{}).Build(context.Background(), events.Actor{}, "", "", "proj", "q", Budget{})
		}},
		{"blank project", func() (Bundle, error) {
			return New(&stubRetriever{}, &stubInstructions{}, &stubLessons{}).Build(context.Background(), events.Actor{}, "org", "", "  ", "q", Budget{})
		}},
		{"negative total tokens", func() (Bundle, error) {
			return New(&stubRetriever{}, &stubInstructions{}, &stubLessons{}).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: -1})
		}},
		{"negative max snippets", func() (Bundle, error) {
			return New(&stubRetriever{}, &stubInstructions{}, &stubLessons{}).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{MaxMemorySnippets: -1})
		}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			bundle, err := tc.call()
			if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
				t.Fatalf("err = %v, want invalid_argument", err)
			}
			if !reflect.DeepEqual(bundle, Bundle{}) {
				t.Fatalf("bundle = %+v, want zero Bundle", bundle)
			}
		})
	}
}

func TestBuildValidationDoesNotCallDependencies(t *testing.T) {
	instrStub := &stubInstructions{}
	lessonStub := &stubLessons{}
	retStub := &stubRetriever{err: errors.New("must not be called")}
	s := New(retStub, instrStub, lessonStub)

	for _, tc := range []struct {
		name   string
		org    string
		proj   string
		budget Budget
	}{
		{"org", "", "proj", Budget{}},
		{"project", "org", "", Budget{}},
		{"tokens", "org", "proj", Budget{TotalTokens: -5}},
		{"snippets", "org", "proj", Budget{MaxMemorySnippets: -5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instrStub.called, lessonStub.called, retStub.called = false, false, false
			_, err := s.Build(context.Background(), events.Actor{}, tc.org, "", tc.proj, "q", tc.budget)
			if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
				t.Fatalf("err = %v, want invalid_argument", err)
			}
			if instrStub.called || lessonStub.called || retStub.called {
				t.Fatalf("dependencies called on invalid input: instr=%v lessons=%v retriever=%v", instrStub.called, lessonStub.called, retStub.called)
			}
		})
	}
}

func TestBuildBlankQuerySkipsRetriever(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "Title", "Body", 1)}
	lessons := []learning.Lesson{lessItem("lesson_1", "Title", "Rule", "Condition")}
	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: lessons}
	retStub := &stubRetriever{err: errors.New("retriever must not be called")}

	for _, query := range []string{"", "   ", "\t\n"} {
		retStub.called = false
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "ws", "proj", query, Budget{TotalTokens: 100})
		if err != nil {
			t.Fatalf("Build(%q): %v", query, err)
		}
		if retStub.called {
			t.Fatalf("retriever called for blank query %q", query)
		}
		if len(bundle.Instructions) != 1 || len(bundle.Lessons) != 1 || len(bundle.Citations) != 0 {
			t.Fatalf("unexpected bundle for blank query: %+v", bundle)
		}
		if bundle.Citations == nil {
			t.Fatalf("Citations must be non-nil")
		}
		if bundle.OmittedCitations != 0 || bundle.Truncated || bundle.Degraded || bundle.Warnings != nil {
			t.Fatalf("unexpected flags for blank query: %+v", bundle)
		}
	}
}

func TestBuildNilDependenciesWarnAndDegrade(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "Title", "Body", 1)}
	lessons := []learning.Lesson{lessItem("lesson_1", "Title", "Rule", "Condition")}

	t.Run("nil retriever with query", func(t *testing.T) {
		instrStub := &stubInstructions{items: instr}
		lessonStub := &stubLessons{items: lessons}
		bundle, err := New(nil, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: 100})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if len(bundle.Instructions) != 1 || len(bundle.Lessons) != 1 || bundle.Citations == nil || len(bundle.Citations) != 0 {
			t.Fatalf("unexpected bundled content: %+v", bundle)
		}
		if !bundle.Degraded || len(bundle.Warnings) != 1 || !strings.Contains(bundle.Warnings[0], "retriever") {
			t.Fatalf("expected retriever warning and degraded: %+v", bundle)
		}
		if bundle.Truncated || bundle.OmittedCitations != 0 {
			t.Fatalf("nil dependency must not be counted as truncation: %+v", bundle)
		}
	})

	t.Run("nil retriever with blank query", func(t *testing.T) {
		instrStub := &stubInstructions{items: instr}
		lessonStub := &stubLessons{items: lessons}
		bundle, err := New(nil, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "", Budget{TotalTokens: 100})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if bundle.Degraded || bundle.Warnings != nil {
			t.Fatalf("nil retriever with blank query should not degrade: %+v", bundle)
		}
		if len(bundle.Instructions) != 1 || len(bundle.Lessons) != 1 {
			t.Fatalf("unexpected content: %+v", bundle)
		}
	})

	t.Run("all nil", func(t *testing.T) {
		bundle, err := New(nil, nil, nil).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: 100})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if bundle.Instructions == nil || bundle.Lessons == nil || bundle.Citations == nil {
			t.Fatalf("slices must be non-nil: %+v", bundle)
		}
		if len(bundle.Instructions) != 0 || len(bundle.Lessons) != 0 || len(bundle.Citations) != 0 {
			t.Fatalf("expected empty content: %+v", bundle)
		}
		if !bundle.Degraded || bundle.Truncated || bundle.UsedTokens != 0 || bundle.BudgetTokens != 100 {
			t.Fatalf("unexpected bundle state: %+v", bundle)
		}
		if len(bundle.Warnings) != 3 {
			t.Fatalf("warnings = %v, want 3", bundle.Warnings)
		}
		if !strings.Contains(bundle.Warnings[0], "instructions") ||
			!strings.Contains(bundle.Warnings[1], "lessons") ||
			!strings.Contains(bundle.Warnings[2], "retriever") {
			t.Fatalf("unexpected warning order/content: %v", bundle.Warnings)
		}
	})

	t.Run("nil instructions and lessons", func(t *testing.T) {
		retStub := &stubRetriever{pack: retrieval.ContextPack{
			UsedTokens: 2,
			Citations:  []retrieval.Citation{citationItem("c1", "x")},
			Degraded:   true,
			Warnings:   []string{"retrieval degraded"},
		}}
		bundle, err := New(retStub, nil, nil).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: 100})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if !bundle.Degraded || bundle.Truncated {
			t.Fatalf("flags mismatch: %+v", bundle)
		}
		wantWarnings := []string{
			"contextpack: instructions dependency is not configured; instruction listing skipped",
			"contextpack: lessons dependency is not configured; lesson listing skipped",
			"retrieval degraded",
		}
		if !reflect.DeepEqual(bundle.Warnings, wantWarnings) {
			t.Fatalf("warnings = %v, want %v", bundle.Warnings, wantWarnings)
		}
		if len(bundle.Citations) != 1 || bundle.UsedTokens != 2 {
			t.Fatalf("unexpected content: %+v", bundle)
		}
	})
}

func TestBuildRetrieverReceivesRemainingBudgetAndLimit(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "Title", strings.Repeat("a", 40), 1)}
	lesson := lessItem("lesson_1", "Title", "Rule", "Condition")
	instrTokens := instructionCost(instr[0])
	lessonTokens := lessonCost(lesson)
	const remaining = 120
	total := instrTokens + lessonTokens + remaining

	cases := []struct {
		maxSnippets int
		wantLimit   int
		wantCap     int
	}{
		{0, 20, 2},
		{1, 20, 1},
		{5, 20, 5},
		{10, 20, 10},
		{11, 22, 11},
		{25, 50, 25},
		{40, 50, 40},
	}
	for _, tc := range cases {
		instrStub := &stubInstructions{items: instr}
		lessonStub := &stubLessons{items: []learning.Lesson{lesson}}
		retStub := &stubRetriever{pack: retrieval.ContextPack{UsedTokens: 0}}
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "ws", "proj", "query", Budget{
			TotalTokens:       total,
			MaxMemorySnippets: tc.maxSnippets,
		})
		if err != nil {
			t.Fatalf("maxSnippets=%d: %v", tc.maxSnippets, err)
		}
		if !retStub.called {
			t.Fatalf("maxSnippets=%d: retriever not called", tc.maxSnippets)
		}
		if retStub.budget.MaxTokens != remaining {
			t.Errorf("maxSnippets=%d: MaxTokens = %d, want %d", tc.maxSnippets, retStub.budget.MaxTokens, remaining)
		}
		if retStub.budget.MaxSnippets != tc.wantCap {
			t.Errorf("maxSnippets=%d: MaxSnippets = %d, want %d", tc.maxSnippets, retStub.budget.MaxSnippets, tc.wantCap)
		}
		if retStub.req.Limit != tc.wantLimit {
			t.Errorf("maxSnippets=%d: Limit = %d, want %d", tc.maxSnippets, retStub.req.Limit, tc.wantLimit)
		}
		if retStub.req.OrgID != "org" || retStub.req.WorkspaceID != "ws" || retStub.req.ProjectID != "proj" || retStub.req.Query != "query" {
			t.Errorf("maxSnippets=%d: unexpected request %+v", tc.maxSnippets, retStub.req)
		}
		if bundle.UsedTokens != instrTokens+lessonTokens || bundle.BudgetTokens != total {
			t.Errorf("maxSnippets=%d: unexpected bundle tokens %+v", tc.maxSnippets, bundle)
		}
	}
}

func TestBuildRejectsRetrieverOverBudget(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "Title", strings.Repeat("a", 40), 1)}
	instrTokens := instructionCost(instr[0])
	const total = 100
	remaining := total - instrTokens

	for _, used := range []int{remaining + 1, remaining + 50, -1} {
		t.Run(fmt.Sprintf("used_%d", used), func(t *testing.T) {
			instrStub := &stubInstructions{items: instr}
			lessonStub := &stubLessons{}
			retStub := &stubRetriever{pack: retrieval.ContextPack{
				UsedTokens: used,
				Citations:  []retrieval.Citation{citationItem("c1", "x")},
			}}
			bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: total})
			if !apperr.IsCode(err, apperr.CodeInternal) {
				t.Fatalf("used=%d: err = %v, want internal", used, err)
			}
			ae, ok := apperr.As(err)
			if !ok || ae.Message != "retrieval exceeded context budget" {
				t.Fatalf("used=%d: unexpected error %v", used, err)
			}
			if !reflect.DeepEqual(bundle, Bundle{}) {
				t.Fatalf("used=%d: bundle = %+v, want zero Bundle", used, bundle)
			}
		})
	}
}

func TestBuildErrorPropagation(t *testing.T) {
	sentinel := errors.New("sentinel failure")

	t.Run("instructions error", func(t *testing.T) {
		instrStub := &stubInstructions{err: sentinel}
		lessonStub := &stubLessons{}
		retStub := &stubRetriever{}
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want sentinel", err)
		}
		if !reflect.DeepEqual(bundle, Bundle{}) {
			t.Fatalf("bundle = %+v, want zero", bundle)
		}
		if retStub.called {
			t.Fatalf("retriever called after instruction error")
		}
	})

	t.Run("lessons error", func(t *testing.T) {
		instrStub := &stubInstructions{}
		lessonStub := &stubLessons{err: sentinel}
		retStub := &stubRetriever{}
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want sentinel", err)
		}
		if !reflect.DeepEqual(bundle, Bundle{}) {
			t.Fatalf("bundle = %+v, want zero", bundle)
		}
		if retStub.called {
			t.Fatalf("retriever called after lesson error")
		}
	})

	t.Run("retriever error", func(t *testing.T) {
		appErr := apperr.NotFound("project not found")
		instrStub := &stubInstructions{}
		lessonStub := &stubLessons{}
		retStub := &stubRetriever{err: appErr}
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{})
		if !errors.Is(err, appErr) || !apperr.IsCode(err, apperr.CodeNotFound) {
			t.Fatalf("err = %v, want not_found apperr", err)
		}
		if !reflect.DeepEqual(bundle, Bundle{}) {
			t.Fatalf("bundle = %+v, want zero", bundle)
		}
	})
}

func TestBuildContextCancellationPropagates(t *testing.T) {
	t.Run("pre-canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		instrStub := &stubInstructions{}
		lessonStub := &stubLessons{}
		retStub := &stubRetriever{}
		bundle, err := New(retStub, instrStub, lessonStub).Build(ctx, events.Actor{}, "org", "", "proj", "q", Budget{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if !reflect.DeepEqual(bundle, Bundle{}) {
			t.Fatalf("bundle = %+v, want zero", bundle)
		}
		if instrStub.called || lessonStub.called || retStub.called {
			t.Fatalf("dependencies called with canceled context")
		}
	})

	t.Run("lister returns cancellation", func(t *testing.T) {
		instrStub := &stubInstructions{err: context.Canceled}
		lessonStub := &stubLessons{}
		retStub := &stubRetriever{}
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if !reflect.DeepEqual(bundle, Bundle{}) {
			t.Fatalf("bundle = %+v, want zero", bundle)
		}
		if retStub.called {
			t.Fatalf("retriever called after cancellation")
		}
	})

	t.Run("retriever returns deadline exceeded", func(t *testing.T) {
		instrStub := &stubInstructions{}
		lessonStub := &stubLessons{}
		retStub := &stubRetriever{err: context.DeadlineExceeded}
		bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if !reflect.DeepEqual(bundle, Bundle{}) {
			t.Fatalf("bundle = %+v, want zero", bundle)
		}
	})
}

func TestBuildEmptyResultsYieldNonNilSlices(t *testing.T) {
	instrStub := &stubInstructions{items: nil}
	lessonStub := &stubLessons{items: nil}
	retStub := &stubRetriever{pack: retrieval.ContextPack{Citations: nil}}

	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: 50})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !retStub.called {
		t.Fatalf("retriever should be called for nonblank query")
	}
	if bundle.Instructions == nil || bundle.Lessons == nil || bundle.Citations == nil {
		t.Fatalf("slices must be non-nil: %+v", bundle)
	}
	if len(bundle.Instructions) != 0 || len(bundle.Lessons) != 0 || len(bundle.Citations) != 0 {
		t.Fatalf("expected empty slices: %+v", bundle)
	}
	if bundle.UsedTokens != 0 || bundle.BudgetTokens != 50 ||
		bundle.OmittedInstructions != 0 || bundle.OmittedLessons != 0 || bundle.OmittedCitations != 0 ||
		bundle.Truncated || bundle.Degraded || bundle.Warnings != nil {
		t.Fatalf("unexpected empty bundle state: %+v", bundle)
	}
}

func TestBundleJSONEnvelopeShape(t *testing.T) {
	instr := []instructions.EffectiveInstruction{effItem("instr_1", "Title", "Body", 1)}
	lessons := []learning.Lesson{lessItem("lesson_1", "Lesson Title", "Rule", "Condition")}
	cits := []retrieval.Citation{citationItem("cit_1", "snippet")}
	pack := retrieval.ContextPack{
		UsedTokens: 2,
		Omitted:    1,
		Truncated:  true,
		Citations:  cits,
	}
	instrStub := &stubInstructions{items: instr}
	lessonStub := &stubLessons{items: lessons}
	retStub := &stubRetriever{pack: pack}

	bundle, err := New(retStub, instrStub, lessonStub).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: 100})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	expectedKeys := map[string]bool{
		"instructions":            true,
		"lessons":                 true,
		"citations":               true,
		"used_tokens":             true,
		"budget_tokens":           true,
		"omitted_instructions":    true,
		"omitted_lessons":         true,
		"omitted_citations":       true,
		"truncated":               true,
		"degraded":                true,
		"payload_tokens_estimate": true,
	}
	for key := range expectedKeys {
		if _, ok := doc[key]; !ok {
			t.Errorf("missing top-level key %q in %s", key, raw)
		}
	}
	if _, ok := doc["warnings"]; ok {
		t.Errorf("warnings must be omitted when nil: %s", raw)
	}
	if len(doc) != len(expectedKeys) {
		t.Errorf("unexpected top-level keys count %d, want %d: %s", len(doc), len(expectedKeys), raw)
	}
	if doc["used_tokens"].(float64) != float64(bundle.UsedTokens) {
		t.Errorf("used_tokens = %v", doc["used_tokens"])
	}
	if doc["budget_tokens"].(float64) != 100 {
		t.Errorf("budget_tokens = %v", doc["budget_tokens"])
	}
	if doc["omitted_citations"].(float64) != 1 {
		t.Errorf("omitted_citations = %v", doc["omitted_citations"])
	}
	if doc["truncated"] != true || doc["degraded"] != false {
		t.Errorf("flags = truncated:%v degraded:%v", doc["truncated"], doc["degraded"])
	}

	instrs, ok := doc["instructions"].([]any)
	if !ok || len(instrs) != 1 {
		t.Fatalf("instructions = %v", doc["instructions"])
	}
	eff, ok := instrs[0].(map[string]any)
	if !ok {
		t.Fatalf("instruction entry = %T", instrs[0])
	}
	for _, key := range []string{"instruction", "precedence_rank", "reason"} {
		if _, ok := eff[key]; !ok {
			t.Errorf("missing effective instruction key %q in %v", key, eff)
		}
	}
	inner, ok := eff["instruction"].(map[string]any)
	if !ok {
		t.Fatalf("instruction = %T", eff["instruction"])
	}
	for _, key := range []string{"id", "org_id", "scope", "title", "body", "priority", "status", "version", "created_by", "created_at", "updated_at"} {
		if _, ok := inner[key]; !ok {
			t.Errorf("missing instruction key %q in %v", key, inner)
		}
	}

	jsonLessons, ok := doc["lessons"].([]any)
	if !ok || len(jsonLessons) != 1 {
		t.Fatalf("lessons = %v", doc["lessons"])
	}
	lesson, ok := jsonLessons[0].(map[string]any)
	if !ok {
		t.Fatalf("lesson entry = %T", jsonLessons[0])
	}
	for _, key := range []string{"id", "org_id", "title", "rule", "condition", "scope", "status", "proposed_by", "evidence_json", "created_at", "updated_at"} {
		if _, ok := lesson[key]; !ok {
			t.Errorf("missing lesson key %q in %v", key, lesson)
		}
	}

	jsonCitations, ok := doc["citations"].([]any)
	if !ok || len(jsonCitations) != 1 {
		t.Fatalf("citations = %v", doc["citations"])
	}
	citation, ok := jsonCitations[0].(map[string]any)
	if !ok {
		t.Fatalf("citation entry = %T", jsonCitations[0])
	}
	for _, key := range []string{"chunk_id", "memory_id", "memory_key", "revision_seq", "revision_hash", "chunk_index", "text", "snippet", "score"} {
		if _, ok := citation[key]; !ok {
			t.Errorf("missing citation key %q in %v", key, citation)
		}
	}

	// Warnings appear when present, with snake_case envelope keys preserved.
	warnBundle, err := New(nil, nil, &stubLessons{}).Build(context.Background(), events.Actor{}, "org", "", "proj", "q", Budget{TotalTokens: 20})
	if err != nil {
		t.Fatalf("Build warnings: %v", err)
	}
	warnRaw, err := json.Marshal(warnBundle)
	if err != nil {
		t.Fatalf("marshal warnings: %v", err)
	}
	var warnDoc map[string]any
	if err := json.Unmarshal(warnRaw, &warnDoc); err != nil {
		t.Fatalf("unmarshal warnings: %v", err)
	}
	warnings, ok := warnDoc["warnings"].([]any)
	if !ok || len(warnings) != 2 {
		t.Fatalf("warnings = %v", warnDoc["warnings"])
	}
	for _, key := range []string{"instructions", "lessons", "citations"} {
		arr, ok := warnDoc[key].([]any)
		if !ok {
			t.Errorf("%s must marshal as a JSON array, got %T", key, warnDoc[key])
		}
		if len(arr) != 0 {
			t.Errorf("%s = %v, want empty array", key, arr)
		}
	}
}

func TestDefaultSnippetCapScalesWithRemainingBudget(t *testing.T) {
	retStub := &stubRetriever{pack: retrieval.ContextPack{UsedTokens: 0}}
	bundle, err := New(retStub, nil, nil).Build(context.Background(), events.Actor{}, "org", "", "proj", "query", Budget{TotalTokens: 1000})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if bundle.BudgetTokens != 1000 || retStub.budget.MaxTokens != 1000 || retStub.budget.MaxSnippets != 20 || retStub.req.Limit != 40 {
		t.Fatalf("scaled budget = %+v req=%+v bundle=%+v, want snippets 20 and limit 40", retStub.budget, retStub.req, bundle)
	}
}

func TestParseResponseFormat(t *testing.T) {
	cases := []struct {
		value string
		want  ResponseFormat
		ok    bool
	}{
		{"", ResponseFormatFull, true},
		{"full", ResponseFormatFull, true},
		{"compact", ResponseFormatCompact, true},
		{" ", "", false},
		{"brief", "", false},
		{"FULL", "", false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%q", tc.value), func(t *testing.T) {
			got, err := ParseResponseFormat(tc.value)
			if tc.ok {
				if err != nil {
					t.Fatalf("ParseResponseFormat(%q): %v", tc.value, err)
				}
				if got != tc.want {
					t.Fatalf("ParseResponseFormat(%q) = %q, want %q", tc.value, got, tc.want)
				}
				return
			}
			if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
				t.Fatalf("ParseResponseFormat(%q) err = %v, want invalid_argument", tc.value, err)
			}
		})
	}
}

func estimateSerializedWithoutPayloadField(t *testing.T, v any) int {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	delete(doc, "payload_tokens_estimate")
	without, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal without estimate: %v", err)
	}
	return EstimateTokens(string(without))
}

func compactFixtureBundle(t *testing.T) Bundle {
	t.Helper()
	instr := instructions.EffectiveInstruction{
		Instruction: instructions.Instruction{
			ID:        "ins_00000000000000000000000000000001",
			OrgID:     "org_00000000000000000000000000000001",
			Scope:     instructions.ScopeProject,
			Title:     "Bundle instruction",
			Body:      "Always include a concise test plan in context bundles.",
			Priority:  instructions.PriorityHigh,
			Status:    "active",
			Version:   3,
			CreatedBy: "prn_00000000000000000000000000000001",
			CreatedAt: "2026-12-18T10:00:00Z",
			UpdatedAt: "2026-12-18T11:00:00Z",
		},
		PrecedenceRank: 1,
		Reason:         "priority=high; scope=project",
	}
	lesson := learning.Lesson{
		ID:           "les_00000000000000000000000000000001",
		OrgID:        "org_00000000000000000000000000000001",
		Title:        "Verify context budget",
		Rule:         "Keep citations within the requested token budget.",
		Condition:    "when composing context bundles",
		Scope:        "project",
		Status:       "active",
		ProposedBy:   "prn_00000000000000000000000000000001",
		EvidenceJSON: `["capture:context-bundle-test"]`,
		CreatedAt:    "2026-12-18T10:00:00Z",
		UpdatedAt:    "2026-12-18T11:00:00Z",
	}
	cit := retrieval.Citation{
		ChunkID:      "chk_00000000000000000000000000000001",
		MemoryID:     "mem_00000000000000000000000000000001",
		MemoryKey:    "context/deploy",
		RevisionSeq:  2,
		RevisionHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		ChunkIndex:   4,
		Text:         "This full chunk text must not be duplicated in compact responses.",
		Snippet:      "Deploy canary releases for payments service using context bundles.",
		Score:        0.9,
	}
	packUsed := EstimateTokens(cit.Snippet)
	pack := retrieval.ContextPack{
		UsedTokens: packUsed,
		Omitted:    3,
		Truncated:  true,
		Citations:  []retrieval.Citation{cit},
		Degraded:   true,
		Warnings:   []string{"vector search degraded: embedder is not configured"},
	}
	bundle, err := New(&stubRetriever{pack: pack}, &stubInstructions{items: []instructions.EffectiveInstruction{instr}}, &stubLessons{items: []learning.Lesson{lesson}}).Build(
		context.Background(), events.Actor{}, "org", "", "proj", "deploy", Budget{TotalTokens: 300, MaxMemorySnippets: 4},
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return bundle
}

func TestCompactPayloadContractAndReduction(t *testing.T) {
	bundle := compactFixtureBundle(t)
	if bundle.PayloadTokensEstimate == 0 {
		t.Fatalf("full bundle missing payload_tokens_estimate: %+v", bundle)
	}
	if want := estimateSerializedWithoutPayloadField(t, bundle); bundle.PayloadTokensEstimate != want {
		t.Fatalf("full payload_tokens_estimate = %d, want %d", bundle.PayloadTokensEstimate, want)
	}
	if bundle.PayloadTokensEstimate <= bundle.UsedTokens {
		t.Fatalf("full payload estimate = %d, want > used_tokens %d", bundle.PayloadTokensEstimate, bundle.UsedTokens)
	}

	fullAny, err := Render(bundle, ResponseFormatFull)
	if err != nil {
		t.Fatalf("Render full: %v", err)
	}
	compactAny, err := Render(bundle, ResponseFormatCompact)
	if err != nil {
		t.Fatalf("Render compact: %v", err)
	}
	fullRaw, err := json.Marshal(fullAny)
	if err != nil {
		t.Fatalf("marshal full: %v", err)
	}
	compactRaw, err := json.Marshal(compactAny)
	if err != nil {
		t.Fatalf("marshal compact: %v", err)
	}
	if len(compactRaw) > len(fullRaw)*60/100 {
		t.Fatalf("compact payload = %d bytes, want <= 60%% of full %d bytes", len(compactRaw), len(fullRaw))
	}
	t.Logf("context payload bytes: full=%d compact=%d reduction=%.1f%%", len(fullRaw), len(compactRaw), 100*(1-float64(len(compactRaw))/float64(len(fullRaw))))

	var fullDoc map[string]any
	if err := json.Unmarshal(fullRaw, &fullDoc); err != nil {
		t.Fatalf("unmarshal full: %v", err)
	}
	var compactDoc map[string]any
	if err := json.Unmarshal(compactRaw, &compactDoc); err != nil {
		t.Fatalf("unmarshal compact: %v", err)
	}

	for _, key := range []string{
		"instructions", "lessons", "citations", "used_tokens", "budget_tokens",
		"omitted_instructions", "omitted_lessons", "omitted_citations",
		"truncated", "degraded", "warnings", "payload_tokens_estimate",
	} {
		if _, ok := compactDoc[key]; !ok {
			t.Errorf("compact response missing key %q", key)
		}
	}
	for _, key := range []string{"used_tokens", "budget_tokens", "omitted_instructions", "omitted_lessons", "omitted_citations", "truncated", "degraded"} {
		if !reflect.DeepEqual(compactDoc[key], fullDoc[key]) {
			t.Errorf("compact %s = %v, want %v", key, compactDoc[key], fullDoc[key])
		}
	}
	if !reflect.DeepEqual(compactDoc["warnings"], fullDoc["warnings"]) {
		t.Errorf("compact warnings = %v, want %v", compactDoc["warnings"], fullDoc["warnings"])
	}
	if compactDoc["used_tokens"].(float64) != float64(bundle.UsedTokens) {
		t.Errorf("compact used_tokens = %v, want %d", compactDoc["used_tokens"], bundle.UsedTokens)
	}
	if compactDoc["payload_tokens_estimate"].(float64) <= compactDoc["used_tokens"].(float64) {
		t.Errorf("compact payload_tokens_estimate = %v, want > used_tokens %v", compactDoc["payload_tokens_estimate"], compactDoc["used_tokens"])
	}
	if want := estimateSerializedWithoutPayloadField(t, compactAny); int(compactDoc["payload_tokens_estimate"].(float64)) != want {
		t.Errorf("compact payload_tokens_estimate = %v, want %d", compactDoc["payload_tokens_estimate"], want)
	}

	compactInstr := compactDoc["instructions"].([]any)[0].(map[string]any)
	wantInstrKeys := map[string]bool{"id": true, "title": true, "body": true, "priority": true, "status": true, "precedence_rank": true}
	if len(compactInstr) != len(wantInstrKeys) {
		t.Fatalf("compact instruction keys = %v, want %v", compactInstr, wantInstrKeys)
	}
	for key := range wantInstrKeys {
		if _, ok := compactInstr[key]; !ok {
			t.Errorf("compact instruction missing key %q", key)
		}
	}
	compactLesson := compactDoc["lessons"].([]any)[0].(map[string]any)
	wantLessonKeys := map[string]bool{"id": true, "title": true, "rule": true, "condition": true, "status": true}
	if len(compactLesson) != len(wantLessonKeys) {
		t.Fatalf("compact lesson keys = %v, want %v", compactLesson, wantLessonKeys)
	}
	for key := range wantLessonKeys {
		if _, ok := compactLesson[key]; !ok {
			t.Errorf("compact lesson missing key %q", key)
		}
	}
	compactCit := compactDoc["citations"].([]any)[0].(map[string]any)
	wantCitKeys := map[string]bool{"memory_id": true, "memory_key": true, "chunk_index": true, "snippet": true, "score": true}
	if len(compactCit) != len(wantCitKeys) {
		t.Fatalf("compact citation keys = %v, want %v", compactCit, wantCitKeys)
	}
	for key := range wantCitKeys {
		if _, ok := compactCit[key]; !ok {
			t.Errorf("compact citation missing key %q", key)
		}
	}
	for _, forbidden := range []string{"chunk_id", "revision_hash", "revision_seq", "text"} {
		if _, ok := compactCit[forbidden]; ok {
			t.Errorf("compact citation must omit %q", forbidden)
		}
	}

	fullCit := fullDoc["citations"].([]any)[0].(map[string]any)
	for _, key := range []string{"chunk_id", "revision_hash", "revision_seq", "chunk_index", "snippet", "score"} {
		if _, ok := fullCit[key]; !ok {
			t.Errorf("full citation missing key %q", key)
		}
	}
}

func TestRenderRejectsUnknownFormat(t *testing.T) {
	if _, err := Render(Bundle{}, ""); err != nil {
		t.Fatalf("Render default err = %v, want nil", err)
	}
	_, err := Render(Bundle{}, ResponseFormat("brief"))
	if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
		t.Fatalf("Render invalid err = %v, want invalid_argument", err)
	}
}
