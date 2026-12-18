package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/ivangsm/corvo/internal/apperr"
)

const (
	// HeaderRequestID is the HTTP header carrying the request correlation ID.
	HeaderRequestID = "X-Request-ID"
	// ContentTypeJSON is the Content-Type used by all HTTP API responses.
	ContentTypeJSON = "application/json"

	codeMethodNotAllowed = "method_not_allowed"
)

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details,omitempty"`
	Retryable bool           `json:"retryable"`
	RequestID string         `json:"request_id"`
}

// WriteJSON writes v as a JSON response with the given status code.
// It encodes v once and sets Content-Type to application/json. If v cannot be
// encoded, it writes a 500 internal error envelope instead of a partial body.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeErrorBody(w, http.StatusInternalServerError, errorBody{
			Code:      string(apperr.CodeInternal),
			Message:   "internal server error",
			Retryable: false,
		})
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	header := w.Header()
	header.Set("Content-Type", ContentTypeJSON)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// WriteError converts err to a Corvo error and writes the standardized JSON
// error envelope with its mapped HTTP status. Internal errors always use the
// generic message "internal server error" and never expose wrapped causes.
// A nil error is treated as an internal server error.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	e := apperr.From(err)
	if e == nil {
		e = apperr.Internal("internal server error")
	}
	msg := e.Message
	if e.Code == apperr.CodeInternal {
		msg = "internal server error"
	} else if msg == "" {
		msg = http.StatusText(e.HTTPStatus())
		if msg == "" {
			msg = "request failed"
		}
	}
	var rid string
	if r != nil {
		rid = RequestID(r.Context())
	}
	writeErrorBody(w, e.HTTPStatus(), errorBody{
		Code:      string(e.Code),
		Message:   msg,
		Details:   e.Details,
		Retryable: e.Retryable,
		RequestID: rid,
	})
}

func writeErrorBody(w http.ResponseWriter, status int, body errorBody) {
	WriteJSON(w, status, errorEnvelope{Error: body})
}

func writeErrorCode(w http.ResponseWriter, r *http.Request, status int, code string, retryable bool, message string) {
	writeErrorBody(w, status, errorBody{
		Code:      code,
		Message:   message,
		Retryable: retryable,
		RequestID: RequestID(r.Context()),
	})
}
