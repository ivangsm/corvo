package embeddings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRedactedErrorUnwrapHidesRawCause(t *testing.T) {
	raw := errors.New("dial failed for https://user:sk-secret@example.com")
	redacted := &redactedError{msg: "embeddings: request failed: [redacted]", err: raw}
	if got := errors.Unwrap(redacted); got != nil {
		t.Fatalf("Unwrap() = %v, want nil (raw cause hidden)", got)
	}
	if errors.Is(redacted, raw) {
		t.Fatalf("errors.Is exposed raw underlying error")
	}
	if strings.Contains(redacted.Error(), "sk-secret") {
		t.Fatalf("Error() leaked secret: %q", redacted.Error())
	}

	canceled := &redactedError{msg: "embeddings: request failed: canceled", err: fmt.Errorf("transport: %w", context.Canceled)}
	if !errors.Is(canceled, context.Canceled) {
		t.Fatalf("Unwrap lost context.Canceled sentinel")
	}
	if got := errors.Unwrap(canceled); got != context.Canceled {
		t.Fatalf("Unwrap(canceled) = %v, want context.Canceled", got)
	}
	deadline := &redactedError{msg: "embeddings: request failed: deadline", err: fmt.Errorf("transport: %w", context.DeadlineExceeded)}
	if !errors.Is(deadline, context.DeadlineExceeded) {
		t.Fatalf("Unwrap lost context.DeadlineExceeded sentinel")
	}
}

type securityRoundTripFunc func(*http.Request) (*http.Response, error)

func (f securityRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type countingBody struct {
	remaining int
	read      int
	closed    bool
}

func (b *countingBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > b.remaining {
		n = b.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	b.remaining -= n
	b.read += n
	return n, nil
}

func (b *countingBody) Close() error {
	b.closed = true
	return nil
}

func TestEmbedResponseDrainIsBoundedAndClosesBody(t *testing.T) {
	body := &countingBody{remaining: 10 << 20}
	client, err := NewOpenAICompatible(Config{
		BaseURL: "http://127.0.0.1:1",
		Model:   "m",
		APIKey:  "k",
		HTTPClient: &http.Client{Transport: securityRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     make(http.Header),
				Body:       body,
			}, nil
		})},
	})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}
	if _, err := client.Embed(context.Background(), []string{"hello"}); err == nil {
		t.Fatalf("Embed on HTTP 500: expected error")
	}
	if !body.closed {
		t.Fatalf("response body was not closed")
	}
	if body.read > providerErrorRead+maxDrainBytes {
		t.Fatalf("drained %d bytes, want at most %d", body.read, providerErrorRead+maxDrainBytes)
	}
}
