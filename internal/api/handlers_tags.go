package api

import (
	"net/http"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/work"
)

type createTaskTagRequest struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

type updateTaskTagRequest struct {
	Name  *string `json:"name,omitempty"`
	Color *string `json:"color,omitempty"`
}

func (s *server) handleListTaskTags(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	tags, err := s.work.ListTaskTags(r.Context(), ac.actor, ac.actor.OrgID, project.ID)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func (s *server) handleCreateTaskTag(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req createTaskTagRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	tag, err := s.work.CreateTaskTag(r.Context(), ac.actor, ac.meta, work.CreateTaskTagInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		Name:        req.Name,
		Color:       req.Color,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, tag)
}

func (s *server) handleUpdateTaskTag(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	var req updateTaskTagRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	tag, err := s.work.UpdateTaskTag(r.Context(), ac.actor, ac.meta, work.UpdateTaskTagInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TagID:       r.PathValue("tag_id"),
		Name:        req.Name,
		Color:       req.Color,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, tag)
}

func (s *server) handleDeleteTaskTag(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.work == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("work service unavailable"))
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if err := s.work.DeleteTaskTag(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, project.WorkspaceID, project.ID, r.PathValue("tag_id")); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
