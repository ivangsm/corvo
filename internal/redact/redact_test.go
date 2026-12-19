package redact

import (
	"strings"
	"testing"
)

func TestStringCoversExtendedSecretForms(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		secrets []string
		want    string
	}{
		{
			name:    "prefixed and suffixed key value pairs",
			input:   "db_password=supersecret surreal_password: alpha bootstrap_token=beta access_token=gamma webhook_secret=delta db.password=dottedsecret spring.datasource.password=multidotsecret",
			secrets: []string{"supersecret", "alpha", "beta", "gamma", "delta", "dottedsecret", "multidotsecret"},
			want:    "db_password=[REDACTED]",
		},
		{
			name:    "json prefixed and suffixed keys",
			input:   `{"db_password":"jsonpass","bootstrap_token":"jsontok","webhook_secret":"jsonsec","nested":{"surreal_password":"nestedpass"}}`,
			secrets: []string{"jsonpass", "jsontok", "jsonsec", "nestedpass"},
			want:    `"db_password":"[REDACTED]"`,
		},
		{
			name:    "uri credentials",
			input:   "ws://user:wssecret@db.internal:8000/rpc https://api:httpsecret@example.com/v1",
			secrets: []string{"wssecret", "httpsecret"},
			want:    "ws://[REDACTED]@db.internal",
		},
		{
			name:    "authorization basic and bearer",
			input:   "Authorization: Basic dXNlcjpwYXNz; Authorization: Bearer abc.def.ghi",
			secrets: []string{"dXNlcjpwYXNz", "abc.def.ghi"},
			want:    "Basic [REDACTED]",
		},
		{
			name:    "jwt standalone",
			input:   "jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.signaturevalue",
			secrets: []string{"eyJhbGciOiJIUzI1NiJ9", "signaturevalue"},
			want:    "[REDACTED]",
		},
		{
			name:    "github slack and corvo tokens glued to word chars",
			input:   "xghp_abcd1234ref x_xoxb-1234-abcdef letcorvo_abcdef1234567890abcdef1234567890end ghp_plain1234 xoxb-plain-1234 corvo_plain1234567890abcdef1234567890abcd",
			secrets: []string{"ghp_abcd1234ref", "xoxb-1234-abcdef", "corvo_abcdef1234567890abcdef1234567890end", "ghp_plain1234", "xoxb-plain-1234", "corvo_plain1234567890abcdef1234567890abcd"},
			want:    "[REDACTED]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := String(tc.input)
			if !changed {
				t.Fatalf("String(%q) unchanged, want redacted", tc.input)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(out, secret) {
					t.Fatalf("redacted output %q still contains %q", out, secret)
				}
			}
			if tc.want != "" && !strings.Contains(out, tc.want) {
				t.Fatalf("redacted output %q missing %q", out, tc.want)
			}
			again, changedAgain := String(out)
			if changedAgain || again != out {
				t.Fatalf("redaction not idempotent: first %q second (%q, %v)", out, again, changedAgain)
			}
		})
	}
}

func TestStringPreservesDocumentationAndIdentifierExamples(t *testing.T) {
	cases := []string{
		"API_KEY_REQUIRED: \"true\"",
		"API_KEY=${API_KEY:?set API_KEY}",
		"API_KEY=your-api-key",
		`-H "X-API-Key: $KEY"`,
		`and not http.cookie contains "session_token=")`,
		`access_key: ""`,
		`--dart-define=CONTRACT_TOKEN="$(cat /tmp/token)"`,
		`IMAGE_API_KEY=(required in env)`,
		"use corvo_context and corvo_search before acting; corvo_project_id is an id",
		"`src/middleware/api-key.ts:110-139`",
		`{"password":"test1234","session_token":"test"}`,
	}
	for _, input := range cases {
		out, changed := String(input)
		if changed || out != input {
			t.Fatalf("String(%q) = (%q, %v), want unchanged", input, out, changed)
		}
	}
}

func TestMetadataJSONRedactsPrefixedAndSuffixedKeys(t *testing.T) {
	out, changed, err := MetadataJSON(map[string]any{
		"db_password":      "dbsecret",
		"surreal_password": "surrealsecret",
		"bootstrap_token":  "bootstraptoken",
		"access_token":     "accesstoken",
		"webhook_secret":   "webhooksecret",
		"tokenCount":       4,
		"note":             "ws://user:uripass@host/db",
	})
	if err != nil {
		t.Fatalf("MetadataJSON: %v", err)
	}
	if !changed {
		t.Fatalf("changed = false, want true")
	}
	for _, secret := range []string{"dbsecret", "surrealsecret", "bootstraptoken", "accesstoken", "webhooksecret", "uripass"} {
		if strings.Contains(out, secret) {
			t.Fatalf("metadata %s leaked secret %q", out, secret)
		}
	}
	if !strings.Contains(out, `"tokenCount":4`) {
		t.Fatalf("tokenCount should remain unchanged: %s", out)
	}
}
