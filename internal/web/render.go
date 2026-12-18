package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/identity"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/app.css
var appCSS []byte

var templateFuncs = template.FuncMap{
	"short":   shortHash,
	"deref":   derefString,
	"href":    hrefWithProject,
	"seconds": formatSeconds,
}

func shortHash(value string) string {
	if len(value) <= 12 {
		return value
	}
	return value[:12]
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func hrefWithProject(path, projectID string) string {
	if projectID == "" {
		return path
	}
	return path + "?project_id=" + url.QueryEscape(projectID)
}

func formatSeconds(total int) string {
	if total <= 0 {
		return "0s"
	}
	d := time.Duration(total) * time.Second
	h := int(d / time.Hour)
	d -= time.Duration(h) * time.Hour
	m := int(d / time.Minute)
	d -= time.Duration(m) * time.Minute
	s := int(d / time.Second)
	var b strings.Builder
	if h > 0 {
		fmt.Fprintf(&b, "%dh ", h)
	}
	if m > 0 {
		fmt.Fprintf(&b, "%dm ", m)
	}
	if s > 0 || b.Len() == 0 {
		fmt.Fprintf(&b, "%ds", s)
	}
	return strings.TrimSpace(b.String())
}

var pageTemplates = mustParseTemplates()

func mustParseTemplates() map[string]*template.Template {
	pages := []string{
		"login",
		"error",
		"dashboard",
		"board",
		"task",
		"memory_list",
		"memory_view",
		"audit",
		"outbox",
		"queues",
		"settings",
		"token_issued",
	}
	out := make(map[string]*template.Template, len(pages))
	for _, page := range pages {
		t, err := template.New("layouts").Funcs(templateFuncs).ParseFS(templateFS, "templates/layout.html", "templates/"+page+".html")
		if err != nil {
			panic(fmt.Sprintf("web: parse template %s: %v", page, err))
		}
		out[page] = t
	}
	return out
}

type flashMessage struct {
	Kind    string
	Message string
}

type pageBase struct {
	Title               string
	LoggedIn            bool
	PrincipalName       string
	PrincipalID         string
	OrgID               string
	Role                string
	Kind                string
	TokenLabel          string
	TokenHint           string
	AgentProvider       string
	AgentModel          string
	AgentExecutionMode  string
	CSRF                string
	ProjectID           string
	SelectedProjectName string
	Projects            []identity.Project
	Flashes             []flashMessage
	Nav                 string
	RequestID           string
}

func (h *Handler) baseFromSession(r *http.Request, sess *session, title, nav string) pageBase {
	base := pageBase{
		Title:     title,
		LoggedIn:  sess != nil,
		Nav:       nav,
		RequestID: requestID(r),
	}
	if sess == nil {
		return base
	}
	base.PrincipalName = sess.Principal.DisplayName
	base.PrincipalID = sess.Principal.ID
	base.OrgID = sess.OrgID
	base.Role = sess.Role
	base.Kind = sess.Principal.Kind
	base.TokenLabel = sess.Token.Label
	base.TokenHint = sess.Token.TokenHint
	base.CSRF = sess.CSRF
	if sess.AgentProfile != nil {
		base.AgentProvider = sess.AgentProfile.Provider
		base.AgentModel = sess.AgentProfile.Model
		base.AgentExecutionMode = derefString(sess.AgentProfile.ExecutionMode)
	}
	base.Flashes = h.sessions.popFlashes(sess.ID, h.now())
	return base
}

// buildBase builds the common page context and loads the organization's
// projects for the navigation selector. When project is non-nil it is used
// after the caller has validated it belongs to the session's organization.
func (h *Handler) buildBase(r *http.Request, sess *session, title, nav string, project *identity.Project) (pageBase, error) {
	base := h.baseFromSession(r, sess, title, nav)
	if h.deps.Identity == nil {
		return base, fmt.Errorf("identity unavailable")
	}
	projects, err := h.deps.Identity.ListProjects(r.Context(), actorFromSession(sess), sess.OrgID, "")
	if err != nil {
		return base, err
	}
	if projects == nil {
		projects = []identity.Project{}
	}
	base.Projects = projects
	if project != nil {
		base.ProjectID = project.ID
		base.SelectedProjectName = project.Name
	}
	return base, nil
}

type errorPage struct {
	pageBase
	StatusCode int
	Heading    string
	Message    string
}

type loginPage struct {
	pageBase
	ErrorMessage string
}

func (h *Handler) render(w http.ResponseWriter, _ *http.Request, status int, name string, data any) {
	tmpl, ok := pageTemplates[name]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		http.Error(w, "template render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) renderLogin(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	base := pageBase{Title: "Sign in", LoggedIn: false, RequestID: requestID(r)}
	h.render(w, r, status, "login", loginPage{pageBase: base, ErrorMessage: errMsg})
}

func (h *Handler) renderError(w http.ResponseWriter, r *http.Request, sess *session, status int, heading, message string) {
	base := h.baseFromSession(r, sess, heading, "")
	base.LoggedIn = sess != nil
	if heading == "" {
		heading = http.StatusText(status)
	}
	if heading == "" {
		heading = "Error"
	}
	h.render(w, r, status, "error", errorPage{
		pageBase:   base,
		StatusCode: status,
		Heading:    heading,
		Message:    message,
	})
}

func (h *Handler) handleCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(appCSS)
}
