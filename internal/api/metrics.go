package api

import (
	"net/http"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
)

func (s *server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if err := requireUnscopedToken(ac, "accessing metrics"); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if s.metrics == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("metrics unavailable"))
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	s.metrics.WritePrometheus(w)
}
