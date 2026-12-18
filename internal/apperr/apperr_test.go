package apperr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestHTTPStatusesAndWrap(t *testing.T) {
	cases := []struct {
		err    *Error
		status int
		code   Code
	}{
		{Invalid("bad"), http.StatusBadRequest, CodeInvalidArgument},
		{Unauthenticated("no auth"), http.StatusUnauthorized, CodeUnauthenticated},
		{Forbidden("denied"), http.StatusForbidden, CodeForbidden},
		{NotFound("missing"), http.StatusNotFound, CodeNotFound},
		{Conflict("conflict"), http.StatusConflict, CodeConflict},
		{StaleRevision("stale"), http.StatusConflict, CodeStaleRevision},
		{ApprovalRequired("pending"), http.StatusAccepted, CodeApprovalNeeded},
		{Unavailable("down"), http.StatusServiceUnavailable, CodeUnavailable},
		{Internal("boom"), http.StatusInternalServerError, CodeInternal},
	}
	for _, tc := range cases {
		if got := tc.err.HTTPStatus(); got != tc.status {
			t.Fatalf("%s status=%d want=%d", tc.code, got, tc.status)
		}
		wrapped := fmt.Errorf("outer: %w", tc.err)
		got, ok := As(wrapped)
		if !ok || got.Code != tc.code {
			t.Fatalf("As failed for %s: %#v ok=%v", tc.code, got, ok)
		}
	}
}

func TestFromAndRetryable(t *testing.T) {
	cause := errors.New("db connection refused")
	e := From(cause)
	if e.Code != CodeInternal || e.Unwrap() == nil || e.HTTPStatus() != http.StatusInternalServerError {
		t.Fatalf("unexpected From: %#v", e)
	}
	conflict := Conflict("retry")
	if !conflict.Retryable {
		t.Fatalf("conflict should be retryable")
	}
	detail := conflict.WithDetails(map[string]any{"head": "abc"})
	if conflict.Details != nil || detail.Details["head"] != "abc" {
		t.Fatalf("WithDetails must copy")
	}
}
