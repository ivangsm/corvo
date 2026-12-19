package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func envLookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestRunFailsFastWithoutLeakingToken(t *testing.T) {
	cases := []struct {
		name      string
		env       map[string]string
		token     string
		wantError string
	}{
		{
			name:      "missing token",
			env:       map[string]string{},
			wantError: "CORVO_TOKEN",
		},
		{
			name:      "blank token",
			env:       map[string]string{"CORVO_TOKEN": "   "},
			wantError: "CORVO_TOKEN",
		},
		{
			name:      "invalid url",
			env:       map[string]string{"CORVO_URL": "ftp://invalid.example", "CORVO_TOKEN": "do-not-print-this-token"},
			token:     "do-not-print-this-token",
			wantError: "base URL",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), strings.NewReader(""), &stdout, &stderr, envLookup(tc.env))
			if code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantError) {
				t.Fatalf("stderr = %q, want mention of %q", stderr.String(), tc.wantError)
			}
			if tc.token != "" && strings.Contains(stderr.String(), tc.token) {
				t.Fatalf("stderr leaked token: %q", stderr.String())
			}
		})
	}
}

func TestRunServesProtocolUntilEOF(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	var stdout, stderr bytes.Buffer
	env := envLookup(map[string]string{
		"CORVO_URL":   "http://127.0.0.1:1",
		"CORVO_TOKEN": "cmd-secret-token",
	})
	code := run(context.Background(), strings.NewReader(input), &stdout, &stderr, env)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	output := strings.TrimSpace(stdout.String())
	if strings.Contains(output, "cmd-secret-token") {
		t.Fatalf("stdout leaked token")
	}
	lines := strings.Split(output, "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), output)
	}
	var initResp struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			Instructions    string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatalf("decode initialize response: %v", err)
	}
	if initResp.Result.ProtocolVersion != "2025-06-18" {
		t.Fatalf("protocolVersion = %v", initResp.Result.ProtocolVersion)
	}
	var listResp struct {
		Result struct {
			Tools []any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("decode tools/list response: %v", err)
	}
	if len(listResp.Result.Tools) != 18 {
		t.Fatalf("tools count = %d, want 18", len(listResp.Result.Tools))
	}
}
