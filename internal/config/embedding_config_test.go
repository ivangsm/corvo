package config

import (
	"strings"
	"testing"
)

func TestLoadEmbeddingDefaultsNone(t *testing.T) {
	cfg, err := Load(envMap(validEnv()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.EmbeddingProvider != "none" {
		t.Errorf("EmbeddingProvider = %q, want none", cfg.EmbeddingProvider)
	}
	if cfg.EmbeddingBaseURL != "" || cfg.EmbeddingModel != "" || cfg.EmbeddingAPIKey != "" {
		t.Errorf("unexpected embedding fields: %+v", cfg)
	}
}

func TestLoadEmbeddingValidOpenAICompatible(t *testing.T) {
	const key = "sk-test-secret-value-1234567890"
	env := validEnv()
	env[EnvEmbeddingProvider] = "  OpenAI-Compatible  "
	env[EnvEmbeddingBaseURL] = " https://api.example.com:8443/v1 "
	env[EnvEmbeddingModel] = " text-embedding-3-small "
	env[EnvEmbeddingAPIKey] = key

	cfg, err := Load(envMap(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.EmbeddingProvider != "openai-compatible" {
		t.Errorf("EmbeddingProvider = %q", cfg.EmbeddingProvider)
	}
	if cfg.EmbeddingBaseURL != "https://api.example.com:8443/v1" {
		t.Errorf("EmbeddingBaseURL = %q", cfg.EmbeddingBaseURL)
	}
	if cfg.EmbeddingModel != "text-embedding-3-small" {
		t.Errorf("EmbeddingModel = %q", cfg.EmbeddingModel)
	}
	if cfg.EmbeddingAPIKey != key {
		t.Errorf("EmbeddingAPIKey = %q, want configured key", cfg.EmbeddingAPIKey)
	}
}

func TestLoadEmbeddingNoneIgnoresBlankVariables(t *testing.T) {
	env := validEnv()
	env[EnvEmbeddingProvider] = " NONE "
	env[EnvEmbeddingBaseURL] = "   "
	env[EnvEmbeddingModel] = "\t"
	env[EnvEmbeddingAPIKey] = "\n "
	cfg, err := Load(envMap(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.EmbeddingProvider != "none" {
		t.Errorf("EmbeddingProvider = %q, want none", cfg.EmbeddingProvider)
	}
	if cfg.EmbeddingBaseURL != "" || cfg.EmbeddingModel != "" || cfg.EmbeddingAPIKey != "" {
		t.Errorf("unexpected embedding fields: %+v", cfg)
	}
}

func TestLoadEmbeddingConflictingVariablesWithNone(t *testing.T) {
	for _, envName := range []string{EnvEmbeddingBaseURL, EnvEmbeddingModel, EnvEmbeddingAPIKey} {
		t.Run(envName, func(t *testing.T) {
			env := validEnv()
			env[EnvEmbeddingProvider] = "none"
			env[envName] = "configured"
			_, err := Load(envMap(env))
			if err == nil {
				t.Fatalf("Load: expected error, got nil")
			}
			if !strings.Contains(err.Error(), envName) || !strings.Contains(err.Error(), "openai-compatible") {
				t.Errorf("error = %q, want mention of %s and openai-compatible", err, envName)
			}
		})
	}
}

func TestLoadEmbeddingUnknownProvider(t *testing.T) {
	for _, value := range []string{"openai", "cohere", "openai-compatible-v2", "http"} {
		env := validEnv()
		env[EnvEmbeddingProvider] = value
		_, err := Load(envMap(env))
		if err == nil {
			t.Errorf("provider %q: expected error, got nil", value)
			continue
		}
		if !strings.Contains(err.Error(), EnvEmbeddingProvider) {
			t.Errorf("provider %q: error %q does not mention %s", value, err, EnvEmbeddingProvider)
		}
	}
}

func TestLoadEmbeddingMissingRequiredFields(t *testing.T) {
	valid := func() map[string]string {
		env := validEnv()
		env[EnvEmbeddingProvider] = "openai-compatible"
		env[EnvEmbeddingBaseURL] = "https://api.example.com/v1"
		env[EnvEmbeddingModel] = "text-embedding-3-small"
		env[EnvEmbeddingAPIKey] = "sk-secret-key-value"
		return env
	}

	tests := []struct {
		name     string
		envName  string
		mutate   func(map[string]string)
		wantText string
	}{
		{
			name:    "missing base url",
			envName: EnvEmbeddingBaseURL,
			mutate:  func(env map[string]string) { delete(env, EnvEmbeddingBaseURL) },
		},
		{
			name:    "blank base url",
			envName: EnvEmbeddingBaseURL,
			mutate:  func(env map[string]string) { env[EnvEmbeddingBaseURL] = "   " },
		},
		{
			name:    "missing model",
			envName: EnvEmbeddingModel,
			mutate:  func(env map[string]string) { delete(env, EnvEmbeddingModel) },
		},
		{
			name:    "blank model",
			envName: EnvEmbeddingModel,
			mutate:  func(env map[string]string) { env[EnvEmbeddingModel] = " \t " },
		},
		{
			name:    "missing api key",
			envName: EnvEmbeddingAPIKey,
			mutate:  func(env map[string]string) { delete(env, EnvEmbeddingAPIKey) },
		},
		{
			name:    "empty api key",
			envName: EnvEmbeddingAPIKey,
			mutate:  func(env map[string]string) { env[EnvEmbeddingAPIKey] = "" },
		},
		{
			name:    "whitespace api key",
			envName: EnvEmbeddingAPIKey,
			mutate:  func(env map[string]string) { env[EnvEmbeddingAPIKey] = " \t\n " },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := valid()
			tc.mutate(env)
			_, err := Load(envMap(env))
			if err == nil {
				t.Fatalf("Load: expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.envName) {
				t.Errorf("error %q does not mention %q", err, tc.envName)
			}
			for _, secret := range []string{env[EnvEmbeddingAPIKey], env[EnvSurrealPassword], env[EnvBootstrapToken]} {
				if strings.TrimSpace(secret) != "" && strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks secret %q: %q", secret, err)
				}
			}
		})
	}
}

func TestLoadEmbeddingInvalidBaseURL(t *testing.T) {
	const secret = "sk-url-test-secret-abc123"
	for _, raw := range []string{
		"ftp://api.example.com/v1",
		"ws://api.example.com/v1",
		"api.example.com/v1",
		"http://",
		"https://",
		"not a url",
		"http://user:pass@api.example.com/v1",
		"https://api.example.com/v1?api_key=" + secret,
		"https://api.example.com/v1#frag",
		"https://api.example.com/v1#",
		"https://api.example.com/v1?",
	} {
		env := validEnv()
		env[EnvEmbeddingProvider] = "openai-compatible"
		env[EnvEmbeddingBaseURL] = raw
		env[EnvEmbeddingModel] = "text-embedding-3-small"
		env[EnvEmbeddingAPIKey] = secret
		_, err := Load(envMap(env))
		if err == nil {
			t.Errorf("URL %q: expected error, got nil", raw)
			continue
		}
		if !strings.Contains(err.Error(), EnvEmbeddingBaseURL) {
			t.Errorf("URL %q: error %q does not mention %s", raw, err, EnvEmbeddingBaseURL)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("URL %q: error leaks secret: %q", raw, err)
		}
	}
}

func TestLoadEmbeddingErrorNeverLeaksKey(t *testing.T) {
	const secret = "sk-never-leak-this-secret-value"
	env := validEnv()
	env[EnvEmbeddingProvider] = "openai-compatible"
	env[EnvEmbeddingBaseURL] = "ftp://bad"
	env[EnvEmbeddingModel] = "m"
	env[EnvEmbeddingAPIKey] = secret
	_, err := Load(envMap(env))
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks API key: %q", err)
	}

	env[EnvEmbeddingBaseURL] = "https://api.example.com/v1"
	env[EnvEmbeddingModel] = ""
	_, err = Load(envMap(env))
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks API key: %q", err)
	}
}
