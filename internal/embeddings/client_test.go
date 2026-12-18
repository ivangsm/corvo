package embeddings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/retrieval"
)

const testAPIKey = "sk-test-secret-key-1234567890"

func vectorWith(first float64) []float64 {
	vec := make([]float64, retrieval.VectorDimensions)
	vec[0] = first
	return vec
}

func writeJSONData(w http.ResponseWriter, entries []map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": entries})
}

func serverEmbedding(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	entries := make([]map[string]any, 0, len(req.Input))
	for i, text := range req.Input {
		vec := make([]float64, retrieval.VectorDimensions)
		vec[0] = float64(len(text))
		vec[1] = float64(i)
		entries = append(entries, map[string]any{"embedding": vec, "index": i})
	}
	writeJSONData(w, entries)
}

func TestNewOpenAICompatibleValidation(t *testing.T) {
	base := func() Config {
		return Config{
			BaseURL: "http://example.com/v1",
			Model:   "text-embedding-3-small",
			APIKey:  testAPIKey,
		}
	}
	if _, err := NewOpenAICompatible(base()); err != nil {
		t.Fatalf("valid config: %v", err)
	}

	tests := []struct {
		name     string
		mutate   func(*Config)
		wantText string
	}{
		{"empty base url", func(c *Config) { c.BaseURL = "" }, "base url"},
		{"blank base url", func(c *Config) { c.BaseURL = "  " }, "base url"},
		{"bad scheme", func(c *Config) { c.BaseURL = "ftp://example.com/v1" }, "scheme"},
		{"missing host", func(c *Config) { c.BaseURL = "http:///v1" }, "host"},
		{"userinfo", func(c *Config) { c.BaseURL = "http://user:pass@example.com/v1" }, "userinfo"},
		{"query", func(c *Config) { c.BaseURL = "http://example.com/v1?key=abc" }, "query"},
		{"empty query", func(c *Config) { c.BaseURL = "http://example.com/v1?" }, "query"},
		{"fragment", func(c *Config) { c.BaseURL = "http://example.com/v1#frag" }, "fragment"},
		{"empty fragment", func(c *Config) { c.BaseURL = "http://example.com/v1#" }, "fragment"},
		{"parse error", func(c *Config) { c.BaseURL = "http://[::1" }, "valid"},
		{"empty model", func(c *Config) { c.Model = "" }, "model"},
		{"blank model", func(c *Config) { c.Model = " \t " }, "model"},
		{"empty api key", func(c *Config) { c.APIKey = "" }, "api key"},
		{"blank api key", func(c *Config) { c.APIKey = " \n " }, "api key"},
		{"unsupported dimensions", func(c *Config) { c.Dimensions = 768 }, fmt.Sprintf("%d", retrieval.VectorDimensions)},
		{"negative dimensions", func(c *Config) { c.Dimensions = -1 }, fmt.Sprintf("%d", retrieval.VectorDimensions)},
		{"batch too small", func(c *Config) { c.BatchSize = -1 }, "batch size"},
		{"batch too large", func(c *Config) { c.BatchSize = maxBatchSize + 1 }, "batch size"},
		{"negative timeout", func(c *Config) { c.Timeout = -time.Second }, "timeout"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(&cfg)
			_, err := NewOpenAICompatible(cfg)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.wantText) {
				t.Errorf("error %q does not contain %q", err, tc.wantText)
			}
			if strings.Contains(err.Error(), testAPIKey) {
				t.Errorf("error leaks api key: %q", err)
			}
		})
	}

	if _, err := NewOpenAICompatible(Config{BaseURL: "https://example.com", Model: "m", APIKey: "k", Dimensions: retrieval.VectorDimensions, BatchSize: maxBatchSize, Timeout: time.Second}); err != nil {
		t.Fatalf("boundary valid config: %v", err)
	}
}

func TestEmbedEndpointPaths(t *testing.T) {
	tests := []struct {
		base string
		path string
	}{
		{"http://example.com", "/embeddings"},
		{"http://example.com/", "/embeddings"},
		{"http://example.com/v1", "/v1/embeddings"},
		{"http://example.com/v1/", "/v1/embeddings"},
		{"http://example.com/v1/embeddings", "/v1/embeddings"},
		{"http://example.com/v1/embeddings/", "/v1/embeddings"},
		{"http://example.com/custom/embeddings", "/custom/embeddings"},
	}
	for _, tc := range tests {
		t.Run(tc.base, func(t *testing.T) {
			var gotPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				serverEmbedding(w, r)
			}))
			defer server.Close()
			raw := tc.base
			if strings.Contains(raw, "example.com") {
				raw = server.URL + strings.TrimPrefix(raw, "http://example.com")
			}
			client, err := NewOpenAICompatible(Config{BaseURL: raw, Model: "m", APIKey: testAPIKey})
			if err != nil {
				t.Fatalf("NewOpenAICompatible: %v", err)
			}
			if _, err := client.Embed(context.Background(), []string{"hello"}); err != nil {
				t.Fatalf("Embed: %v", err)
			}
			if gotPath != tc.path {
				t.Errorf("request path = %q, want %q", gotPath, tc.path)
			}
		})
	}
}

func TestEmbedRequestContractAndOrder(t *testing.T) {
	var requestCount atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAPIKey {
			t.Errorf("Authorization = %q", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if decoded["model"] != "text-embedding-3-small" {
			t.Errorf("model = %v", decoded["model"])
		}
		input, ok := decoded["input"].([]any)
		if !ok || len(input) != 3 {
			t.Errorf("input = %#v", decoded["input"])
		}
		// Return data out of order to verify index-based reordering.
		entries := []map[string]any{
			{"embedding": vectorWith(3), "index": 2},
			{"embedding": vectorWith(1), "index": 0},
			{"embedding": vectorWith(2), "index": 1},
		}
		writeJSONData(w, entries)
	}))
	defer server.Close()

	client, err := NewOpenAICompatible(Config{
		BaseURL: server.URL + "/v1",
		Model:   "text-embedding-3-small",
		APIKey:  testAPIKey,
	})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}
	if client.Model() != "text-embedding-3-small" {
		t.Errorf("Model() = %q", client.Model())
	}
	if client.Dimensions() != retrieval.VectorDimensions {
		t.Errorf("Dimensions() = %d", client.Dimensions())
	}
	vectors, err := client.Embed(context.Background(), []string{"one", "two", "three"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vectors) != 3 {
		t.Fatalf("len(vectors) = %d", len(vectors))
	}
	for i, want := range []float64{1, 2, 3} {
		if len(vectors[i]) != retrieval.VectorDimensions || vectors[i][0] != want {
			t.Errorf("vectors[%d][0] = %v, want %v", i, vectors[i][0], want)
		}
	}
	if requestCount.Load() != 1 {
		t.Errorf("request count = %d, want 1", requestCount.Load())
	}
}

func TestEmbedBatchingPreservesOrder(t *testing.T) {
	var (
		mu      sync.Mutex
		batches [][]string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		mu.Lock()
		batches = append(batches, append([]string(nil), req.Input...))
		mu.Unlock()
		entries := make([]map[string]any, 0, len(req.Input))
		for i := len(req.Input) - 1; i >= 0; i-- {
			entries = append(entries, map[string]any{"embedding": vectorWith(float64(i)), "index": i})
		}
		writeJSONData(w, entries)
	}))
	defer server.Close()

	client, err := NewOpenAICompatible(Config{
		BaseURL:   server.URL,
		Model:     "m",
		APIKey:    testAPIKey,
		BatchSize: 2,
	})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}
	texts := []string{"a", "b", "c", "d", "e"}
	vectors, err := client.Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vectors) != 5 {
		t.Fatalf("len(vectors) = %d", len(vectors))
	}
	for i, vec := range vectors {
		want := float64(i % 2)
		if vec[0] != want {
			t.Errorf("vectors[%d][0] = %v, want %v", i, vec[0], want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batches) != 3 {
		t.Fatalf("batch requests = %d, want 3: %v", len(batches), batches)
	}
	wantBatches := [][]string{{"a", "b"}, {"c", "d"}, {"e"}}
	for i := range wantBatches {
		if strings.Join(batches[i], ",") != strings.Join(wantBatches[i], ",") {
			t.Errorf("batch %d = %v, want %v", i, batches[i], wantBatches[i])
		}
	}
}

func TestEmbedEmptyInputMakesNoRequest(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSONData(w, nil)
	}))
	defer server.Close()
	client, err := NewOpenAICompatible(Config{BaseURL: server.URL, Model: "m", APIKey: testAPIKey})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}
	for _, texts := range [][]string{nil, {}} {
		vectors, err := client.Embed(context.Background(), texts)
		if err != nil {
			t.Fatalf("Embed empty: %v", err)
		}
		if vectors == nil || len(vectors) != 0 {
			t.Fatalf("Embed empty = %#v, want non-nil empty slice", vectors)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("HTTP calls = %d, want 0", calls.Load())
	}
}

func TestEmbedProviderErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantStatus string
		wantMsg    string
	}{
		{
			name:       "401 json message",
			status:     http.StatusUnauthorized,
			body:       `{"error":{"message":"invalid credentials"}}`,
			wantStatus: "401",
			wantMsg:    "invalid credentials",
		},
		{
			name:       "429 top-level message with newlines",
			status:     http.StatusTooManyRequests,
			body:       "{\"message\":\"rate\nlimit\u0000exceeded\"}",
			wantStatus: "429",
			wantMsg:    "rate limit",
		},
		{
			name:       "500 text body with secret echo",
			status:     http.StatusInternalServerError,
			body:       "boom " + testAPIKey + " " + strings.Repeat("x", 500),
			wantStatus: "500",
			wantMsg:    "boom [redacted]",
		},
		{
			name:       "403 error string with bearer",
			status:     http.StatusForbidden,
			body:       `{"error":"Bearer ` + testAPIKey + ` denied"}`,
			wantStatus: "403",
			wantMsg:    "Bearer [redacted] denied",
		},
		{
			name:       "empty body",
			status:     http.StatusBadGateway,
			body:       "",
			wantStatus: "502",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client, err := NewOpenAICompatible(Config{BaseURL: server.URL, Model: "m", APIKey: testAPIKey})
			if err != nil {
				t.Fatalf("NewOpenAICompatible: %v", err)
			}
			_, err = client.Embed(context.Background(), []string{"hello"})
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantStatus) {
				t.Errorf("error %q missing status %s", msg, tc.wantStatus)
			}
			if tc.wantMsg != "" && !strings.Contains(msg, tc.wantMsg) {
				t.Errorf("error %q missing %q", msg, tc.wantMsg)
			}
			if strings.Contains(msg, testAPIKey) {
				t.Errorf("error leaks api key: %q", msg)
			}
			if strings.ContainsAny(msg, "\n\r\x00") {
				t.Errorf("error contains control characters: %q", msg)
			}
			if len([]rune(msg)) > 400 {
				t.Errorf("error message too long (%d runes): %q", len([]rune(msg)), msg)
			}
		})
	}
}

func TestEmbedResponseValidationErrors(t *testing.T) {
	longVec := make([]float64, retrieval.VectorDimensions)
	entry := func(index int, vec []float64) map[string]any {
		return map[string]any{"embedding": vec, "index": index}
	}
	tests := []struct {
		name string
		body func() any
	}{
		{"malformed json", func() any { return `{"data":[` }},
		{"data wrong type", func() any { return `{"data":"nope"}` }},
		{"missing data", func() any { return `{}` }},
		{"empty data", func() any { return `{"data":[]}` }},
		{"short data", func() any {
			return map[string]any{"data": []any{entry(0, longVec)}}
		}},
		{"missing index", func() any {
			return map[string]any{"data": []any{map[string]any{"embedding": longVec}}}
		}},
		{"null index", func() any {
			return map[string]any{"data": []any{map[string]any{"embedding": longVec, "index": nil}}}
		}},
		{"string index", func() any {
			return map[string]any{"data": []any{map[string]any{"embedding": longVec, "index": "0"}}}
		}},
		{"fractional index", func() any {
			return `{"data":[{"embedding":` + mustJSON(longVec) + `,"index":0.5}]}`
		}},
		{"duplicate index", func() any {
			return map[string]any{"data": []any{entry(0, longVec), entry(0, longVec)}}
		}},
		{"out of range index", func() any {
			return map[string]any{"data": []any{entry(1, longVec), entry(1, longVec)}}
		}},
		{"negative index", func() any {
			return map[string]any{"data": []any{entry(-1, longVec), entry(0, longVec)}}
		}},
		{"wrong dimensions", func() any {
			return map[string]any{"data": []any{entry(0, []float64{1, 2}), entry(1, longVec)}}
		}},
		{"embedding wrong type", func() any {
			return `{"data":[{"embedding":"x","index":0},{"embedding":"y","index":1}]}`
		}},
		{"overflowing number", func() any {
			return `{"data":[{"embedding":[1e999],"index":0},{"embedding":[1e999],"index":1}]}`
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch body := tc.body().(type) {
				case string:
					_, _ = io.WriteString(w, body)
				default:
					_ = json.NewEncoder(w).Encode(body)
				}
			}))
			defer server.Close()
			client, err := NewOpenAICompatible(Config{BaseURL: server.URL, Model: "m", APIKey: testAPIKey})
			if err != nil {
				t.Fatalf("NewOpenAICompatible: %v", err)
			}
			if _, err := client.Embed(context.Background(), []string{"a", "b"}); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestEmbedInvalidDimensionAndNonFiniteVectors(t *testing.T) {
	// JSON cannot represent NaN/Inf, but clearly invalid vectors with wrong
	// lengths and non-numeric values must be rejected.
	for _, body := range []string{
		`{"data":[{"embedding":[1,2,3],"index":0}]}`,
		`{"data":[{"embedding":["NaN"],"index":0}]}`,
		`{"data":[{"embedding":["Infinity"],"index":0}]}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		client, err := NewOpenAICompatible(Config{BaseURL: server.URL, Model: "m", APIKey: testAPIKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		if _, err := client.Embed(context.Background(), []string{"a"}); err == nil {
			t.Fatalf("expected error for body %s, got nil", body)
		}
		server.Close()
	}
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func TestEmbedCustomHTTPClientAndTimeout(t *testing.T) {
	t.Run("custom client transport is used", func(t *testing.T) {
		var used atomic.Bool
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			used.Store(true)
			entries := []map[string]any{{"embedding": vectorWith(7), "index": 0}}
			body := mustJSON(map[string]any{"data": entries})
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		})
		client, err := NewOpenAICompatible(Config{
			BaseURL:    "http://example.invalid/v1",
			Model:      "m",
			APIKey:     testAPIKey,
			HTTPClient: &http.Client{Transport: transport},
		})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		vectors, err := client.Embed(context.Background(), []string{"a"})
		if err != nil {
			t.Fatalf("Embed: %v", err)
		}
		if !used.Load() {
			t.Fatal("custom transport was not used")
		}
		if len(vectors) != 1 || vectors[0][0] != 7 {
			t.Fatalf("vectors = %#v", vectors)
		}
	})

	t.Run("client timeout", func(t *testing.T) {
		block := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-block
		}))
		defer func() {
			close(block)
			server.Close()
		}()
		client, err := NewOpenAICompatible(Config{
			BaseURL: server.URL,
			Model:   "m",
			APIKey:  testAPIKey,
			Timeout: 30 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		start := time.Now()
		_, err = client.Embed(context.Background(), []string{"slow"})
		if err == nil {
			t.Fatal("expected timeout error, got nil")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("timeout took too long: %v", elapsed)
		}
		if strings.Contains(err.Error(), testAPIKey) {
			t.Fatalf("error leaks api key: %q", err)
		}
	})

	t.Run("context cancellation", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(release)
			server.Close()
		}()
		client, err := NewOpenAICompatible(Config{BaseURL: server.URL, Model: "m", APIKey: testAPIKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-started
			cancel()
		}()
		_, err = client.Embed(ctx, []string{"cancel me"})
		if err == nil {
			t.Fatal("expected cancellation error, got nil")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if strings.Contains(err.Error(), testAPIKey) {
			t.Fatalf("error leaks api key: %q", err)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
