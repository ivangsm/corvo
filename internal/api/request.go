package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
)

const maxJSONBodyBytes = 1 << 20

const bearerPrefix = "Bearer "

// decodeJSONBody strictly decodes a single JSON value from r.Body into dst.
// Bodies are capped at 1 MiB, unknown fields are rejected, and empty, malformed
// or trailing data is reported as an invalid-argument error.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return apperr.Invalid("request body is required and must be a JSON object")
	}
	limited := http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeJSONError(err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return apperr.Invalid("request body must contain a single JSON object with no trailing data")
		}
		return decodeJSONError(err)
	}
	return nil
}

// decodeOptionalJSONBody strictly decodes a single JSON value from r.Body into
// dst, treating a nil or empty body as an absent value. Non-empty bodies obey
// the same 1 MiB cap, unknown-field rejection, and trailing-data rules as
// decodeJSONBody.
func decodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	limited := http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return decodeJSONError(err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeJSONError(err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return apperr.Invalid("request body must contain a single JSON object with no trailing data")
		}
		return decodeJSONError(err)
	}
	return nil
}

func decodeJSONError(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return apperr.Invalid(fmt.Sprintf("request body must be at most %d bytes", maxJSONBodyBytes))
	}
	if errors.Is(err, io.EOF) {
		return apperr.Invalid("request body must contain a JSON object")
	}
	return apperr.Invalid("invalid request body: " + err.Error())
}

// parseOptionalTimestamp parses an optional RFC3339 timestamp field. A nil
// pointer means the field was omitted; a provided empty or malformed value is
// an invalid-argument error.
func parseOptionalTimestamp(field string, raw *string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	if strings.TrimSpace(*raw) == "" {
		return nil, apperr.Invalid(field + " must not be empty")
	}
	parsed, err := time.Parse(time.RFC3339Nano, *raw)
	if err != nil {
		return nil, apperr.Invalid(field + " must be an RFC3339 timestamp")
	}
	return &parsed, nil
}

// parseLeaseTTLSeconds converts a positive seconds count to a duration within
// the work service's 24h maximum.
func parseLeaseTTLSeconds(field string, seconds int) (time.Duration, error) {
	if seconds <= 0 {
		return 0, apperr.Invalid(field + " must be positive")
	}
	if seconds > int((24*time.Hour)/time.Second) {
		return 0, apperr.Invalid(field + " must be at most 24h")
	}
	return time.Duration(seconds) * time.Second, nil
}

func requireAuthContext(w http.ResponseWriter, r *http.Request) (authContext, bool) {
	ac, ok := authFromContext(r.Context())
	if !ok {
		httpapi.WriteError(w, r, apperr.Unauthenticated("missing authenticated principal"))
		return authContext{}, false
	}
	return ac, true
}

// bearerToken extracts a token from the single Authorization header. The
// scheme must be exactly "Bearer " with a single separating space and the
// token must not contain whitespace or control characters.
func bearerToken(h http.Header) (string, bool) {
	values := h.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	value := values[0]
	if !strings.HasPrefix(value, bearerPrefix) {
		return "", false
	}
	token := value[len(bearerPrefix):]
	if token == "" {
		return "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c <= ' ' || c == 0x7f {
			return "", false
		}
	}
	return token, true
}

type authContextKey struct{}

type authContext struct {
	auth      identity.Authenticated
	actor     events.Actor
	meta      events.Meta
	viaCookie bool
}

func withAuthContext(ctx context.Context, ac authContext) context.Context {
	return context.WithValue(ctx, authContextKey{}, ac)
}

func authFromContext(ctx context.Context) (authContext, bool) {
	ac, ok := ctx.Value(authContextKey{}).(authContext)
	return ac, ok
}

func requestMeta(r *http.Request) events.Meta {
	meta := events.Meta{RequestID: httpapi.RequestID(r.Context())}
	if r != nil {
		meta.TraceID = traceIDFromHeader(r.Header.Get("traceparent"))
	}
	return meta
}

// traceIDFromHeader parses a W3C Trace Context traceparent header and returns
// its 32-hex-character trace ID when the header is structurally valid. Invalid
// or absent headers yield an empty trace ID without affecting request IDs.
func traceIDFromHeader(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) != 55 {
		return ""
	}
	parts := strings.Split(raw, "-")
	if len(parts) != 4 {
		return ""
	}
	version, traceID, spanID, flags := parts[0], parts[1], parts[2], parts[3]
	if len(version) != 2 || len(traceID) != 32 || len(spanID) != 16 || len(flags) != 2 {
		return ""
	}
	if !isLowerHex(version) || !isLowerHex(traceID) || !isLowerHex(spanID) || !isLowerHex(flags) {
		return ""
	}
	if version == "ff" {
		return ""
	}
	if version == "00" {
		// Version 00 is strictly 55 characters; extra fields are not allowed.
		if len(raw) != 55 {
			return ""
		}
	}
	if traceID == "00000000000000000000000000000000" || spanID == "0000000000000000" {
		return ""
	}
	return traceID
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}
