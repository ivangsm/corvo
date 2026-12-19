package api_test

import (
	"net/http"
	"testing"

	"github.com/ivangsm/corvo/internal/identity"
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
		base + "/memories?limit=201",
		base + "/memories?offset=-1",
		base + "/memories?offset=abc",
	} {
		rec := env.doWithToken(http.MethodGet, target, fx.Token, nil)
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	}
}
