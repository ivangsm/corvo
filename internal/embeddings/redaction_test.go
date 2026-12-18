package embeddings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbedRedactsSecretsBeforeProviderRequest(t *testing.T) {
	var received []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		received = append(received, req.Input...)
		entries := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			entries[i] = map[string]any{"embedding": vectorWith(float64(i + 1)), "index": i}
		}
		writeJSONData(w, entries)
	}))
	defer server.Close()

	client, err := NewOpenAICompatible(Config{BaseURL: server.URL, Model: "m", APIKey: testAPIKey})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}
	inputs := []string{
		"deploy db_password=supersecret now",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.sig",
		"token ghp_githubsecret1234",
		"normal documentation text",
	}
	if _, err := client.Embed(context.Background(), inputs); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(received) != len(inputs) {
		t.Fatalf("received inputs = %d, want %d", len(received), len(inputs))
	}
	joined := strings.Join(received, "\n")
	for _, secret := range []string{"supersecret", "eyJhbGciOiJIUzI1NiJ9", "ghp_githubsecret1234"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("provider request leaked secret %q: %q", secret, joined)
		}
	}
	if !strings.Contains(joined, "[REDACTED]") || !strings.Contains(joined, "normal documentation text") {
		t.Fatalf("provider request did not contain redacted/normal text: %q", joined)
	}
}
