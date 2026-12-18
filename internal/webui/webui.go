// Package webui serves the embedded Corvo single-page application panel.
package webui

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

const (
	// BasePath is the URL prefix under which the SPA is served.
	BasePath = "/app/"
	appRoot  = "/app"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the embedded SPA build under /app/. Request paths retain the
// /app prefix; mount it on the "GET /app/" and "GET /app" patterns without
// stripping the prefix.
type Handler struct {
	dist  fs.FS
	index []byte
}

// New returns a Handler backed by the embedded dist directory. It fails if
// the embedded build does not contain index.html.
func New() (*Handler, error) {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil, fmt.Errorf("webui: locate embedded dist: %w", err)
	}
	return newHandler(sub)
}

func newHandler(dist fs.FS) (*Handler, error) {
	if dist == nil {
		return nil, errors.New("webui: dist filesystem is nil")
	}
	index, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		return nil, fmt.Errorf("webui: read index.html: %w", err)
	}
	return &Handler{dist: dist, index: index}, nil
}

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	requestPath := r.URL.Path
	if requestPath == appRoot {
		target := BasePath
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return
	}
	if !strings.HasPrefix(requestPath, BasePath) {
		http.NotFound(w, r)
		return
	}

	rel := strings.TrimPrefix(requestPath, BasePath)
	if !validRelPath(rel) {
		http.NotFound(w, r)
		return
	}
	if rel == "" {
		h.serveIndex(w, r)
		return
	}

	info, err := fs.Stat(h.dist, rel)
	if err == nil {
		if info.IsDir() {
			http.NotFound(w, r)
			return
		}
		h.serveFile(w, r, rel)
		return
	}
	if !errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(rel, "assets/") || path.Ext(path.Base(rel)) != "" {
		http.NotFound(w, r)
		return
	}
	// Unknown extensionless paths under /app/ are client-side SPA routes.
	h.serveIndex(w, r)
}

func validRelPath(rel string) bool {
	if rel == "" {
		return true
	}
	if strings.HasPrefix(rel, "/") {
		return false
	}
	for _, segment := range strings.Split(rel, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		if strings.ContainsRune(segment, '\\') || strings.IndexByte(segment, 0) >= 0 {
			return false
		}
	}
	return true
}

func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	writeBody(w, r, h.index)
}

func (h *Handler) serveFile(w http.ResponseWriter, r *http.Request, rel string) {
	content, err := fs.ReadFile(h.dist, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType(rel, content))
	if strings.HasPrefix(rel, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	writeBody(w, r, content)
}

func writeBody(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".ttf":         "font/ttf",
	".otf":         "font/otf",
	".txt":         "text/plain; charset=utf-8",
	".wasm":        "application/wasm",
	".webmanifest": "application/manifest+json",
}

func contentType(name string, content []byte) string {
	ext := strings.ToLower(path.Ext(name))
	if ct, ok := contentTypes[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return http.DetectContentType(content)
}
