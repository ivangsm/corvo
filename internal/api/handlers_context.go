package api

import (
	"net/http"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/contextpack"
	"github.com/ivangsm/corvo/internal/httpapi"
)

type contextBundleRequest struct {
	Query             string `json:"query,omitempty"`
	BudgetTokens      int    `json:"budget_tokens,omitempty"`
	MaxMemorySnippets int    `json:"max_memory_snippets,omitempty"`
	ResponseFormat    string `json:"response_format,omitempty"`
}

func (s *server) handleContextBundle(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.context == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("context service unavailable"))
		return
	}
	var req contextBundleRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if req.BudgetTokens < 0 {
		httpapi.WriteError(w, r, apperr.Invalid("budget_tokens must not be negative"))
		return
	}
	if req.MaxMemorySnippets < 0 {
		httpapi.WriteError(w, r, apperr.Invalid("max_memory_snippets must not be negative"))
		return
	}
	format, err := contextpack.ParseResponseFormat(req.ResponseFormat)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	bundle, err := s.context.Build(r.Context(), ac.actor, ac.actor.OrgID, project.WorkspaceID, project.ID, req.Query, contextpack.Budget{
		TotalTokens:       req.BudgetTokens,
		MaxMemorySnippets: req.MaxMemorySnippets,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	response, err := contextpack.Render(bundle, format)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, response)
}
