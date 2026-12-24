package retrieval

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/store"
)

const (
	rrfK              = 60.0
	rrfWeightText     = 0.35
	rrfWeightVec      = 0.65
	vectorKNNEF       = 100
	maxVectorOverK    = 1024
	maxFetchWindow    = maxVectorOverK
	maxFTSClauses     = 24
	notArchivedClause = ` AND memory_id NOT IN (SELECT VALUE record::id(id) FROM memory_entry
		WHERE org_id = $org_id AND project_id = $project_id AND archived = true)`
)

// initialFetchWindow preserves the historical pre-dedupe candidate window:
// maxLimit (50) for limits up to 25, then limit*4 capped at maxFetchWindow
// (1024). Subsequent windows grow geometrically only when finalize leaves
// fewer than limit unique hits (for example with heavy chunk/mirror
// duplication).
func initialFetchWindow(limit int) int {
	if limit < 1 {
		limit = 1
	}
	window := maxLimit
	if limit > maxLimit/2 {
		window = limit * 4
	}
	if window > maxFetchWindow {
		window = maxFetchWindow
	}
	return window
}

func nextFetchWindow(current, limit int) int {
	if current < 1 {
		current = 1
	}
	if limit < 1 {
		limit = 1
	}
	if current >= maxFetchWindow {
		return maxFetchWindow
	}
	next := current * 2
	if next < limit+1 {
		next = limit + 1
	}
	if next > maxFetchWindow {
		next = maxFetchWindow
	}
	if next <= current {
		next = maxFetchWindow
	}
	return next
}

// adaptiveHits expands the fetch window until finalize yields limit hits or
// the fetcher reports exhausted results. fetch must return candidates in the
// same deterministic order for a given window; exhausted reports that the
// underlying query returned fewer rows than requested.
func adaptiveHits(
	limit int,
	fetch func(window int) (hits []SearchHit, exhausted bool, err error),
	finalize func(hits []SearchHit) []SearchHit,
) ([]SearchHit, error) {
	if limit < 1 {
		limit = 1
	}
	window := initialFetchWindow(limit)
	for {
		hits, exhausted, err := fetch(window)
		if err != nil {
			return nil, err
		}
		out := finalize(hits)
		if len(out) >= limit || exhausted || window >= maxFetchWindow {
			return out, nil
		}
		window = nextFetchWindow(window, limit)
	}
}

func resolveMode(mode SearchMode) (SearchMode, error) {
	if mode == "" {
		return ModeHybrid, nil
	}
	switch mode {
	case ModeHybrid, ModeLexical, ModeVector:
		return mode, nil
	default:
		return "", apperr.Invalid(fmt.Sprintf("invalid search mode %q", mode))
	}
}

func normalizeLimit(limit int) (int, error) {
	if limit == 0 {
		return defaultLimit, nil
	}
	if limit < 0 || limit > maxLimit {
		return 0, apperr.Invalid(fmt.Sprintf("limit must be between 1 and %d", maxLimit))
	}
	return limit, nil
}

// Search runs a scoped lexical, vector, or hybrid query over indexed chunks.
// Query embedding failures or a missing/mismatched embedder degrade vector and
// hybrid searches to warnings and lexical-only results where available.
func (s *Service) Search(ctx context.Context, actor events.Actor, orgID, projectID string, req SearchRequest) (SearchResult, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return SearchResult{}, err
	}
	if _, err := requiredToken("project_id", projectID); err != nil {
		return SearchResult{}, err
	}
	if req.OrgID != "" && req.OrgID != orgID {
		return SearchResult{}, apperr.Forbidden("actor is not allowed to access this organization")
	}
	if req.ProjectID != "" && req.ProjectID != projectID {
		return SearchResult{}, apperr.Invalid("project_id does not match project scope")
	}
	mode, err := resolveMode(req.Mode)
	if err != nil {
		return SearchResult{}, err
	}
	// When no embedder or explicit query vector is configured, omitted mode
	// defaults to clean lexical BM25 instead of reporting degraded hybrid.
	// Explicit mode="hybrid" or mode="vector" still surfaces degraded warnings.
	if req.Mode == "" && s.embedder == nil && req.QueryEmbedding == nil {
		mode = ModeLexical
	}
	limit, err := normalizeLimit(req.Limit)
	if err != nil {
		return SearchResult{}, err
	}
	terms := sanitizeQueryTokens(req.Query)
	if len(terms) == 0 {
		return SearchResult{}, apperr.Invalid("query must contain at least one alphanumeric term")
	}
	workspaceID := ""
	if strings.TrimSpace(req.WorkspaceID) != "" {
		workspaceID, err = requiredToken("workspace_id", req.WorkspaceID)
		if err != nil {
			return SearchResult{}, err
		}
	}
	scope, err := s.projectRead(ctx, orgID, projectID)
	if err != nil {
		return SearchResult{}, err
	}
	if workspaceID != "" && scope.WorkspaceID != workspaceID {
		return SearchResult{}, apperr.NotFound("project not found")
	}
	if !actor.AllowsScope(scope.WorkspaceID, projectID, false) {
		return SearchResult{}, apperr.Forbidden("token scope does not permit searching this project")
	}
	if mode != ModeLexical && req.QueryEmbedding != nil {
		if !isFiniteVector(req.QueryEmbedding, VectorDimensions) {
			return SearchResult{}, apperr.Invalid(fmt.Sprintf("query_embedding must contain %d finite dimensions", VectorDimensions))
		}
	}

	result := SearchResult{
		Hits: make([]SearchHit, 0),
		Mode: mode,
	}
	switch mode {
	case ModeLexical:
		hits, err := adaptiveHits(limit, func(window int) ([]SearchHit, bool, error) {
			hits, err := s.lexicalSearch(ctx, orgID, projectID, workspaceID, terms, window)
			if err != nil {
				return nil, false, err
			}
			return hits, len(hits) < window, nil
		}, func(hits []SearchHit) []SearchHit {
			return finalizeHits(hits, terms, limit)
		})
		if err != nil {
			return SearchResult{}, err
		}
		result.Hits = hits
		return result, nil

	case ModeVector:
		vec, warning, ok := s.resolveQueryEmbedding(ctx, req)
		if !ok {
			result.Degraded = true
			result.Warnings = []string{warning}
			return result, nil
		}
		hits, err := adaptiveHits(limit, func(window int) ([]SearchHit, bool, error) {
			hits, err := s.vectorSearch(ctx, orgID, projectID, workspaceID, vec, terms, window)
			if err != nil {
				return nil, false, err
			}
			return hits, len(hits) < window, nil
		}, func(hits []SearchHit) []SearchHit {
			return finalizeHits(hits, terms, limit)
		})
		if err != nil {
			return SearchResult{}, err
		}
		result.Hits = hits
		if missing, warning := s.missingEmbeddingStatus(ctx, orgID, projectID, workspaceID); missing {
			result.Degraded = true
			result.Warnings = append(result.Warnings, warning)
		}
		return result, nil

	case ModeHybrid:
		hybCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		type lexOutcome struct {
			hits []SearchHit
			err  error
		}
		type embOutcome struct {
			vec     []float64
			warning string
			ok      bool
		}
		initialWindow := initialFetchWindow(limit)
		lexCh := make(chan lexOutcome, 1)
		embCh := make(chan embOutcome, 1)
		go func() {
			hits, err := s.lexicalSearch(hybCtx, orgID, projectID, workspaceID, terms, initialWindow)
			lexCh <- lexOutcome{hits: hits, err: err}
		}()
		go func() {
			vec, warning, ok := s.resolveQueryEmbedding(hybCtx, req)
			embCh <- embOutcome{vec: vec, warning: warning, ok: ok}
		}()
		var lexRes lexOutcome
		var embRes embOutcome
		lexDone, embDone := false, false
		for !lexDone || !embDone {
			select {
			case <-ctx.Done():
				cancel()
				return SearchResult{}, ctx.Err()
			case lexRes = <-lexCh:
				lexDone = true
				if lexRes.err != nil {
					cancel()
					return SearchResult{}, lexRes.err
				}
			case embRes = <-embCh:
				embDone = true
			}
		}
		lexFetchedWindow := initialWindow
		lexExhausted := len(lexRes.hits) < initialWindow
		var vectorHits []SearchHit
		vecFetchedWindow := 0
		vecExhausted := !embRes.ok
		fusedHits, err := adaptiveHits(limit, func(window int) ([]SearchHit, bool, error) {
			if !lexExhausted && window != lexFetchedWindow {
				hits, err := s.lexicalSearch(ctx, orgID, projectID, workspaceID, terms, window)
				if err != nil {
					return nil, false, err
				}
				lexRes.hits = hits
				lexFetchedWindow = window
				lexExhausted = len(hits) < window
			}
			if embRes.ok && !vecExhausted && window != vecFetchedWindow {
				hits, err := s.vectorSearch(ctx, orgID, projectID, workspaceID, embRes.vec, terms, window)
				if err != nil {
					return nil, false, err
				}
				vectorHits = hits
				vecFetchedWindow = window
				vecExhausted = len(hits) < window
			}
			var fused []SearchHit
			if embRes.ok {
				fused = fuseRRF(lexRes.hits, vectorHits, window)
			} else {
				fused = fuseRRF(lexRes.hits, nil, window)
			}
			return fused, lexExhausted && (!embRes.ok || vecExhausted), nil
		}, func(hits []SearchHit) []SearchHit {
			return finalizeHits(hits, terms, limit)
		})
		if err != nil {
			return SearchResult{}, err
		}
		result.Hits = fusedHits
		if !embRes.ok {
			result.Degraded = true
			result.Warnings = []string{embRes.warning}
			return result, nil
		}
		if missing, warning := s.missingEmbeddingStatus(ctx, orgID, projectID, workspaceID); missing {
			result.Degraded = true
			result.Warnings = append(result.Warnings, warning)
		}
		return result, nil
	}
	return result, nil
}

func (s *Service) resolveQueryEmbedding(ctx context.Context, req SearchRequest) ([]float64, string, bool) {
	if req.QueryEmbedding != nil {
		return req.QueryEmbedding, "", true
	}
	if s.embedder == nil {
		return nil, "vector search degraded: embedder is not configured", false
	}
	dims := s.embedder.Dimensions()
	if dims != VectorDimensions {
		return nil, fmt.Sprintf("vector search degraded: embedder dimensions %d do not match %d", dims, VectorDimensions), false
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Sprintf("vector search degraded: query embedding failed: %v", err), false
	}
	key := s.queryEmbeddingCacheKey(req.Query)
	if vec, ok := s.embedCache.get(key, time.Now()); ok {
		return vec, "", true
	}
	vecs, err := s.embedder.Embed(ctx, []string{req.Query})
	if err != nil {
		return nil, fmt.Sprintf("vector search degraded: query embedding failed: %v", err), false
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Sprintf("vector search degraded: query embedding failed: %v", err), false
	}
	if len(vecs) != 1 || !isFiniteVector(vecs[0], VectorDimensions) {
		return nil, "vector search degraded: invalid query embedding", false
	}
	vec := cloneVector(vecs[0])
	s.embedCache.put(key, vec, time.Now())
	return vec, "", true
}

// expandQueryTokens adds conservative Spanish singular/plural variants so
// lexical search tolerates common morphology without requiring a stemmer. The
// full-text analyzer lowercases and folds accents; variants are exact tokens.
func expandQueryTokens(tokens []string) []string {
	out := make([]string, 0, len(tokens)*3)
	seen := make(map[string]struct{}, len(tokens)*3)
	add := func(tok string) {
		if tok == "" {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	for _, token := range tokens {
		add(token)
		runes := len([]rune(token))
		if runes < 4 {
			continue
		}
		switch {
		case strings.HasSuffix(token, "es") && runes > 4:
			add(strings.TrimSuffix(token, "es"))
		case strings.HasSuffix(token, "s") && runes > 3:
			add(strings.TrimSuffix(token, "s"))
		default:
			add(token + "s")
			add(token + "es")
		}
	}
	return out
}

func buildFTSMatch(tokens []string) (string, string, map[string]any) {
	// SurrealDB fails with an internal error when a single query accumulates
	// too many FTS match references (reproduced at 33 refs on v4.1.1). Always
	// prioritize original query terms before morphological variants and cap
	// the total clause count to maxFTSClauses.
	selected := make([]string, 0, maxFTSClauses)
	seen := make(map[string]struct{}, maxFTSClauses)
	add := func(tok string) bool {
		if tok == "" {
			return false
		}
		if _, ok := seen[tok]; ok {
			return false
		}
		if len(selected) >= maxFTSClauses {
			return false
		}
		seen[tok] = struct{}{}
		selected = append(selected, tok)
		return true
	}
	for _, token := range tokens {
		add(token)
		if len(selected) >= maxFTSClauses {
			break
		}
	}
	if len(selected) < maxFTSClauses {
		for _, variant := range expandQueryTokens(tokens) {
			add(variant)
			if len(selected) >= maxFTSClauses {
				break
			}
		}
	}
	conditions := make([]string, len(selected))
	scores := make([]string, len(selected))
	vars := make(map[string]any, len(selected))
	for i, token := range selected {
		ref := i + 1
		name := fmt.Sprintf("term_%d", i)
		vars[name] = token
		conditions[i] = fmt.Sprintf("text @%d@ $%s", ref, name)
		scores[i] = fmt.Sprintf("search::score(%d)", ref)
	}
	scoreExpr := strings.Join(scores, " + ")
	if len(conditions) == 1 {
		return conditions[0], scoreExpr, vars
	}
	return "(" + strings.Join(conditions, " OR ") + ")", scoreExpr, vars
}

func (s *Service) lexicalSearch(ctx context.Context, orgID, projectID, workspaceID string, terms []string, limit int) ([]SearchHit, error) {
	st, err := s.requireStore()
	if err != nil {
		return nil, err
	}
	matchExpr, scoreExpr, termVars := buildFTSMatch(terms)
	query := `SELECT ` + chunkProjection + `, ` + scoreExpr + ` AS score
		FROM memory_chunk
		WHERE org_id = $org_id AND project_id = $project_id`
	vars := map[string]any{
		"org_id":     orgID,
		"project_id": projectID,
		"limit":      limit,
	}
	for name, value := range termVars {
		vars[name] = value
	}
	if workspaceID != "" {
		query += ` AND workspace_id = $workspace_id`
		vars["workspace_id"] = workspaceID
	}
	query += notArchivedClause
	query += ` AND ` + matchExpr + ` ORDER BY score DESC, record::id(id) ASC LIMIT $limit;`

	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return nil, fmt.Errorf("retrieval: lexical search: %w", err)
	}
	type scoredRow struct {
		chunk Chunk
		score float64
	}
	scored := make([]scoredRow, 0, len(rows))
	for _, row := range rows {
		chunk, err := decodeChunk(row)
		if err != nil {
			return nil, err
		}
		score, _ := floatValue(row["score"])
		scored = append(scored, scoredRow{chunk: chunk, score: score})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].chunk.ID < scored[j].chunk.ID
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	hits := make([]SearchHit, 0, len(scored))
	for i, item := range scored {
		rank := i + 1
		chunk := item.chunk
		hits = append(hits, SearchHit{
			ChunkID:      chunk.ID,
			MemoryID:     chunk.MemoryID,
			MemoryKey:    chunk.MemoryKey,
			RevisionSeq:  chunk.RevisionSeq,
			RevisionHash: chunk.RevisionHash,
			ChunkIndex:   chunk.ChunkIndex,
			Text:         chunk.Text,
			Snippet:      buildSnippet(chunk.Text, terms, maxSnippetRunes),
			Score:        item.score,
			LexicalRank:  &rank,
		})
	}
	return hits, nil
}

type vectorCandidate struct {
	chunkID      string
	memoryID     string
	memoryKey    string
	revisionSeq  int
	revisionHash string
	chunkIndex   int
	text         string
	dist         float64
}

func (s *Service) countScopedVectors(ctx context.Context, st *store.Store, orgID, projectID, workspaceID string) (int, error) {
	query := `SELECT count() AS total FROM memory_chunk_vector
		WHERE org_id = $org_id AND project_id = $project_id`
	vars := map[string]any{"org_id": orgID, "project_id": projectID}
	if workspaceID != "" {
		query += ` AND workspace_id = $workspace_id`
		vars["workspace_id"] = workspaceID
	}
	query += notArchivedClause + ` GROUP ALL;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	total, _ := intValue(rows[0]["total"])
	return total, nil
}

func (s *Service) missingEmbeddingStatus(ctx context.Context, orgID, projectID, workspaceID string) (bool, string) {
	st, err := s.requireStore()
	if err != nil {
		return true, "vector search degraded: unable to verify embedding status"
	}
	query := `SELECT count() AS total FROM memory_chunk
		WHERE org_id = $org_id AND project_id = $project_id AND embedding_status != 'ready'`
	vars := map[string]any{"org_id": orgID, "project_id": projectID}
	if workspaceID != "" {
		query += ` AND workspace_id = $workspace_id`
		vars["workspace_id"] = workspaceID
	}
	query += notArchivedClause + ` GROUP ALL;`
	rows, err := queryRows(ctx, st, query, vars)
	if err != nil {
		return true, "vector search degraded: unable to verify embedding status"
	}
	if len(rows) == 0 {
		return false, ""
	}
	total, _ := intValue(rows[0]["total"])
	if total > 0 {
		return true, "vector search degraded: some chunks are missing embeddings"
	}
	return false, ""
}

func (s *Service) vectorSearch(ctx context.Context, orgID, projectID, workspaceID string, queryEmbedding []float64, terms []string, limit int) ([]SearchHit, error) {
	st, err := s.requireStore()
	if err != nil {
		return nil, err
	}
	k := limit
	if k < 16 {
		k = 16
	}
	if k > maxVectorOverK {
		k = maxVectorOverK
	}
	var candidates []vectorCandidate
	for {
		ef := vectorKNNEF
		if k*2 > ef {
			ef = k * 2
		}
		query := fmt.Sprintf(`SELECT chunk_id, memory_id, memory_key, revision_seq, revision_hash,
				chunk_index, text, vector::distance::knn() AS dist
			FROM memory_chunk_vector
			WHERE org_id = $org_id AND project_id = $project_id`)
		vars := map[string]any{
			"org_id":     orgID,
			"project_id": projectID,
			"qvec":       queryEmbedding,
			"limit":      limit,
		}
		if workspaceID != "" {
			query += ` AND workspace_id = $workspace_id`
			vars["workspace_id"] = workspaceID
		}
		query += notArchivedClause
		query += fmt.Sprintf(` AND embedding <|%d,%d|> $qvec ORDER BY dist ASC LIMIT $limit;`, k, ef)

		rows, err := queryRows(ctx, st, query, vars)
		if err != nil {
			return nil, fmt.Errorf("retrieval: vector search: %w", err)
		}
		candidates = make([]vectorCandidate, 0, len(rows))
		for _, row := range rows {
			dist, ok := floatValue(row["dist"])
			if !ok {
				return nil, fmt.Errorf("retrieval: decode vector distance: unexpected %T", row["dist"])
			}
			rev, _ := intValue(row["revision_seq"])
			idx, _ := intValue(row["chunk_index"])
			candidates = append(candidates, vectorCandidate{
				chunkID:      stringValue(row["chunk_id"]),
				memoryID:     stringValue(row["memory_id"]),
				memoryKey:    stringValue(row["memory_key"]),
				revisionSeq:  rev,
				revisionHash: stringValue(row["revision_hash"]),
				chunkIndex:   idx,
				text:         stringValue(row["text"]),
				dist:         dist,
			})
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].dist != candidates[j].dist {
				return candidates[i].dist < candidates[j].dist
			}
			return candidates[i].chunkID < candidates[j].chunkID
		})
		if len(candidates) > limit {
			candidates = candidates[:limit]
		}
		if len(candidates) >= limit || k >= maxVectorOverK {
			break
		}
		total, countErr := s.countScopedVectors(ctx, st, orgID, projectID, workspaceID)
		if countErr != nil {
			return nil, fmt.Errorf("retrieval: count vectors: %w", countErr)
		}
		if total <= len(candidates) {
			break
		}
		k *= 4
		if k > maxVectorOverK {
			k = maxVectorOverK
		}
	}
	if len(candidates) == 0 {
		return []SearchHit{}, nil
	}

	needHydrate := false
	for _, c := range candidates {
		if c.text == "" {
			needHydrate = true
			break
		}
	}
	if !needHydrate {
		hits := make([]SearchHit, 0, len(candidates))
		for _, c := range candidates {
			rank := len(hits) + 1
			hits = append(hits, SearchHit{
				ChunkID:      c.chunkID,
				MemoryID:     c.memoryID,
				MemoryKey:    c.memoryKey,
				RevisionSeq:  c.revisionSeq,
				RevisionHash: c.revisionHash,
				ChunkIndex:   c.chunkIndex,
				Text:         c.text,
				Snippet:      buildSnippet(c.text, terms, maxSnippetRunes),
				Score:        1.0 / (1.0 + c.dist),
				VectorRank:   &rank,
			})
		}
		return hits, nil
	}

	ids := make([]string, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.chunkID)
	}
	hydrateQuery := `SELECT ` + chunkProjection + ` FROM memory_chunk
		WHERE org_id = $org_id AND project_id = $project_id`
	hydrateVars := map[string]any{
		"org_id":     orgID,
		"project_id": projectID,
		"chunk_ids":  ids,
	}
	if workspaceID != "" {
		hydrateQuery += ` AND workspace_id = $workspace_id`
		hydrateVars["workspace_id"] = workspaceID
	}
	hydrateQuery += notArchivedClause
	hydrateQuery += ` AND record::id(id) IN $chunk_ids;`
	chunkRows, err := queryRows(ctx, st, hydrateQuery, hydrateVars)
	if err != nil {
		return nil, fmt.Errorf("retrieval: hydrate vector hits: %w", err)
	}
	byID := make(map[string]Chunk, len(chunkRows))
	for _, row := range chunkRows {
		chunk, err := decodeChunk(row)
		if err != nil {
			return nil, err
		}
		byID[chunk.ID] = chunk
	}

	hits := make([]SearchHit, 0, len(candidates))
	for _, c := range candidates {
		chunk, ok := byID[c.chunkID]
		if !ok {
			continue
		}
		rank := len(hits) + 1
		hits = append(hits, SearchHit{
			ChunkID:      chunk.ID,
			MemoryID:     chunk.MemoryID,
			MemoryKey:    chunk.MemoryKey,
			RevisionSeq:  chunk.RevisionSeq,
			RevisionHash: chunk.RevisionHash,
			ChunkIndex:   chunk.ChunkIndex,
			Text:         chunk.Text,
			Snippet:      buildSnippet(chunk.Text, terms, maxSnippetRunes),
			Score:        1.0 / (1.0 + c.dist),
			VectorRank:   &rank,
		})
	}
	return hits, nil
}

type rrfEntry struct {
	hit     SearchHit
	score   float64
	lexRank *int
	vecRank *int
}

// finalizeHits applies deterministic metadata navigation ranking and removes
// duplicate chunks from the same memory, preserving the best ranked hit per
// memory key. The RRF score is kept as computed; key-match boosts affect only
// the final ordering.
func finalizeHits(hits []SearchHit, terms []string, limit int) []SearchHit {
	type rankedHit struct {
		hit       SearchHit
		rankScore float64
	}
	ranked := make([]rankedHit, len(hits))
	for i, hit := range hits {
		keyLower := strings.ToLower(hit.MemoryKey)
		matches := 0
		seenTerms := make(map[string]struct{}, len(terms))
		for _, term := range terms {
			if len(term) < 3 {
				continue
			}
			if _, ok := seenTerms[term]; ok {
				continue
			}
			seenTerms[term] = struct{}{}
			if strings.Contains(keyLower, term) {
				matches++
			}
		}
		if matches > 3 {
			matches = 3
		}
		ranked[i] = rankedHit{hit: hit, rankScore: hit.Score * (1 + 0.25*float64(matches))}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].rankScore != ranked[j].rankScore {
			return ranked[i].rankScore > ranked[j].rankScore
		}
		return ranked[i].hit.ChunkID < ranked[j].hit.ChunkID
	})
	seenMemory := make(map[string]struct{}, len(ranked))
	seenContent := make(map[[32]byte]string, len(ranked))
	out := make([]SearchHit, 0, limit)
	for _, item := range ranked {
		if _, dup := seenMemory[item.hit.MemoryID]; dup {
			continue
		}
		if text := strings.TrimSpace(item.hit.Text); text != "" {
			digest := sha256.Sum256([]byte(text))
			if existingKey, dup := seenContent[digest]; dup && existingKey != item.hit.MemoryKey {
				continue
			}
			seenContent[digest] = item.hit.MemoryKey
		}
		seenMemory[item.hit.MemoryID] = struct{}{}
		out = append(out, item.hit)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func fuseRRF(lexicalHits, vectorHits []SearchHit, limit int) []SearchHit {
	entries := make(map[string]*rrfEntry, len(lexicalHits)+len(vectorHits))
	order := make([]string, 0, len(lexicalHits)+len(vectorHits))
	get := func(hit SearchHit) *rrfEntry {
		if entry, ok := entries[hit.ChunkID]; ok {
			return entry
		}
		entry := &rrfEntry{hit: hit}
		entries[hit.ChunkID] = entry
		order = append(order, hit.ChunkID)
		return entry
	}
	for i, hit := range lexicalHits {
		rank := i + 1
		if hit.LexicalRank != nil {
			rank = *hit.LexicalRank
		}
		entry := get(hit)
		r := rank
		entry.lexRank = &r
		entry.score += rrfWeightText / (rrfK + float64(rank))
	}
	for i, hit := range vectorHits {
		rank := i + 1
		if hit.VectorRank != nil {
			rank = *hit.VectorRank
		}
		entry := get(hit)
		r := rank
		entry.vecRank = &r
		entry.score += rrfWeightVec / (rrfK + float64(rank))
	}

	out := make([]SearchHit, 0, len(order))
	for _, id := range order {
		entry := entries[id]
		hit := entry.hit
		hit.Score = entry.score
		hit.LexicalRank = entry.lexRank
		hit.VectorRank = entry.vecRank
		out = append(out, hit)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ChunkID < out[j].ChunkID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []SearchHit{}
	}
	return out
}
