package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
)

type listLimitsPrincipalsResponse struct {
	Principals    []identity.Principal    `json:"principals"`
	AgentProfiles []identity.AgentProfile `json:"agent_profiles"`
}

type listLimitsTokensResponse struct {
	Tokens []identity.TokenMetadata `json:"tokens"`
}

type listLimitsMemoriesResponse struct {
	Memories   []memory.ManifestEntry `json:"memories"`
	Limit      int                    `json:"limit"`
	Offset     int                    `json:"offset"`
	Truncated  bool                   `json:"truncated"`
	NextOffset *int                   `json:"next_offset"`
}

type listLimitsLessonsResponse struct {
	Lessons    []learning.Lesson `json:"lessons"`
	Limit      int               `json:"limit"`
	Offset     int               `json:"offset"`
	Truncated  bool              `json:"truncated"`
	NextOffset *int              `json:"next_offset"`
}

func TestListEndpointLimits(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("List Limits")
	base := "/v1/projects/" + fx.Project.ID

	// Add a second principal so limit=1 can be distinguished from the full list.
	created := decodeBodyAt[struct {
		Principal identity.Principal `json:"principal"`
	}](t, env.doWithToken(http.MethodPost, "/v1/principals", fx.Token, map[string]any{
		"kind": "human", "display_name": "Second Human", "role": "member",
	}), http.StatusCreated)
	if created.Principal.ID == "" {
		t.Fatalf("created secondary principal is empty")
	}

	allPrincipals := decodeBodyAt[listLimitsPrincipalsResponse](t,
		env.doWithToken(http.MethodGet, "/v1/principals?limit=200", fx.Token, nil), http.StatusOK)
	if len(allPrincipals.Principals) != 2 {
		t.Fatalf("principals with limit=200 = %d, want 2", len(allPrincipals.Principals))
	}
	limitedPrincipals := decodeBodyAt[listLimitsPrincipalsResponse](t,
		env.doWithToken(http.MethodGet, "/v1/principals?limit=1", fx.Token, nil), http.StatusOK)
	if len(limitedPrincipals.Principals) != 1 {
		t.Fatalf("principals with limit=1 = %d, want 1", len(limitedPrincipals.Principals))
	}
	if len(limitedPrincipals.Principals) > 0 && limitedPrincipals.Principals[0].OrgID != fx.Org.ID {
		t.Fatalf("limited principal leaked org: %+v", limitedPrincipals.Principals[0])
	}

	// Tokens also accept a valid limit parameter.
	decodeBodyAt[listLimitsTokensResponse](t,
		env.doWithToken(http.MethodGet, "/v1/tokens?limit=10", fx.Token, nil), http.StatusOK)

	// Memory manifests honor limit and reject invalid values.
	for _, key := range []string{"limit-one", "limit-two"} {
		decodeBodyAt[memory.StoreResult](t,
			env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
				"key": key, "content": "content " + key, "rationale": "test",
			}), http.StatusCreated)
	}
	limitedMemories := decodeBodyAt[listLimitsMemoriesResponse](t,
		env.doWithToken(http.MethodGet, base+"/memories?limit=1", fx.Token, nil), http.StatusOK)
	if len(limitedMemories.Memories) != 1 {
		t.Fatalf("memories with limit=1 = %d, want 1", len(limitedMemories.Memories))
	}
	allMemories := decodeBodyAt[listLimitsMemoriesResponse](t,
		env.doWithToken(http.MethodGet, base+"/memories", fx.Token, nil), http.StatusOK)
	if len(allMemories.Memories) != 2 || allMemories.Truncated || allMemories.NextOffset != nil {
		t.Fatalf("memories default limit = %d truncated=%v next=%v, want 2 complete", len(allMemories.Memories), allMemories.Truncated, allMemories.NextOffset)
	}
	page1 := decodeBodyAt[listLimitsMemoriesResponse](t,
		env.doWithToken(http.MethodGet, base+"/memories?limit=1&offset=0", fx.Token, nil), http.StatusOK)
	if len(page1.Memories) != 1 || !page1.Truncated || page1.NextOffset == nil || *page1.NextOffset != 1 || page1.Offset != 0 || page1.Limit != 1 {
		t.Fatalf("memory page1 = %+v, want one item truncated with next_offset=1", page1)
	}
	page2 := decodeBodyAt[listLimitsMemoriesResponse](t,
		env.doWithToken(http.MethodGet, base+"/memories?limit=1&offset=1", fx.Token, nil), http.StatusOK)
	if len(page2.Memories) != 1 || page2.Truncated || page2.NextOffset != nil || page2.Memories[0].Key == page1.Memories[0].Key {
		t.Fatalf("memory page2 = %+v, want second distinct item without truncation", page2)
	}

	for _, target := range []string{
		"/v1/principals?limit=0",
		"/v1/principals?limit=-1",
		"/v1/principals?limit=201",
		"/v1/principals?limit=abc",
		"/v1/tokens?limit=0",
		"/v1/lessons/active?limit=0",
		"/v1/lessons/active?limit=201",
		"/v1/lessons/active?offset=-1",
		"/v1/lessons/proposed?limit=abc",
		base + "/memories?limit=201",
		base + "/memories?offset=-1",
		base + "/memories?offset=abc",
	} {
		rec := env.doWithToken(http.MethodGet, target, fx.Token, nil)
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	}
}

func TestLessonListPaginationMetadata(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Lesson Limits")
	base := "/v1/projects/" + fx.Project.ID
	_, reviewerToken := env.createHumanTokenWithRole(fx.Token, "Lesson Limits Reviewer", "admin")

	createdIDs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		lesson := decodeBodyAt[learning.Lesson](t,
			env.doWithToken(http.MethodPost, base+"/lessons", fx.Token, map[string]any{
				"title":     fmt.Sprintf("Pagination lesson %d", i),
				"rule":      fmt.Sprintf("Pagination rule %d", i),
				"condition": fmt.Sprintf("Pagination condition %d", i),
				"evidence":  []string{fmt.Sprintf("test:pagination_%d", i)},
			}), http.StatusCreated)
		createdIDs = append(createdIDs, lesson.ID)
	}

	proposedQuery := "/v1/lessons/proposed?project_id=" + fx.Project.ID
	proposedPage1 := decodeBodyAt[listLimitsLessonsResponse](t,
		env.doWithToken(http.MethodGet, proposedQuery+"&limit=2&offset=0", fx.Token, nil), http.StatusOK)
	if len(proposedPage1.Lessons) != 2 || proposedPage1.Limit != 2 || proposedPage1.Offset != 0 ||
		!proposedPage1.Truncated || proposedPage1.NextOffset == nil || *proposedPage1.NextOffset != 2 {
		t.Fatalf("proposed page1 = %+v, want 2 items truncated with next_offset=2", proposedPage1)
	}
	proposedPage2 := decodeBodyAt[listLimitsLessonsResponse](t,
		env.doWithToken(http.MethodGet, proposedQuery+"&limit=2&offset=2", fx.Token, nil), http.StatusOK)
	if len(proposedPage2.Lessons) != 1 || proposedPage2.Limit != 2 || proposedPage2.Offset != 2 ||
		proposedPage2.Truncated || proposedPage2.NextOffset != nil {
		t.Fatalf("proposed page2 = %+v, want 1 item not truncated", proposedPage2)
	}
	proposedIDs := make([]string, 0, len(createdIDs))
	seenProposed := map[string]bool{}
	for _, lesson := range append(proposedPage1.Lessons, proposedPage2.Lessons...) {
		if seenProposed[lesson.ID] {
			t.Fatalf("proposed pages duplicated lesson %s", lesson.ID)
		}
		seenProposed[lesson.ID] = true
		proposedIDs = append(proposedIDs, lesson.ID)
	}
	if len(proposedIDs) != len(createdIDs) {
		t.Fatalf("proposed pages covered %d lessons, want %d", len(proposedIDs), len(createdIDs))
	}
	for _, id := range createdIDs {
		if !seenProposed[id] {
			t.Fatalf("proposed pages omitted lesson %s", id)
		}
	}

	for _, id := range createdIDs {
		reviewed := decodeBodyAt[learning.Lesson](t,
			env.doWithToken(http.MethodPost, "/v1/lessons/"+id+"/review", reviewerToken, map[string]any{
				"decision": "approve",
			}), http.StatusOK)
		if reviewed.Status != "active" {
			t.Fatalf("reviewed lesson %s status = %s, want active", id, reviewed.Status)
		}
	}

	activeQuery := "/v1/lessons/active?project_id=" + fx.Project.ID
	activePage1 := decodeBodyAt[listLimitsLessonsResponse](t,
		env.doWithToken(http.MethodGet, activeQuery+"&limit=2&offset=0", fx.Token, nil), http.StatusOK)
	if len(activePage1.Lessons) != 2 || activePage1.Limit != 2 || activePage1.Offset != 0 ||
		!activePage1.Truncated || activePage1.NextOffset == nil || *activePage1.NextOffset != 2 {
		t.Fatalf("active page1 = %+v, want 2 items truncated with next_offset=2", activePage1)
	}
	activePage2 := decodeBodyAt[listLimitsLessonsResponse](t,
		env.doWithToken(http.MethodGet, activeQuery+"&limit=2&offset=2", fx.Token, nil), http.StatusOK)
	if len(activePage2.Lessons) != 1 || activePage2.Limit != 2 || activePage2.Offset != 2 ||
		activePage2.Truncated || activePage2.NextOffset != nil {
		t.Fatalf("active page2 = %+v, want 1 item not truncated", activePage2)
	}
	seenActive := map[string]bool{}
	for _, lesson := range append(activePage1.Lessons, activePage2.Lessons...) {
		if seenActive[lesson.ID] {
			t.Fatalf("active pages duplicated lesson %s", lesson.ID)
		}
		seenActive[lesson.ID] = true
	}
	for _, id := range createdIDs {
		if !seenActive[id] {
			t.Fatalf("active pages omitted lesson %s", id)
		}
	}
	if len(seenActive) != len(createdIDs) {
		t.Fatalf("active pages covered %d lessons, want %d", len(seenActive), len(createdIDs))
	}
}
