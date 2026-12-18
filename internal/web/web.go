// Package web implements Corvo's server-rendered human web panel. Pages are
// rendered with html/template using embedded templates and CSS, authenticate
// humans through API tokens backed by the identity service, and mutate state
// exclusively through Corvo's shared domain services.
package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/auditview"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/governance"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/identity"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/memory"
	"github.com/ivangsm/corvo/internal/retrieval"
	"github.com/ivangsm/corvo/internal/work"
)

const (
	sessionCookieName = "corvo_session"
	defaultSessionTTL = 12 * time.Hour
	maxFormBodyBytes  = 1 << 20
	tokenResultTTL    = 2 * time.Minute
)

// Deps supplies the domain services and optional test hooks for the web panel.
type Deps struct {
	Identity   *identity.Service
	Memory     *memory.Service
	Retrieval  *retrieval.Service
	Work       *work.Service
	Governance *governance.Service
	Learning   *learning.Service
	Audit      *auditview.Service
	// SessionTTL bounds the lifetime of in-memory login sessions. Non-positive
	// values select the 12h default.
	SessionTTL time.Duration
	// Now supplies the current time for session and one-time result expiry.
	// Nil selects time.Now.
	Now func() time.Time
	// TrustProxy enables trusting X-Forwarded-Proto from a reverse proxy in
	// front of the panel when deciding whether the session cookie is Secure.
	// Leave false when the server is directly reachable to avoid spoofing.
	TrustProxy bool
}

// Handler serves the server-rendered web panel routes.
type Handler struct {
	deps         Deps
	sessions     *sessionStore
	tokenResults *tokenResultStore
}

type session struct {
	ID           string
	Principal    identity.Principal
	AgentProfile *identity.AgentProfile
	Token        identity.TokenMetadata
	OrgID        string
	Role         string
	CSRF         string
	ExpiresAt    time.Time
	flash        []flashMessage
}

type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]*session
}

func newSessionStore() *sessionStore {
	return &sessionStore{sessions: make(map[string]*session)}
}

func (st *sessionStore) cleanupLocked(now time.Time) {
	for id, sess := range st.sessions {
		if !now.Before(sess.ExpiresAt) {
			delete(st.sessions, id)
		}
	}
}

func (st *sessionStore) create(auth identity.Authenticated, csrf string, now time.Time, ttl time.Duration) (*session, error) {
	idValue, err := generateSessionID()
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(ttl)
	sess := &session{
		ID:           idValue,
		Principal:    auth.Principal,
		AgentProfile: auth.AgentProfile,
		Token:        auth.Token,
		OrgID:        auth.Principal.OrgID,
		Role:         auth.Principal.Role,
		CSRF:         csrf,
		ExpiresAt:    expiresAt,
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.cleanupLocked(now)
	st.sessions[idValue] = sess
	return sess, nil
}

func (st *sessionStore) get(idValue string, now time.Time) (*session, bool) {
	if idValue == "" {
		return nil, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.cleanupLocked(now)
	sess, ok := st.sessions[idValue]
	if !ok {
		return nil, false
	}
	if !now.Before(sess.ExpiresAt) {
		delete(st.sessions, idValue)
		return nil, false
	}
	return sess, true
}

func (st *sessionStore) delete(idValue string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.sessions, idValue)
}

func (st *sessionStore) addFlash(idValue, kind, message string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	sess, ok := st.sessions[idValue]
	if !ok || !now.Before(sess.ExpiresAt) {
		return
	}
	if len(sess.flash) >= 8 {
		sess.flash = sess.flash[len(sess.flash)-7:]
	}
	sess.flash = append(sess.flash, flashMessage{Kind: kind, Message: message})
}

func (st *sessionStore) popFlashes(idValue string, now time.Time) []flashMessage {
	st.mu.Lock()
	defer st.mu.Unlock()
	sess, ok := st.sessions[idValue]
	if !ok || !now.Before(sess.ExpiresAt) {
		return nil
	}
	if len(sess.flash) == 0 {
		return nil
	}
	out := make([]flashMessage, len(sess.flash))
	copy(out, sess.flash)
	sess.flash = nil
	return out
}

type tokenResult struct {
	sessionID string
	issued    identity.IssuedToken
	expiresAt time.Time
}

type tokenResultStore struct {
	mu    sync.Mutex
	items map[string]tokenResult
}

func newTokenResultStore() *tokenResultStore {
	return &tokenResultStore{items: make(map[string]tokenResult)}
}

func (st *tokenResultStore) cleanupLocked(now time.Time) {
	for key, item := range st.items {
		if !now.Before(item.expiresAt) {
			delete(st.items, key)
		}
	}
}

func (st *tokenResultStore) put(sessionID string, issued identity.IssuedToken, now time.Time) (string, error) {
	base, err := id.New("tkr")
	if err != nil {
		return "", err
	}
	extra, err := randomHex(16)
	if err != nil {
		return "", err
	}
	key := base + "_" + extra
	st.mu.Lock()
	defer st.mu.Unlock()
	st.cleanupLocked(now)
	st.items[key] = tokenResult{
		sessionID: sessionID,
		issued:    issued,
		expiresAt: now.Add(tokenResultTTL),
	}
	return key, nil
}

func (st *tokenResultStore) take(sessionID, key string, now time.Time) (identity.IssuedToken, bool) {
	if key == "" {
		return identity.IssuedToken{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.cleanupLocked(now)
	item, ok := st.items[key]
	if !ok {
		return identity.IssuedToken{}, false
	}
	if item.sessionID != sessionID {
		return identity.IssuedToken{}, false
	}
	delete(st.items, key)
	if !now.Before(item.expiresAt) {
		return identity.IssuedToken{}, false
	}
	return item.issued, true
}

func (st *tokenResultStore) deleteSession(sessionID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for key, item := range st.items {
		if item.sessionID == sessionID {
			delete(st.items, key)
		}
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func generateSessionID() (string, error) {
	base, err := id.New("ses")
	if err != nil {
		return "", err
	}
	extra, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return base + "_" + extra, nil
}

// New returns a web panel handler backed by deps.
func New(deps Deps) *Handler {
	return &Handler{
		deps:         deps,
		sessions:     newSessionStore(),
		tokenResults: newTokenResultStore(),
	}
}

func (h *Handler) now() time.Time {
	now := time.Now
	if h.deps.Now != nil {
		now = h.deps.Now
	}
	return now().UTC()
}

func (h *Handler) sessionTTL() time.Duration {
	if h.deps.SessionTTL > 0 {
		return h.deps.SessionTTL
	}
	return defaultSessionTTL
}

// RegisterRoutes mounts the panel's routes on mux. Panel routes live under
// /login, /logout and /panel and never collide with /healthz, /readyz or /v1/*.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /panel/assets/app.css", h.handleCSS)

	mux.HandleFunc("GET /login", h.wrap(h.handleLoginGet))
	mux.HandleFunc("POST /login", h.wrap(h.handleLoginPost))
	mux.HandleFunc("POST /logout", h.wrap(h.handleLogout))
	mux.HandleFunc("GET /panel", h.wrap(h.handleDashboard))

	mux.HandleFunc("GET /panel/board", h.wrap(h.handleBoard))
	mux.HandleFunc("POST /panel/tasks/create", h.wrap(h.handleTaskCreate))
	mux.HandleFunc("GET /panel/tasks/{task_id}", h.wrap(h.handleTaskDetail))
	mux.HandleFunc("POST /panel/tasks/{task_id}/claim", h.wrap(h.handleTaskClaim))
	mux.HandleFunc("POST /panel/tasks/{task_id}/lease/renew", h.wrap(h.handleLeaseRenew))
	mux.HandleFunc("POST /panel/tasks/{task_id}/transition", h.wrap(h.handleTaskTransition))
	mux.HandleFunc("POST /panel/tasks/{task_id}/handoff", h.wrap(h.handleTaskHandoff))
	mux.HandleFunc("POST /panel/tasks/{task_id}/time-entry", h.wrap(h.handleTimeEntryAdd))
	mux.HandleFunc("POST /panel/tasks/{task_id}/timer/start", h.wrap(h.handleTimerStart))
	mux.HandleFunc("POST /panel/tasks/{task_id}/timer/stop", h.wrap(h.handleTimerStop))

	mux.HandleFunc("GET /panel/memory", h.wrap(h.handleMemoryList))
	mux.HandleFunc("GET /panel/memory/view", h.wrap(h.handleMemoryView))
	mux.HandleFunc("POST /panel/memory/archive", h.wrap(h.handleMemoryArchive))
	mux.HandleFunc("POST /panel/memory/restore", h.wrap(h.handleMemoryRestore))
	mux.HandleFunc("POST /panel/memory/index", h.wrap(h.handleMemoryIndex))

	mux.HandleFunc("GET /panel/audit", h.wrap(h.handleAudit))
	mux.HandleFunc("POST /panel/audit/verify", h.wrap(h.handleAuditVerify))
	mux.HandleFunc("GET /panel/outbox", h.wrap(h.handleOutbox))

	mux.HandleFunc("GET /panel/queues", h.wrap(h.handleQueues))
	mux.HandleFunc("POST /panel/conflicts/{conflict_id}/resolve", h.wrap(h.handleConflictResolve))
	mux.HandleFunc("POST /panel/confirmations/{confirmation_id}/decide", h.wrap(h.handleConfirmationDecide))
	mux.HandleFunc("POST /panel/confirmations/{confirmation_id}/review", h.wrap(h.handleConfirmationReview))
	mux.HandleFunc("POST /panel/lessons/{lesson_id}/review", h.wrap(h.handleLessonReview))
	mux.HandleFunc("POST /panel/lessons/{lesson_id}/retire", h.wrap(h.handleLessonRetire))

	mux.HandleFunc("GET /panel/settings", h.wrap(h.handleSettings))
	mux.HandleFunc("POST /panel/workspaces", h.wrap(h.handleWorkspaceCreate))
	mux.HandleFunc("POST /panel/projects", h.wrap(h.handleProjectCreate))
	mux.HandleFunc("POST /panel/tokens/issue", h.wrap(h.handleTokenIssue))
	mux.HandleFunc("GET /panel/tokens/issued", h.wrap(h.handleTokenIssued))
	mux.HandleFunc("POST /panel/tokens/{token_id}/revoke", h.wrap(h.handleTokenRevoke))
}

func (h *Handler) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func actorFromSession(sess *session) events.Actor {
	return events.Actor{
		PrincipalID: sess.Principal.ID,
		OrgID:       sess.OrgID,
		Kind:        sess.Principal.Kind,
		Role:        sess.Role,
	}
}

func requestID(r *http.Request) string {
	if r == nil {
		return ""
	}
	if rid := httpapi.RequestID(r.Context()); rid != "" {
		return rid
	}
	if generated, err := id.New(id.PrefixRequest); err == nil {
		return generated
	}
	return "req_web"
}

func requestMeta(r *http.Request) events.Meta {
	return events.Meta{RequestID: requestID(r)}
}

func (h *Handler) currentSession(r *http.Request) (*session, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, false
	}
	return h.sessions.get(cookie.Value, h.now())
}

func (h *Handler) revalidateSession(ctx context.Context, sess *session) bool {
	if h.deps.Identity == nil || sess == nil {
		return false
	}
	_, err := h.deps.Identity.RevalidateToken(ctx, sess.Token.ID, sess.OrgID)
	return err == nil
}

func (h *Handler) requireSession(w http.ResponseWriter, r *http.Request) (*session, bool) {
	sess, ok := h.currentSession(r)
	if !ok {
		h.clearSessionCookie(w, r)
		redirectSeeOther(w, "/login")
		return nil, false
	}
	if !h.revalidateSession(r.Context(), sess) {
		h.sessions.delete(sess.ID)
		h.tokenResults.deleteSession(sess.ID)
		h.clearSessionCookie(w, r)
		redirectSeeOther(w, "/login")
		return nil, false
	}
	return sess, true
}

func (h *Handler) secureCookie(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if !h.deps.TrustProxy {
		return false
	}
	raw := r.Header.Get("X-Forwarded-Proto")
	if idx := strings.IndexByte(raw, ','); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.EqualFold(strings.TrimSpace(raw), "https")
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.secureCookie(r),
	})
}

func (h *Handler) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.secureCookie(r),
	})
}

func redirectSeeOther(w http.ResponseWriter, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusSeeOther)
}

func (h *Handler) redirectFlash(w http.ResponseWriter, _ *http.Request, sess *session, kind, message, location string) {
	if sess != nil {
		h.sessions.addFlash(sess.ID, kind, message, h.now())
	}
	redirectSeeOther(w, location)
}

func (h *Handler) renderUnavailable(w http.ResponseWriter, r *http.Request, sess *session, service string) {
	h.renderError(w, r, sess, http.StatusServiceUnavailable, "Service Unavailable", service+" service is unavailable.")
}

func (h *Handler) requireIdentity(w http.ResponseWriter, r *http.Request, sess *session) bool {
	if h.deps.Identity == nil {
		h.renderUnavailable(w, r, sess, "Identity")
		return false
	}
	return true
}

func parsePostForm(w http.ResponseWriter, r *http.Request) error {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	}
	return r.ParseForm()
}

func constantTimeEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

func (h *Handler) checkCSRF(w http.ResponseWriter, r *http.Request, sess *session) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		h.renderError(w, r, sess, http.StatusMethodNotAllowed, "Method Not Allowed", "This action requires POST.")
		return false
	}
	if err := parsePostForm(w, r); err != nil {
		h.renderError(w, r, sess, http.StatusBadRequest, "Bad Request", "The form could not be read.")
		return false
	}
	provided := r.PostFormValue("_csrf")
	if !constantTimeEqual(provided, sess.CSRF) {
		h.renderError(w, r, sess, http.StatusForbidden, "Forbidden", "Invalid or missing CSRF token.")
		return false
	}
	return true
}

func (h *Handler) beginAction(w http.ResponseWriter, r *http.Request) (*session, bool) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return nil, false
	}
	if !h.checkCSRF(w, r, sess) {
		return nil, false
	}
	return sess, true
}

func (h *Handler) resolveProject(ctx context.Context, sess *session, projectID string) (identity.Project, error) {
	if h.deps.Identity == nil {
		return identity.Project{}, apperr.Unavailable("identity service unavailable")
	}
	cleanID := strings.TrimSpace(projectID)
	if cleanID == "" {
		return identity.Project{}, apperr.Invalid("project_id is required")
	}
	project, err := h.deps.Identity.GetProject(ctx, actorFromSession(sess), sess.OrgID, cleanID)
	if err != nil {
		return identity.Project{}, err
	}
	if project.OrgID != sess.OrgID {
		return identity.Project{}, apperr.Forbidden("actor is not allowed to access this project")
	}
	return project, nil
}

func (h *Handler) resolveOptionalProject(ctx context.Context, sess *session, projectID string) (*identity.Project, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, nil
	}
	project, err := h.resolveProject(ctx, sess, projectID)
	if err != nil {
		return nil, err
	}
	return &project, nil
}

func actionErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	e := apperr.From(err)
	if e == nil || e.Code == apperr.CodeInternal || strings.TrimSpace(e.Message) == "" {
		return "The action could not be completed."
	}
	return e.Message
}

func (h *Handler) renderErr(w http.ResponseWriter, r *http.Request, sess *session, err error) {
	e := apperr.From(err)
	if e == nil {
		e = apperr.Internal("internal server error")
	}
	status := e.HTTPStatus()
	msg := e.Message
	if e.Code == apperr.CodeInternal {
		status = http.StatusInternalServerError
		msg = "An internal error occurred."
	}
	if strings.TrimSpace(msg) == "" {
		msg = http.StatusText(status)
	}
	heading := http.StatusText(status)
	if heading == "" {
		heading = "Error"
	}
	h.renderError(w, r, sess, status, heading, msg)
}

func withProjectQuery(path, projectID string) string {
	if projectID == "" {
		return path
	}
	return path + "?project_id=" + url.QueryEscape(projectID)
}

func boardURL(projectID string) string {
	return withProjectQuery("/panel/board", projectID)
}

func queuesURL(projectID string) string {
	return withProjectQuery("/panel/queues", projectID)
}

func memoryListURL(projectID string) string {
	return withProjectQuery("/panel/memory", projectID)
}

func settingsURL(projectID string) string {
	return withProjectQuery("/panel/settings", projectID)
}

func auditURL(projectID string) string {
	return withProjectQuery("/panel/audit", projectID)
}

func taskURL(taskID, projectID string) string {
	return "/panel/tasks/" + url.PathEscape(taskID) + "?" + url.Values{"project_id": {projectID}}.Encode()
}

func memoryViewURL(projectID, key string) string {
	if strings.TrimSpace(key) == "" {
		return memoryListURL(projectID)
	}
	v := url.Values{}
	v.Set("project_id", projectID)
	v.Set("key", key)
	return "/panel/memory/view?" + v.Encode()
}

func parseSeconds(raw string, defaultValue, max int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, errors.New("must be an integer number of seconds")
	}
	if value <= 0 {
		return 0, errors.New("must be positive")
	}
	if value > max {
		return 0, fmt.Errorf("must be at most %d seconds", max)
	}
	return value, nil
}

func parseLines(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}
