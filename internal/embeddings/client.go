// Package embeddings implements embedding providers for Corvo retrieval.
package embeddings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/ivangsm/corvo/internal/redact"
	"github.com/ivangsm/corvo/internal/retrieval"
)

const (
	defaultBatchSize    = 64
	maxBatchSize        = 256
	defaultTimeout      = 30 * time.Second
	maxResponseBytes    = 64 << 20
	maxProviderErrorLen = 300
	providerErrorRead   = 4 << 10
	maxDrainBytes       = 64 << 10
)

// Config configures an OpenAI-compatible embeddings client.
type Config struct {
	BaseURL    string
	Model      string
	APIKey     string
	Dimensions int
	BatchSize  int
	HTTPClient *http.Client
	Timeout    time.Duration
}

// Client calls an OpenAI-compatible /embeddings endpoint.
type Client struct {
	endpoint   string
	model      string
	apiKey     string
	dimensions int
	batchSize  int
	httpClient *http.Client
}

// NewOpenAICompatible validates cfg and returns an embeddings client.
func NewOpenAICompatible(cfg Config) (*Client, error) {
	endpoint, err := buildEndpoint(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, errors.New("embeddings: model is required")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("embeddings: api key is required")
	}
	dimensions := cfg.Dimensions
	if dimensions == 0 {
		dimensions = retrieval.VectorDimensions
	}
	if dimensions != retrieval.VectorDimensions {
		return nil, fmt.Errorf("embeddings: dimensions must be %d", retrieval.VectorDimensions)
	}
	batchSize := cfg.BatchSize
	if batchSize == 0 {
		batchSize = defaultBatchSize
	}
	if batchSize < 1 || batchSize > maxBatchSize {
		return nil, fmt.Errorf("embeddings: batch size must be between 1 and %d", maxBatchSize)
	}
	if cfg.Timeout < 0 {
		return nil, errors.New("embeddings: timeout must not be negative")
	}
	var httpClient *http.Client
	switch {
	case cfg.HTTPClient == nil:
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		httpClient = &http.Client{Timeout: timeout}
	case cfg.Timeout > 0:
		cloned := *cfg.HTTPClient
		cloned.Timeout = cfg.Timeout
		httpClient = &cloned
	default:
		httpClient = cfg.HTTPClient
	}
	return &Client{
		endpoint:   endpoint,
		model:      model,
		apiKey:     cfg.APIKey,
		dimensions: dimensions,
		batchSize:  batchSize,
		httpClient: httpClient,
	}, nil
}

// Model returns the configured embedding model name.
func (c *Client) Model() string {
	if c == nil {
		return ""
	}
	return c.model
}

// Dimensions returns the configured embedding dimensionality.
func (c *Client) Dimensions() int {
	if c == nil {
		return 0
	}
	return c.dimensions
}

// Embed requests embeddings for texts in input order, batching requests by the
// configured batch size.
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	if c == nil {
		return nil, errors.New("embeddings: client is nil")
	}
	if len(texts) == 0 {
		return [][]float64{}, nil
	}
	if ctx == nil {
		return nil, errors.New("embeddings: context must not be nil")
	}
	out := make([][]float64, 0, len(texts))
	for start := 0; start < len(texts); start += c.batchSize {
		end := start + c.batchSize
		if end > len(texts) {
			end = len(texts)
		}
		batch, err := c.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (c *Client) embedBatch(ctx context.Context, texts []string) ([][]float64, error) {
	redactedTexts := make([]string, len(texts))
	for i, text := range texts {
		redactedTexts[i], _ = redact.String(text)
	}
	requestBody, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{
		Model: c.model,
		Input: redactedTexts,
	})
	if err != nil {
		return nil, fmt.Errorf("embeddings: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(requestBody))
	if err != nil {
		return nil, fmt.Errorf("embeddings: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embeddings: request failed: %w", &redactedError{
			msg: c.redact(err.Error()),
			err: err,
		})
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.statusError(resp)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("embeddings: read response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("embeddings: response exceeds maximum size")
	}

	var decoded struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
			Index     *int      `json:"index"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("embeddings: decode response: %w", err)
	}
	if len(decoded.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings: response data length %d does not match input length %d", len(decoded.Data), len(texts))
	}
	out := make([][]float64, len(texts))
	seen := make([]bool, len(texts))
	for i, item := range decoded.Data {
		if item.Index == nil {
			return nil, fmt.Errorf("embeddings: response item %d is missing index", i)
		}
		idx := *item.Index
		if idx < 0 || idx >= len(texts) {
			return nil, fmt.Errorf("embeddings: response index %d is out of range [0,%d)", idx, len(texts))
		}
		if seen[idx] {
			return nil, fmt.Errorf("embeddings: response contains duplicate index %d", idx)
		}
		if len(item.Embedding) != c.dimensions {
			return nil, fmt.Errorf("embeddings: embedding at index %d has %d dimensions, want %d", idx, len(item.Embedding), c.dimensions)
		}
		for _, value := range item.Embedding {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return nil, fmt.Errorf("embeddings: embedding at index %d contains non-finite value", idx)
			}
		}
		seen[idx] = true
		out[idx] = item.Embedding
	}
	return out, nil
}

func (c *Client) statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, providerErrorRead))
	message := extractProviderMessage(body)
	message = c.redact(message)
	message = sanitizeMessage(message)
	if message != "" {
		return fmt.Errorf("embeddings: provider returned HTTP %d: %s", resp.StatusCode, message)
	}
	return fmt.Errorf("embeddings: provider returned HTTP %d", resp.StatusCode)
}

func extractProviderMessage(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var decoded map[string]any
	if err := json.Unmarshal(trimmed, &decoded); err == nil {
		if raw, ok := decoded["error"]; ok {
			switch value := raw.(type) {
			case string:
				return value
			case map[string]any:
				if msg, ok := value["message"].(string); ok {
					return msg
				}
			}
		}
		if msg, ok := decoded["message"].(string); ok {
			return msg
		}
	}
	return string(trimmed)
}

func (c *Client) redact(s string) string {
	if c != nil && c.apiKey != "" && s != "" {
		s = strings.ReplaceAll(s, c.apiKey, "[redacted]")
	}
	return s
}

func sanitizeMessage(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.Join(strings.Fields(b.String()), " ")
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) > maxProviderErrorLen {
		const suffix = "..."
		clean = string(runes[:maxProviderErrorLen-len(suffix)]) + suffix
	}
	return clean
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }

// Unwrap never returns the raw transport error, which may contain unredacted
// request details. It only preserves context cancellation sentinels so callers
// can still classify cancellations safely.
func (e *redactedError) Unwrap() error {
	if e == nil || e.err == nil {
		return nil
	}
	switch {
	case errors.Is(e.err, context.Canceled):
		return context.Canceled
	case errors.Is(e.err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func buildEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("embeddings: base url is required")
	}
	if strings.ContainsAny(trimmed, "?#") {
		return "", errors.New("embeddings: base url must not include a query or fragment")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("embeddings: base url must be a valid http:// or https:// URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("embeddings: base url must use the http or https scheme")
	}
	if u.Host == "" {
		return "", errors.New("embeddings: base url must include a host")
	}
	if u.User != nil {
		return "", errors.New("embeddings: base url must not include userinfo")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("embeddings: base url must not include a query or fragment")
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/embeddings") {
		path += "/embeddings"
	}
	u.Scheme = scheme
	u.Path = path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
