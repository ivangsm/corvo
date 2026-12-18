package retrieval

import (
	"context"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

type ctxBlockingEmbedder struct{}

func (e *ctxBlockingEmbedder) Dimensions() int { return VectorDimensions }
func (e *ctxBlockingEmbedder) Model() string   { return "ctx-blocking-embed" }
func (e *ctxBlockingEmbedder) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestHybridSearchPropagatesVectorStoreErrors(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &fakeEmbedder{})
	memID := mustID(t, id.PrefixMemory)
	if _, err := svc.IndexMemory(ctx, f.Actor, metaFor("fatal_hybrid"), f.OrgID, f.WorkspaceID, f.ProjectID,
		memID, "fatal/hybrid", 1, "hash_fatal", "fataltopic webhook retry content"); err != nil {
		t.Fatalf("IndexMemory: %v", err)
	}
	if err := s.Exec(ctx, `REMOVE TABLE memory_chunk_vector;`, nil); err != nil {
		t.Fatalf("remove vector table: %v", err)
	}
	res, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
		Query:          "fataltopic",
		Mode:           ModeHybrid,
		QueryEmbedding: explicitVector(VectorDimensions, map[int]float64{0: 1}),
	})
	if err == nil {
		t.Fatalf("hybrid search masked vector store error as degradation: %+v", res)
	}
}

func TestHybridLexicalErrorCancelsQueryEmbedding(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter(), &ctxBlockingEmbedder{})
	if err := s.Exec(ctx, `REMOVE TABLE memory_chunk;`, nil); err != nil {
		t.Fatalf("remove chunk table: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.Search(ctx, f.Actor, f.OrgID, f.ProjectID, SearchRequest{
			Query: "fataltopic",
			Mode:  ModeHybrid,
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("hybrid search with missing chunk table returned nil error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hybrid search did not cancel blocked query embedding after lexical failure")
	}
}
