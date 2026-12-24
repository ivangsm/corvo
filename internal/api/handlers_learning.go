package api

import (
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/learning"
)

type recordCaptureRequest struct {
	Source   string         `json:"source"`
	Kind     string         `json:"kind"`
	Summary  string         `json:"summary"`
	Content  string         `json:"content"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type listCaptureEventsResponse struct {
	Events []learning.CaptureEvent `json:"events"`
	ListPage
}

type listMistakesResponse struct {
	Mistakes []learning.MistakeRecord `json:"mistakes"`
	ListPage
}

type listFeedbackResponse struct {
	Feedback []learning.FeedbackRecord `json:"feedback"`
	ListPage
}

type recordFeedbackRequest struct {
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Outcome    string `json:"outcome"`
	Note       string `json:"note"`
}

type recordMistakeRequest struct {
	TaskID            string `json:"task_id,omitempty"`
	RunID             string `json:"run_id,omitempty"`
	RootCause         string `json:"root_cause"`
	Correction        string `json:"correction"`
	RecurrenceTrigger string `json:"recurrence_trigger"`
	Verification      string `json:"verification"`
	Scope             string `json:"scope,omitempty"`
}

type updateMistakeStatusRequest struct {
	Status string `json:"status"`
}

type proposeLessonRequest struct {
	Title     string   `json:"title"`
	Rule      string   `json:"rule"`
	Condition string   `json:"condition"`
	Scope     string   `json:"scope,omitempty"`
	Evidence  []string `json:"evidence"`
	ExpiresAt *string  `json:"expires_at,omitempty"`
}

type reviewLessonRequest struct {
	Decision string `json:"decision"`
	Note     string `json:"note"`
}

type retireLessonRequest struct {
	Note string `json:"note"`
}

type listLessonsResponse struct {
	Lessons []learning.Lesson `json:"lessons"`
	ListPage
}

func (s *server) handleRecordCapture(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req recordCaptureRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	result, err := s.learning.RecordCapture(r.Context(), ac.actor, ac.meta, learning.RecordCaptureInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		Source:      req.Source,
		Kind:        req.Kind,
		Summary:     req.Summary,
		Content:     req.Content,
		Metadata:    req.Metadata,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	status := http.StatusCreated
	if result.Deduplicated {
		status = http.StatusOK
	}
	httpapi.WriteJSON(w, status, result)
}

func (s *server) handleListCaptureEvents(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit", "offset", "source", "kind", "status", "order")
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
	order := strings.TrimSpace(query["order"])
	if order == "" {
		order = "desc"
	}
	events, hasMore, err := s.learning.ListCaptureEventsPageFiltered(r.Context(), ac.actor, ac.actor.OrgID, project.ID, learning.CaptureFilter{
		Source: strings.TrimSpace(query["source"]),
		Kind:   strings.TrimSpace(query["kind"]),
		Status: strings.TrimSpace(query["status"]),
		Order:  order,
	}, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if events == nil {
		events = []learning.CaptureEvent{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listCaptureEventsResponse{Events: events, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleListMistakes(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit", "offset", "status")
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
	mistakes, hasMore, err := s.learning.ListMistakesPage(r.Context(), ac.actor, ac.actor.OrgID, project.ID, strings.TrimSpace(query["status"]), limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if mistakes == nil {
		mistakes = []learning.MistakeRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listMistakesResponse{Mistakes: mistakes, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleListFeedback(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	query, err := parseListQuery(r, "limit", "offset", "outcome")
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
	feedback, hasMore, err := s.learning.ListFeedbackPage(r.Context(), ac.actor, ac.actor.OrgID, project.ID, strings.TrimSpace(query["outcome"]), limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if feedback == nil {
		feedback = []learning.FeedbackRecord{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listFeedbackResponse{Feedback: feedback, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleRecordFeedback(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req recordFeedbackRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	record, err := s.learning.RecordFeedback(r.Context(), ac.actor, ac.meta, learning.RecordFeedbackInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		TargetType:  req.TargetType,
		TargetID:    req.TargetID,
		Outcome:     req.Outcome,
		Note:        req.Note,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, record)
}

func (s *server) handleRecordMistake(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req recordMistakeRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	record, err := s.learning.RecordMistake(r.Context(), ac.actor, ac.meta, learning.RecordMistakeInput{
		OrgID:             ac.actor.OrgID,
		WorkspaceID:       project.WorkspaceID,
		ProjectID:         project.ID,
		TaskID:            req.TaskID,
		RunID:             req.RunID,
		RootCause:         req.RootCause,
		Correction:        req.Correction,
		RecurrenceTrigger: req.RecurrenceTrigger,
		Verification:      req.Verification,
		Scope:             req.Scope,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, record)
}

func (s *server) handleUpdateMistakeStatus(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req updateMistakeStatusRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	record, err := s.learning.UpdateMistakeStatus(r.Context(), ac.actor, ac.meta, learning.UpdateMistakeStatusInput{
		OrgID:     ac.actor.OrgID,
		MistakeID: r.PathValue("mistake_id"),
		Status:    req.Status,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, record)
}

func (s *server) handleProposeLesson(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req proposeLessonRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	expiresAt, err := parseOptionalTimestamp("expires_at", req.ExpiresAt)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	project, err := s.resolveProject(r.Context(), ac.actor, r.PathValue("project_id"))
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	lesson, err := s.learning.ProposeLesson(r.Context(), ac.actor, ac.meta, learning.ProposeLessonInput{
		OrgID:       ac.actor.OrgID,
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
		Title:       req.Title,
		Rule:        req.Rule,
		Condition:   req.Condition,
		Scope:       req.Scope,
		Evidence:    req.Evidence,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, lesson)
}

func (s *server) handleReviewLesson(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req reviewLessonRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	lesson, err := s.learning.ReviewLesson(r.Context(), ac.actor, ac.meta, learning.ReviewLessonInput{
		OrgID:    ac.actor.OrgID,
		LessonID: r.PathValue("lesson_id"),
		Decision: req.Decision,
		Note:     req.Note,
	})
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, lesson)
}

func (s *server) handleListActiveLessons(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	query, err := parseListQuery(r, "workspace_id", "project_id", "limit", "offset")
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
	workspaceID := strings.TrimSpace(query["workspace_id"])
	projectID := strings.TrimSpace(query["project_id"])
	if ac.tokenScoped() {
		if err := s.checkScopedResourceScope(r.Context(), ac, workspaceID, projectID, false); err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
	}
	lessons, hasMore, err := s.learning.ListActiveLessonsPage(r.Context(), ac.actor, ac.actor.OrgID,
		workspaceID, projectID, limit, offset)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if lessons == nil {
		lessons = []learning.Lesson{}
	}
	httpapi.WriteJSON(w, http.StatusOK, listLessonsResponse{Lessons: lessons, ListPage: newListPage(limit, offset, hasMore)})
}

func (s *server) handleRetireLesson(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.learning == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("learning service unavailable"))
		return
	}
	var req retireLessonRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	lesson, err := s.learning.RetireLesson(r.Context(), ac.actor, ac.meta, ac.actor.OrgID,
		r.PathValue("lesson_id"), req.Note)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, lesson)
}
