// Package retrieval implements Corvo's chunking, embedding indexing, hybrid
// full-text/vector search, and budgeted context packs.
package retrieval

import "context"

// VectorDimensions is the fixed embedding dimensionality supported by the
// retrieval schema and HNSW index.
const VectorDimensions = 1536

// Embedder produces vector embeddings for texts. Implementations must be safe
// for concurrent use if the Service is shared across goroutines.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float64, error)
	Model() string
	Dimensions() int
}

// Chunk is one indexed slice of a memory revision.
type Chunk struct {
	ID              string `json:"id"`
	OrgID           string `json:"org_id"`
	WorkspaceID     string `json:"workspace_id"`
	ProjectID       string `json:"project_id"`
	MemoryID        string `json:"memory_id"`
	MemoryKey       string `json:"memory_key"`
	RevisionSeq     int    `json:"revision_seq"`
	RevisionHash    string `json:"revision_hash"`
	ChunkIndex      int    `json:"chunk_index"`
	Text            string `json:"text"`
	TokenEstimate   int    `json:"token_estimate"`
	EmbeddingStatus string `json:"embedding_status"`
	CreatedAt       string `json:"created_at"`
}

// IndexResult reports the indexed revision, its chunks, and embedding status.
type IndexResult struct {
	MemoryID     string  `json:"memory_id"`
	MemoryKey    string  `json:"memory_key"`
	RevisionSeq  int     `json:"revision_seq"`
	RevisionHash string  `json:"revision_hash"`
	Chunks       []Chunk `json:"chunks"`
	Embedded     int     `json:"embedded"`
	Failed       int     `json:"failed"`
	Degraded     bool    `json:"degraded"`
}

// SearchMode selects the retrieval strategy.
type SearchMode string

const (
	// ModeHybrid fuses lexical and vector rankings with weighted RRF.
	ModeHybrid SearchMode = "hybrid"
	// ModeLexical uses full-text BM25 search only.
	ModeLexical SearchMode = "lexical"
	// ModeVector uses HNSW vector search only.
	ModeVector SearchMode = "vector"
)

// SearchRequest describes one scoped search.
type SearchRequest struct {
	OrgID          string
	WorkspaceID    string
	ProjectID      string
	Query          string
	QueryEmbedding []float64
	Limit          int
	Mode           SearchMode
	// IncludeContent preserves full chunk text in SearchHit.Text for trusted
	// internal callers. Public search responses omit full text by default and
	// return budgeted snippets instead.
	IncludeContent bool
}

// SearchHit is one ranked chunk result.
type SearchHit struct {
	ChunkID      string  `json:"chunk_id"`
	MemoryID     string  `json:"memory_id"`
	MemoryKey    string  `json:"memory_key"`
	RevisionSeq  int     `json:"revision_seq"`
	RevisionHash string  `json:"revision_hash"`
	ChunkIndex   int     `json:"chunk_index"`
	Text         string  `json:"text,omitempty"`
	Snippet      string  `json:"snippet"`
	Score        float64 `json:"score"`
	LexicalRank  *int    `json:"lexical_rank,omitempty"`
	VectorRank   *int    `json:"vector_rank,omitempty"`
}

// SearchResult is the outcome of a search. Hits is always non-nil.
type SearchResult struct {
	Hits     []SearchHit `json:"hits"`
	Mode     SearchMode  `json:"mode"`
	Degraded bool        `json:"degraded"`
	Warnings []string    `json:"warnings,omitempty"`
}

// ContextBudget bounds a context pack by approximate tokens and snippet count.
type ContextBudget struct {
	MaxTokens   int
	MaxSnippets int
}

// ContextPack is a budgeted set of cited snippets for a query.
type ContextPack struct {
	Query        string `json:"query"`
	BudgetTokens int    `json:"budget_tokens"`
	UsedTokens   int    `json:"used_tokens"`
	Truncated    bool   `json:"truncated"`
	Omitted      int    `json:"omitted"`
	// OmittedByBudget counts hits skipped because the next snippet would exceed
	// the token budget; OmittedBySnippetLimit counts hits skipped because the
	// configured snippet cap was reached.
	OmittedByBudget       int        `json:"omitted_by_budget,omitempty"`
	OmittedBySnippetLimit int        `json:"omitted_by_snippet_limit,omitempty"`
	Citations             []Citation `json:"citations"`
	Degraded              bool       `json:"degraded,omitempty"`
	Warnings              []string   `json:"warnings,omitempty"`
}

// Citation is one cited snippet in a context pack.
type Citation struct {
	ChunkID      string  `json:"chunk_id"`
	MemoryID     string  `json:"memory_id"`
	MemoryKey    string  `json:"memory_key"`
	RevisionSeq  int     `json:"revision_seq"`
	RevisionHash string  `json:"revision_hash"`
	ChunkIndex   int     `json:"chunk_index"`
	Text         string  `json:"text,omitempty"`
	Snippet      string  `json:"snippet"`
	Score        float64 `json:"score"`
}
