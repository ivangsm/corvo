package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
)

type storeMemoryRequest struct {
	Key                string             `json:"key"`
	Content            string             `json:"content"`
	Digest             string             `json:"digest,omitempty"`
	Rationale          string             `json:"rationale"`
	ExpectedParentHash *string            `json:"expected_parent_hash,omitempty"`
	Forced             bool               `json:"forced,omitempty"`
	SkipRedaction      bool               `json:"skip_redaction,omitempty"`
	Links              []memory.LinkInput `json:"links,omitempty"`
}

type listMemoriesResponse struct {
	Memories []memory.ManifestEntry `json:"memories"`
	ListPage
}

type listRevisionsResponse struct {
	Revisions []memory.Revision `json:"revisions"`
}

type memoryKeyRequest struct {
	Key string `json:"key"`
}

type archiveMemoryRequest struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type linkEdgeRequest struct {
	From     memory.AnchorRef `json:"from"`
	To       memory.AnchorRef `json:"to"`
	Relation string           `json:"relation"`
	Evidence string           `json:"evidence"`
	Source   string           `json:"source"`
}

type searchRequest struct {
	Query          string    `json:"query"`
	Limit          int       `json:"limit,omitempty"`
	Mode           string    `json:"mode,omitempty"`
	QueryEmbedding []float64 `json:"query_embedding,omitempty"`
	IncludeContent bool      `json:"include_content,omitempty"`
}

type contextPackRequest struct {
	Query          string    `json:"query"`
	Limit          int       `json:"limit,omitempty"`
	Mode           string    `json:"mode,omitempty"`
	BudgetTokens   int       `json:"budget_tokens,omitempty"`
	MaxSnippets    int       `json:"max_snippets,omitempty"`
	QueryEmbedding []float64 `json:"query_embedding,omitempty"`
}

func memoryDigest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *server) handleStoreMemory(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	var req storeMemoryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	digest := req.Digest
	if digest == "" {
		digest = memoryDigest(req.Content)
	}
	result, err := s.memory.Store(r.Context(), ac.actor, ac.meta, memory.StoreInput{
		OrgID:              ac.actor.OrgID,
		WorkspaceID:        project.WorkspaceID,
		ProjectID:          project.ID,
		Key:                req.Key,
		Content:            req.Content,
		Digest:             digest,
		Rationale:          req.Rationale,
		AuthorPrincipalID:  ac.actor.PrincipalID,
		AuthorKind:         ac.actor.Kind,
		Forced:             req.Forced,
		SkipRedaction:      req.SkipRedaction,
		ExpectedParentHash: req.ExpectedParentHash,
		Links:              req.Links,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	status := http.StatusOK
	if result.Created {
		status = http.StatusCreated
	}
	httpapi.WriteJSON(w, status, result)
}

func (s *server) handleListMemories(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit", "offset")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	limit, err := parseOptionalListLimit(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	offset, err := parseOptionalListOffset(query)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	memories, hasMore, err := s.memory.ListManifestPage(r.Context(), ac.actor, ac.actor.OrgID, project.ID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if memories == nil {
		memories = []memory.ManifestEntry{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listMemoriesResponse{Memories: memories, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleGetMemory(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	query, err := parseListQuery(r, "key")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.memory.Get(r.Context(), ac.actor, ac.actor.OrgID, project.ID, query["key"])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, entry)
}

func (s *server) handleMemoryHistory(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	query, err := parseListQuery(r, "key")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	revisions, err := s.memory.History(r.Context(), ac.actor, ac.actor.OrgID, project.ID, query["key"])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if revisions == nil {
		revisions = []memory.Revision{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listRevisionsResponse{Revisions: revisions})
}

func (s *server) handleArchiveMemory(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	var req archiveMemoryRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.memory.Archive(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, project.ID, req.Key, req.Reason)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if s.retrieval != nil {
		if err := s.retrieval.RemoveMemory(r.Context(), ac.actor, ac.actor.OrgID, project.ID, entry.ID); err != nil {
			if s.logger != nil {
				s.logger.Error("synchronous archive index purge failed",
					"org_id", ac.actor.OrgID, "project_id", project.ID,
					"memory_id", entry.ID, "error", err)
			}
			httpapi.WriteError(w, r, err)
			return
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, entry)
}

func (s *server) handleRestoreMemory(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	var req memoryKeyRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.memory.Restore(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, project.ID, req.Key)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if s.retrieval != nil {
		// Reindex synchronously so restored memories are searchable immediately;
		// the memory.restored outbox event remains the retry path if this fails.
		if _, err := s.retrieval.IndexMemory(r.Context(), ac.actor, ac.meta, ac.actor.OrgID,
			project.WorkspaceID, project.ID, entry.ID, entry.Key, entry.Revision, entry.HeadHash, entry.Content); err != nil {
			if s.logger != nil {
				s.logger.Warn("synchronous restore index failed; worker will retry",
					"org_id", ac.actor.OrgID, "project_id", project.ID,
					"memory_id", entry.ID, "error", err)
			}
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, entry)
}

func (s *server) handleIndexMemory(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	if s.retrieval == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("retrieval service unavailable"))
		return
	}
	var req memoryKeyRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	entry, err := s.memory.Get(r.Context(), ac.actor, ac.actor.OrgID, project.ID, req.Key)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if entry.Archived {
		httpapi.WriteError(w, r, apperr.Conflict("memory is archived; restore it before indexing"))
		return
	}
	result, err := s.retrieval.IndexMemory(r.Context(), ac.actor, ac.meta, ac.actor.OrgID,
		project.WorkspaceID, project.ID, entry.ID, entry.Key, entry.Revision, entry.HeadHash, entry.Content)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, result)
}

func (s *server) handleLinkEdge(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	var req linkEdgeRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	edge, err := s.memory.LinkEdge(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, project.ID,
		req.From, req.To, req.Relation, req.Evidence, req.Source)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, edge)
}

func (s *server) handleRetireEdge(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if err := s.memory.RetireEdge(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, project.ID, r.PathValue("edge_id")); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleTraverseGraph(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.memory == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("memory service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	query, err := parseListQuery(r, "kind", "ref", "depth", "direction", "relations")
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	depth, err := strconv.Atoi(query["depth"])
	if err != nil {
		httpapi.WriteError(w, r, apperr.Invalid("depth must be an integer"))
		return
	}
	var relations []string
	if raw := strings.TrimSpace(query["relations"]); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if rel := strings.TrimSpace(part); rel != "" {
				relations = append(relations, rel)
			}
		}
	}
	result, err := s.memory.Traverse(r.Context(), ac.actor, ac.actor.OrgID, project.ID,
		memory.AnchorRef{Kind: query["kind"], Ref: query["ref"]},
		depth, query["direction"], relations)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, result)
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.retrieval == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("retrieval service unavailable"))
		return
	}
	var req searchRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	result, err := s.retrieval.Search(r.Context(), ac.actor, ac.actor.OrgID, project.ID, retrieval.SearchRequest{
		OrgID:          ac.actor.OrgID,
		WorkspaceID:    project.WorkspaceID,
		ProjectID:      project.ID,
		Query:          req.Query,
		QueryEmbedding: req.QueryEmbedding,
		Limit:          req.Limit,
		Mode:           retrieval.SearchMode(req.Mode),
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if !req.IncludeContent {
		for i := range result.Hits {
			result.Hits[i].Text = ""
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, result)
}

func (s *server) handleContextPack(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.retrieval == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("retrieval service unavailable"))
		return
	}
	var req contextPackRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if req.BudgetTokens < 0 {
		httpapi.WriteError(w, r, apperr.Invalid("budget_tokens must not be negative"))
		return
	}
	if req.MaxSnippets < 0 {
		httpapi.WriteError(w, r, apperr.Invalid("max_snippets must not be negative"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	pack, err := s.retrieval.BuildContextPack(r.Context(), ac.actor, ac.actor.OrgID, project.ID, retrieval.SearchRequest{
		OrgID:          ac.actor.OrgID,
		WorkspaceID:    project.WorkspaceID,
		ProjectID:      project.ID,
		Query:          req.Query,
		QueryEmbedding: req.QueryEmbedding,
		Limit:          req.Limit,
		Mode:           retrieval.SearchMode(req.Mode),
	}, retrieval.ContextBudget{
		MaxTokens:   req.BudgetTokens,
		MaxSnippets: req.MaxSnippets,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, pack)
}
