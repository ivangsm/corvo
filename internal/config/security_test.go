package config

import (
	"strings"
	"testing"
)

func TestBootstrapTokenRejectsWhitespaceAndDegenerateTokens(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{name: "leading space", value: " " + testBootstrapToken},
		{name: "trailing space", value: testBootstrapToken + " "},
		{name: "leading newline", value: "\n" + testBootstrapToken},
		{name: "trailing tab", value: testBootstrapToken + "\t"},
		{name: "all same character", value: strings.Repeat("a", 40)},
		{name: "all same digit", value: strings.Repeat("7", 32)},
		{name: "all same rune", value: strings.Repeat("ñ", 32)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validEnv()
			env[EnvBootstrapToken] = tc.value
			_, err := Load(envMap(env))
			if err == nil {
				t.Fatalf("Load accepted invalid bootstrap token")
			}
			if !strings.Contains(err.Error(), EnvBootstrapToken) {
				t.Errorf("error %q does not mention %s", err, EnvBootstrapToken)
			}
			if strings.Contains(err.Error(), strings.TrimSpace(tc.value)) || strings.Contains(err.Error(), tc.value) {
				t.Errorf("error leaked bootstrap token value: %q", err)
			}
		})
	}
}

func TestRemoteSurrealAndEmbeddingEndpointsRequireTLS(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		ok   bool
	}{
		{name: "remote ws rejected", url: "ws://db.example.com:8000", ok: false},
		{name: "remote wss accepted", url: "wss://db.example.com:8000", ok: true},
		{name: "remote private ip ws rejected", url: "ws://10.0.0.5:8000", ok: false},
		{name: "loopback 127 accepted", url: "ws://127.0.0.1:8000", ok: true},
		{name: "loopback 127/8 accepted", url: "ws://127.42.0.1:8000", ok: true},
		{name: "ipv6 loopback accepted", url: "ws://[::1]:8000", ok: true},
		{name: "localhost accepted", url: "ws://localhost:8000", ok: true},
	} {
		t.Run("surreal "+tc.name, func(t *testing.T) {
			env := validEnv()
			env[EnvSurrealURL] = tc.url
			_, err := Load(envMap(env))
			if tc.ok && err != nil {
				t.Fatalf("Load(%q) unexpected error: %v", tc.url, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("Load(%q) accepted insecure remote URL", tc.url)
			}
		})
	}

	for _, tc := range []struct {
		name string
		url  string
		ok   bool
	}{
		{name: "remote http rejected", url: "http://embed.example.com/v1", ok: false},
		{name: "remote https accepted", url: "https://embed.example.com/v1", ok: true},
		{name: "loopback 127 accepted", url: "http://127.0.0.1:9000/v1", ok: true},
		{name: "loopback 127/8 accepted", url: "http://127.9.9.9:9000/v1", ok: true},
		{name: "ipv6 loopback accepted", url: "http://[::1]:9000/v1", ok: true},
		{name: "localhost accepted", url: "http://localhost:9000/v1", ok: true},
	} {
		t.Run("embedding "+tc.name, func(t *testing.T) {
			env := validEnv()
			env[EnvEmbeddingProvider] = embeddingProviderOpenAICompat
			env[EnvEmbeddingBaseURL] = tc.url
			env[EnvEmbeddingModel] = "embed-model"
			env[EnvEmbeddingAPIKey] = "embed-secret-key"
			_, err := Load(envMap(env))
			if tc.ok && err != nil {
				t.Fatalf("Load(%q) unexpected error: %v", tc.url, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("Load(%q) accepted insecure remote URL", tc.url)
			}
		})
	}
}

func TestRemoteSurrealPlaintextRequiresExplicitOptIn(t *testing.T) {
	env := validEnv()
	env[EnvSurrealURL] = "ws://surrealdb:8000"
	if _, err := Load(envMap(env)); err == nil {
		t.Fatal("Load accepted non-loopback ws:// without explicit opt-in")
	}

	env[EnvSurrealAllowInsecureWS] = "true"
	cfg, err := Load(envMap(env))
	if err != nil {
		t.Fatalf("Load with explicit opt-in: %v", err)
	}
	if !cfg.SurrealAllowInsecureWS {
		t.Fatal("SurrealAllowInsecureWS = false, want true")
	}

	for _, raw := range []string{"yes", "1", "on", "tru"} {
		env := validEnv()
		env[EnvSurrealURL] = "ws://surrealdb:8000"
		env[EnvSurrealAllowInsecureWS] = raw
		_, err := Load(envMap(env))
		if err == nil {
			t.Errorf("%s=%q: expected error", EnvSurrealAllowInsecureWS, raw)
			continue
		}
		if !strings.Contains(err.Error(), EnvSurrealAllowInsecureWS) {
			t.Errorf("%s=%q: error %q does not mention %s", EnvSurrealAllowInsecureWS, raw, err, EnvSurrealAllowInsecureWS)
		}
	}
}
