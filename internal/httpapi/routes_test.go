package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestRegisterRoutes(t *testing.T) {
	var sawRequestID string
	called := false
	h := New(Options{
		RegisterRoutes: func(mux *http.ServeMux) {
			called = true
			mux.HandleFunc("POST /v1/things/{thing_id}", func(w http.ResponseWriter, r *http.Request) {
				sawRequestID = RequestID(r.Context())
				WriteJSON(w, http.StatusCreated, map[string]string{"id": r.PathValue("thing_id")})
			})
		},
	})
	if !called {
		t.Fatal("RegisterRoutes was not called")
	}

	rec := serve(h, http.MethodPost, "/v1/things/t_123", map[string]string{HeaderRequestID: "req-route-1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if sawRequestID != "req-route-1" {
		t.Fatalf("RequestID(ctx) = %q, want req-route-1", sawRequestID)
	}
	if !strings.Contains(rec.Body.String(), `"id":"t_123"`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if rec.Header().Get(HeaderRequestID) != "req-route-1" {
		t.Fatalf("request id header = %q", rec.Header().Get(HeaderRequestID))
	}

	t.Run("method mismatch is JSON envelope with Allow", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/v1/things/t_123", map[string]string{HeaderRequestID: "req-route-2"})
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405; body=%s", rec.Code, rec.Body.String())
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != codeMethodNotAllowed {
			t.Fatalf("code = %q, want %q", env.Error.Code, codeMethodNotAllowed)
		}
		if env.Error.RequestID != "req-route-2" || rec.Header().Get(HeaderRequestID) != "req-route-2" {
			t.Fatalf("request id mismatch: header=%q body=%q", rec.Header().Get(HeaderRequestID), env.Error.RequestID)
		}
		if allow := rec.Header().Get("Allow"); allow != "POST" {
			t.Fatalf("Allow = %q, want POST", allow)
		}
	})

	t.Run("unknown route remains JSON 404", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/v1/unknown", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		env := decodeEnvelope(t, rec)
		if env.Error.Code != string(apperr.CodeNotFound) {
			t.Fatalf("code = %q, want not_found", env.Error.Code)
		}
	})

	t.Run("built-in routes stay available", func(t *testing.T) {
		rec := serve(h, http.MethodGet, "/healthz", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}
