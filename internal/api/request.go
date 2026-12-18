package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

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
	auth  identity.Authenticated
	actor events.Actor
	meta  events.Meta
}

func withAuthContext(ctx context.Context, ac authContext) context.Context {
	return context.WithValue(ctx, authContextKey{}, ac)
}

func authFromContext(ctx context.Context) (authContext, bool) {
	ac, ok := ctx.Value(authContextKey{}).(authContext)
	return ac, ok
}

func requestMeta(r *http.Request) events.Meta {
	return events.Meta{RequestID: httpapi.RequestID(r.Context())}
}
