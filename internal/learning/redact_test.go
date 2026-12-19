package learning

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactStringPatterns(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		secrets   []string
		contains  string
		unchanged bool
	}{
		{
			name:     "private multiline block",
			input:    "before <private>line one\nline two secret</private> after",
			secrets:  []string{"line one", "line two secret"},
			contains: "before [REDACTED] after",
		},
		{
			name:     "multiple private blocks",
			input:    "<private>first</private> keep <private>second</private>",
			secrets:  []string{"first", "second"},
			contains: "[REDACTED] keep [REDACTED]",
		},
		{
			name:     "unclosed private block",
			input:    "start <private>unclosed secret",
			secrets:  []string{"unclosed secret"},
			contains: "start [REDACTED]",
		},
		{
			name:     "openai key",
			input:    "key sk-proj-abc123XYZ ok",
			secrets:  []string{"abc123XYZ"},
			contains: "key [REDACTED] ok",
		},
		{
			name:     "openai short key",
			input:    "key sk-abcdef123456",
			secrets:  []string{"abcdef123456"},
			contains: "[REDACTED]",
		},
		{
			name:     "bearer token",
			input:    "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
			secrets:  []string{"eyJhbGciOiJIUzI1NiJ9"},
			contains: "Bearer [REDACTED]",
		},
		{
			name:     "password assignment",
			input:    `login password=hunter2 ok`,
			secrets:  []string{"hunter2"},
			contains: "password=[REDACTED]",
		},
		{
			name:     "quoted password assignment",
			input:    `password = "two words" next`,
			secrets:  []string{"two words"},
			contains: "password = [REDACTED] next",
		},
		{
			name:     "api key assignment",
			input:    "api_key=abcd1234efgh done",
			secrets:  []string{"abcd1234efgh"},
			contains: "api_key=[REDACTED]",
		},
		{
			name:     "json password and api key",
			input:    `{"password":"hunter2","api_key":"abc123","nested":{"token":"xyz987"}}`,
			secrets:  []string{"hunter2", "abc123", "xyz987"},
			contains: `"password":"[REDACTED]"`,
		},
		{
			name:     "aws access key",
			input:    "aws AKIAIOSFODNN7EXAMPLE here",
			secrets:  []string{"AKIAIOSFODNN7EXAMPLE"},
			contains: "[REDACTED]",
		},
		{
			name:  "pem private key block",
			input: "before\n-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\nsecretkeymaterial\n-----END RSA PRIVATE KEY-----\nafter",
			secrets: []string{
				"MIIEpAIBAAKCAQEA",
				"secretkeymaterial",
			},
			contains: "before\n[REDACTED]\nafter",
		},
		{
			name:  "unclosed private key block",
			input: "before\n-----BEGIN PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n",
			secrets: []string{
				"MIIEpAIBAAKCAQEA",
			},
			contains: "before\n[REDACTED]",
		},
		{
			name:     "corvo api token",
			input:    "token corvo_abcdefgh1234567890abcdef1234567890 used",
			secrets:  []string{"corvo_abcdefgh1234567890abcdef1234567890"},
			contains: "token [REDACTED] used",
		},
		{
			name:      "corvo identifier is not a token",
			input:     "use corvo_context and corvo_search before acting",
			unchanged: true,
		},
		{
			name:      "normal prose is unchanged",
			input:     "risk-free task uses password policy; rotate api_key later; task-oriented workflow",
			unchanged: true,
		},
		{
			name:      "already redacted is stable",
			input:     "password=[REDACTED] Bearer [REDACTED] [REDACTED]",
			unchanged: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := redactString(tc.input)
			if tc.unchanged {
				if changed || out != tc.input {
					t.Fatalf("redactString(%q) = (%q, %v), want unchanged", tc.input, out, changed)
				}
			} else if !changed {
				t.Fatalf("redactString(%q) = %q, changed = false, want true", tc.input, out)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(out, secret) {
					t.Fatalf("redacted output %q still contains secret %q", out, secret)
				}
			}
			if tc.contains != "" && !strings.Contains(out, tc.contains) {
				t.Fatalf("redacted output %q does not contain %q", out, tc.contains)
			}
			again, secondChanged := redactString(out)
			if secondChanged || again != out {
				t.Fatalf("redaction is not idempotent: first %q, second (%q, %v)", out, again, secondChanged)
			}
		})
	}
}

func TestRedactMetadataJSON(t *testing.T) {
	input := map[string]any{
		"safe":       "hello sk-abcdef123456",
		"password":   "plainpassword",
		"tokenCount": 3,
		"number":     7,
		"flag":       true,
		"nested": map[string]any{
			"api_key": "rawsecret",
			"note":    "Bearer abc123",
		},
		"list": []any{
			"password=hunter2",
			map[string]any{"token": "tokvalue"},
		},
	}
	first, changed, err := redactMetadataJSON(input)
	if err != nil {
		t.Fatalf("redactMetadataJSON: %v", err)
	}
	if !changed {
		t.Fatalf("changed = false, want true")
	}
	second, changedAgain, err := redactMetadataJSON(input)
	if err != nil {
		t.Fatalf("redactMetadataJSON second: %v", err)
	}
	if changedAgain != true || second != first {
		t.Fatalf("metadata redaction is not deterministic: first=%q second=%q", first, second)
	}
	for _, secret := range []string{"plainpassword", "rawsecret", "abc123", "hunter2", "tokvalue", "sk-abcdef123456"} {
		if strings.Contains(first, secret) {
			t.Fatalf("metadata output %q contains secret %q", first, secret)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(first), &decoded); err != nil {
		t.Fatalf("metadata output is not valid JSON: %v (%q)", err, first)
	}
	if decoded["safe"] != "hello [REDACTED]" {
		t.Fatalf("safe = %#v, want redacted string", decoded["safe"])
	}
	if decoded["password"] != "[REDACTED]" {
		t.Fatalf("password = %#v, want [REDACTED]", decoded["password"])
	}
	if decoded["tokenCount"] != float64(3) || decoded["number"] != float64(7) || decoded["flag"] != true {
		t.Fatalf("non-secret metadata changed: %#v", decoded)
	}
	nested := decoded["nested"].(map[string]any)
	if nested["api_key"] != "[REDACTED]" || nested["note"] != "Bearer [REDACTED]" {
		t.Fatalf("nested metadata not redacted: %#v", nested)
	}

	if out, changed, err := redactMetadataJSON(nil); err != nil || changed || out != "" {
		t.Fatalf("nil metadata = (%q, %v, %v), want empty unchanged", out, changed, err)
	}
	if _, _, err := redactMetadataJSON(map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatalf("expected error for non-JSON-serializable metadata")
	}
}
