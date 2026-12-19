// Package client provides a typed HTTP client over Corvo's versioned API.
//
// Tokens are only ever sent in the Authorization header and are never included
// in URLs, errors, or logs.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/id"
)

const (
	// DefaultBaseURL is the default Corvo API base URL used by the CLI.
	DefaultBaseURL = "http://127.0.0.1:8080"
	// DefaultTimeout is the default HTTP client timeout.
	DefaultTimeout = 30 * time.Second
)

// Config configures a Client. BaseURL must be an http or https URL. When
// HTTPClient is nil, a client with DefaultTimeout is used.
type Config struct {
	BaseURL        string
	Token          string
	BootstrapToken string
	HTTPClient     *http.Client
}

// Client is a typed HTTP client for the Corvo API.
type Client struct {
	baseURL        string
	token          string
	bootstrapToken string
	httpClient     *http.Client
}

// APIError is the standardized Corvo error envelope returned by non-2xx
// responses.
type APIError struct {
	Code       string
	Message    string
	Details    map[string]any
	Retryable  bool
	RequestID  string
	StatusCode int
}

// Error implements error and includes code, message, request_id and status.
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	code := e.Code
	if code == "" {
		code = "http_error"
	}
	message := e.Message
	if message == "" {
		message = http.StatusText(e.StatusCode)
	}
	if message == "" {
		message = "request failed"
	}
	if e.RequestID != "" {
		return fmt.Sprintf("%s: %s (request_id=%s, status=%d)", code, message, e.RequestID, e.StatusCode)
	}
	return fmt.Sprintf("%s: %s (status=%d)", code, message, e.StatusCode)
}

type errorEnvelope struct {
	Error *errorBody `json:"error"`
}

type errorBody struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details"`
	Retryable bool           `json:"retryable"`
	RequestID string         `json:"request_id"`
}

type requestIDKey struct{}

// WithRequestID returns a context carrying a caller-supplied X-Request-ID.
// When absent or blank the client generates a new request ID for each request.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, requestID)
}

// New validates cfg and returns a Client.
func New(cfg Config) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("client: base URL is required")
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("client: invalid base URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("client: base URL scheme must be http or https")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("client: base URL must include a host")
	}
	if u.User != nil {
		return nil, fmt.Errorf("client: base URL must not include user information")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("client: base URL must not include a query or fragment")
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultTimeout}
	}
	return &Client{
		baseURL:        base,
		token:          cfg.Token,
		bootstrapToken: cfg.BootstrapToken,
		httpClient:     httpClient,
	}, nil
}

// Do sends an arbitrary JSON request using the configured API token and
// returns the raw response body for 2xx responses. A nil body sends no body.
// A 204 no-content response returns a nil slice and nil error.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	_, data, err := c.do(ctx, method, path, query, body, c.token)
	return data, err
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, token string) (int, []byte, error) {
	if ctx == nil {
		return 0, nil, fmt.Errorf("client: context is required")
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	if path == "" || !strings.HasPrefix(path, "/") {
		return 0, nil, fmt.Errorf("client: request path must start with '/'")
	}
	if strings.ContainsAny(path, "?#") {
		return 0, nil, fmt.Errorf("client: request path must not include a query or fragment")
	}

	var bodyReader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("client: encode request body: %w", err)
		}
		bodyReader = bytes.NewReader(payload)
	}

	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return 0, nil, fmt.Errorf("client: build request URL: %w", err)
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("client: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	requestID, _ := ctx.Value(requestIDKey{}).(string)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID, err = id.New(id.PrefixRequest)
		if err != nil {
			return 0, nil, fmt.Errorf("client: generate request id: %w", err)
		}
	}
	req.Header.Set("X-Request-ID", requestID)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("client: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("client: read response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return resp.StatusCode, nil, parseAPIError(resp.StatusCode, resp.Header, data)
	}
	if resp.StatusCode == http.StatusNoContent {
		data = nil
	}
	return resp.StatusCode, data, nil
}

func parseAPIError(status int, header http.Header, data []byte) *APIError {
	fallback := &APIError{
		Code:       "http_error",
		Message:    fallbackMessage(status),
		StatusCode: status,
		RequestID:  strings.TrimSpace(header.Get("X-Request-ID")),
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return fallback
	}
	var env errorEnvelope
	if err := json.Unmarshal(data, &env); err != nil || env.Error == nil {
		return fallback
	}
	if env.Error.Code == "" && env.Error.Message == "" {
		return fallback
	}
	out := &APIError{
		Code:       env.Error.Code,
		Message:    env.Error.Message,
		Details:    env.Error.Details,
		Retryable:  env.Error.Retryable,
		RequestID:  env.Error.RequestID,
		StatusCode: status,
	}
	if out.Code == "" {
		out.Code = "http_error"
	}
	if out.Message == "" {
		out.Message = fallbackMessage(status)
	}
	if out.RequestID == "" {
		out.RequestID = fallback.RequestID
	}
	return out
}

func fallbackMessage(status int) string {
	if text := http.StatusText(status); text != "" {
		return fmt.Sprintf("server returned HTTP %d %s", status, text)
	}
	return fmt.Sprintf("server returned HTTP %d", status)
}

// requestJSON sends a request with the normal API token and decodes a JSON
// response into out when out is non-nil and the body is non-empty. It returns
// the HTTP status code.
func (c *Client) requestJSON(ctx context.Context, method, path string, query url.Values, body, out any) (int, error) {
	status, data, err := c.do(ctx, method, path, query, body, c.token)
	if err != nil {
		return status, err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return status, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return status, fmt.Errorf("client: decode response from %s %s: %w", method, path, err)
	}
	return status, nil
}

const maxListPages = 10000

type listPageMeta struct {
	truncated  bool
	nextOffset *int
}

func cloneQuery(values url.Values) url.Values {
	if values == nil {
		return nil
	}
	out := make(url.Values, len(values))
	for key, list := range values {
		out[key] = append([]string(nil), list...)
	}
	return out
}

// getList fetches every page of a paginated list endpoint using the
// truncated/next_offset metadata so callers that return a plain slice never
// silently miss items after the first page.
func (c *Client) getList(ctx context.Context, path string, query url.Values, key string) ([]map[string]any, error) {
	all := []map[string]any{}
	current := cloneQuery(query)
	currentOffset := 0
	if current != nil {
		if raw := strings.TrimSpace(current.Get("offset")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
				currentOffset = parsed
			}
		}
	}
	for page := 0; page < maxListPages; page++ {
		_, data, err := c.do(ctx, http.MethodGet, path, current, nil, c.token)
		if err != nil {
			return nil, err
		}
		items, meta, err := decodeListPage(data, key)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if !meta.truncated {
			return all, nil
		}
		if meta.nextOffset == nil || *meta.nextOffset <= currentOffset {
			return nil, fmt.Errorf("client: decode %s list pagination: truncated page missing a valid next_offset", key)
		}
		currentOffset = *meta.nextOffset
		if current == nil {
			current = url.Values{}
		} else {
			current = cloneQuery(current)
		}
		current.Set("offset", strconv.Itoa(currentOffset))
	}
	return nil, fmt.Errorf("client: list %s exceeded %d pages", key, maxListPages)
}

func decodeList(data []byte, key string) ([]map[string]any, error) {
	items, _, err := decodeListPage(data, key)
	return items, err
}

func decodeListPage(data []byte, key string) ([]map[string]any, listPageMeta, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []map[string]any{}, listPageMeta{}, nil
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, listPageMeta{}, fmt.Errorf("client: decode %s list: %w", key, err)
	}
	var meta listPageMeta
	if rawTruncated, ok := wrapper["truncated"]; ok && len(bytes.TrimSpace(rawTruncated)) > 0 && string(bytes.TrimSpace(rawTruncated)) != "null" {
		if err := json.Unmarshal(rawTruncated, &meta.truncated); err != nil {
			return nil, listPageMeta{}, fmt.Errorf("client: decode %s list pagination: %w", key, err)
		}
	}
	if rawNext, ok := wrapper["next_offset"]; ok && len(bytes.TrimSpace(rawNext)) > 0 && string(bytes.TrimSpace(rawNext)) != "null" {
		var next int
		if err := json.Unmarshal(rawNext, &next); err != nil {
			return nil, listPageMeta{}, fmt.Errorf("client: decode %s list pagination: %w", key, err)
		}
		if next >= 0 {
			meta.nextOffset = &next
		}
	}
	raw, ok := wrapper[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return []map[string]any{}, meta, nil
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, listPageMeta{}, fmt.Errorf("client: decode %s list: %w", key, err)
	}
	if items == nil {
		items = []map[string]any{}
	}
	return items, meta, nil
}

func seg(s string) string {
	return url.PathEscape(s)
}

func nonEmpty(values url.Values) url.Values {
	if len(values) == 0 {
		return nil
	}
	// Drop blank values so optional query parameters are omitted.
	out := url.Values{}
	for key, list := range values {
		for _, value := range list {
			if strings.TrimSpace(value) != "" {
				out.Add(key, value)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
