// Package apperr defines the stable error type and catalog shared by the Corvo server,
// HTTP API, CLI and MCP adapters.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Code is the stable machine-readable error code returned to clients.
type Code string

const (
	CodeInvalidArgument Code = "invalid_argument"
	CodeUnauthenticated Code = "unauthenticated"
	CodeForbidden       Code = "forbidden"
	CodeNotFound        Code = "not_found"
	CodeConflict        Code = "conflict"
	CodeStaleRevision   Code = "stale_revision"
	CodeApprovalNeeded  Code = "approval_required"
	CodeRateLimited     Code = "rate_limited"
	CodeUnavailable     Code = "unavailable"
	CodeInternal        Code = "internal"
)

// Error is a categorized Corvo error. Message is safe to show to a user or agent.
type Error struct {
	Code      Code           `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details,omitempty"`
	Retryable bool           `json:"retryable"`
	cause     error
	status    int
}

// New creates an error with the catalog status for code and a safe message.
func New(code Code, message string) *Error {
	return &Error{Code: code, Message: message, status: statusFor(code)}
}

// Invalid reports malformed input.
func Invalid(message string) *Error { return New(CodeInvalidArgument, message) }

// Unauthenticated reports a missing or invalid credential.
func Unauthenticated(message string) *Error { return New(CodeUnauthenticated, message) }

// Forbidden reports a denied operation.
func Forbidden(message string) *Error { return New(CodeForbidden, message) }

// NotFound reports a missing resource without leaking its existence across scopes.
func NotFound(message string) *Error { return New(CodeNotFound, message) }

// Conflict reports a state conflict that the caller can resolve by re-reading state.
func Conflict(message string) *Error { return New(CodeConflict, message).WithRetryable(true) }

// StaleRevision reports an optimistic concurrency check failure.
func StaleRevision(message string) *Error { return New(CodeStaleRevision, message) }

// ApprovalRequired reports that a destructive action needs an approval decision.
func ApprovalRequired(message string) *Error { return New(CodeApprovalNeeded, message) }

// Unavailable reports a temporary dependency failure.
func Unavailable(message string) *Error { return New(CodeUnavailable, message).WithRetryable(true) }

// RateLimited reports that a client exceeded its request rate quota.
func RateLimited(message string) *Error { return New(CodeRateLimited, message).WithRetryable(true) }

// Internal reports an unexpected server failure.
func Internal(message string) *Error { return New(CodeInternal, message) }

// Error implements error.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap exposes the wrapped cause for errors.Is/errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// HTTPStatus returns the HTTP status code associated with the error.
func (e *Error) HTTPStatus() int {
	if e == nil {
		return http.StatusInternalServerError
	}
	if e.status != 0 {
		return e.status
	}
	return statusFor(e.Code)
}

// WithDetails returns a copy carrying structured details.
func (e *Error) WithDetails(details map[string]any) *Error {
	cp := *e
	cp.Details = details
	return &cp
}

// WithRetryable returns a copy with the retryable flag set.
func (e *Error) WithRetryable(retryable bool) *Error {
	cp := *e
	cp.Retryable = retryable
	return &cp
}

// WithCause wraps an underlying error for logs. The cause is not serialized to clients.
func (e *Error) WithCause(err error) *Error {
	cp := *e
	cp.cause = err
	return &cp
}

// As extracts an *Error from err, including wrapped errors.
func As(err error) (*Error, bool) {
	var target *Error
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

// From converts any error into an *Error. Existing Corvo errors are returned unchanged.
func From(err error) *Error {
	if err == nil {
		return nil
	}
	if e, ok := As(err); ok {
		return e
	}
	return Internal("internal server error").WithCause(err)
}

// IsCode reports whether err is a Corvo error with the given code.
func IsCode(err error, code Code) bool {
	e, ok := As(err)
	return ok && e.Code == code
}

func statusFor(code Code) int {
	switch code {
	case CodeInvalidArgument:
		return http.StatusBadRequest
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodeForbidden:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict, CodeStaleRevision:
		return http.StatusConflict
	case CodeApprovalNeeded:
		return http.StatusAccepted
	case CodeRateLimited:
		return http.StatusTooManyRequests
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
