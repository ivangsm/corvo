// Package config loads and validates Corvo's process configuration.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	EnvListenAddr       = "CORVO_LISTEN_ADDR"
	EnvSurrealURL       = "CORVO_SURREAL_URL"
	EnvSurrealUsername  = "CORVO_SURREAL_USERNAME"
	EnvSurrealPassword  = "CORVO_SURREAL_PASSWORD"
	EnvSurrealNamespace = "CORVO_SURREAL_NAMESPACE"
	EnvSurrealDatabase  = "CORVO_SURREAL_DATABASE"
	EnvPoolSize         = "CORVO_POOL_SIZE"
	EnvBootstrapToken   = "CORVO_BOOTSTRAP_TOKEN"

	EnvEmbeddingProvider = "CORVO_EMBEDDING_PROVIDER"
	EnvEmbeddingBaseURL  = "CORVO_EMBEDDING_BASE_URL"
	EnvEmbeddingModel    = "CORVO_EMBEDDING_MODEL"
	EnvEmbeddingAPIKey   = "CORVO_EMBEDDING_API_KEY"

	defaultListenAddr       = "127.0.0.1:8080"
	defaultSurrealNamespace = "corvo"
	defaultSurrealDatabase  = "corvo"
	defaultPoolSize         = 8

	defaultEmbeddingProvider      = "none"
	embeddingProviderNone         = "none"
	embeddingProviderOpenAICompat = "openai-compatible"

	minPoolSize          = 1
	maxPoolSize          = 64
	minBootstrapTokenLen = 32
)

// Config holds the server's runtime configuration.
type Config struct {
	ListenAddr        string
	SurrealURL        string
	SurrealUsername   string
	SurrealPassword   string
	SurrealNamespace  string
	SurrealDatabase   string
	PoolSize          int
	BootstrapToken    string
	EmbeddingProvider string
	EmbeddingBaseURL  string
	EmbeddingModel    string
	EmbeddingAPIKey   string
}

// LoadEnv loads configuration from the process environment using Load.
func LoadEnv() (Config, error) {
	return Load(os.Getenv)
}

// Load builds and validates a Config from getenv. Secrets have no defaults and
// are required; error messages never include secret values.
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		return Config{}, errors.New("config: getenv function must not be nil")
	}

	cfg := Config{
		ListenAddr:        defaultListenAddr,
		SurrealNamespace:  defaultSurrealNamespace,
		SurrealDatabase:   defaultSurrealDatabase,
		PoolSize:          defaultPoolSize,
		EmbeddingProvider: defaultEmbeddingProvider,
	}

	if raw := getenv(EnvListenAddr); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s must not be blank", EnvListenAddr)
		}
		cfg.ListenAddr = trimmed
	}

	if raw := getenv(EnvSurrealURL); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s is required", EnvSurrealURL)
		}
		if err := validateSurrealURL(trimmed); err != nil {
			return Config{}, err
		}
		cfg.SurrealURL = trimmed
	} else {
		return Config{}, fmt.Errorf("config: %s is required", EnvSurrealURL)
	}

	username, err := requiredSecret(getenv, EnvSurrealUsername, "username")
	if err != nil {
		return Config{}, err
	}
	cfg.SurrealUsername = username

	password, err := requiredSecret(getenv, EnvSurrealPassword, "password")
	if err != nil {
		return Config{}, err
	}
	cfg.SurrealPassword = password

	if v := strings.TrimSpace(getenv(EnvSurrealNamespace)); v != "" {
		cfg.SurrealNamespace = v
	}
	if v := strings.TrimSpace(getenv(EnvSurrealDatabase)); v != "" {
		cfg.SurrealDatabase = v
	}

	if raw := getenv(EnvPoolSize); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s must be an integer between %d and %d", EnvPoolSize, minPoolSize, maxPoolSize)
		}
		n, convErr := strconv.Atoi(trimmed)
		if convErr != nil {
			return Config{}, fmt.Errorf("config: %s must be an integer between %d and %d", EnvPoolSize, minPoolSize, maxPoolSize)
		}
		if n < minPoolSize || n > maxPoolSize {
			return Config{}, fmt.Errorf("config: %s must be between %d and %d", EnvPoolSize, minPoolSize, maxPoolSize)
		}
		cfg.PoolSize = n
	}

	rawToken := getenv(EnvBootstrapToken)
	if strings.TrimSpace(rawToken) == "" {
		return Config{}, fmt.Errorf("config: %s is required", EnvBootstrapToken)
	}
	if len(strings.TrimSpace(rawToken)) < minBootstrapTokenLen {
		return Config{}, fmt.Errorf("config: %s must be at least %d characters", EnvBootstrapToken, minBootstrapTokenLen)
	}
	cfg.BootstrapToken = rawToken

	if err := loadEmbeddingConfig(getenv, &cfg); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func loadEmbeddingConfig(getenv func(string) string, cfg *Config) error {
	provider := defaultEmbeddingProvider
	if raw := strings.TrimSpace(getenv(EnvEmbeddingProvider)); raw != "" {
		provider = strings.ToLower(raw)
	}
	switch provider {
	case embeddingProviderNone:
		for _, envName := range []string{EnvEmbeddingBaseURL, EnvEmbeddingModel, EnvEmbeddingAPIKey} {
			if strings.TrimSpace(getenv(envName)) != "" {
				return fmt.Errorf("config: %s is only valid with %s=%s", envName, EnvEmbeddingProvider, embeddingProviderOpenAICompat)
			}
		}
		cfg.EmbeddingProvider = embeddingProviderNone
		return nil
	case embeddingProviderOpenAICompat:
		baseURL := strings.TrimSpace(getenv(EnvEmbeddingBaseURL))
		if baseURL == "" {
			return fmt.Errorf("config: %s is required when %s=%s", EnvEmbeddingBaseURL, EnvEmbeddingProvider, embeddingProviderOpenAICompat)
		}
		if err := validateEmbeddingBaseURL(baseURL); err != nil {
			return err
		}
		model := strings.TrimSpace(getenv(EnvEmbeddingModel))
		if model == "" {
			return fmt.Errorf("config: %s is required when %s=%s", EnvEmbeddingModel, EnvEmbeddingProvider, embeddingProviderOpenAICompat)
		}
		apiKey := getenv(EnvEmbeddingAPIKey)
		if strings.TrimSpace(apiKey) == "" {
			return fmt.Errorf("config: %s is required when %s=%s", EnvEmbeddingAPIKey, EnvEmbeddingProvider, embeddingProviderOpenAICompat)
		}
		cfg.EmbeddingProvider = embeddingProviderOpenAICompat
		cfg.EmbeddingBaseURL = baseURL
		cfg.EmbeddingModel = model
		cfg.EmbeddingAPIKey = apiKey
		return nil
	default:
		return fmt.Errorf("config: %s must be %s or %s", EnvEmbeddingProvider, embeddingProviderNone, embeddingProviderOpenAICompat)
	}
}

func validateEmbeddingBaseURL(raw string) error {
	if strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("config: %s must not include a query or fragment", EnvEmbeddingBaseURL)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("config: %s must be a valid http:// or https:// URL", EnvEmbeddingBaseURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("config: %s must use the http or https scheme", EnvEmbeddingBaseURL)
	}
	if u.Host == "" {
		return fmt.Errorf("config: %s must include a host", EnvEmbeddingBaseURL)
	}
	if u.User != nil {
		return fmt.Errorf("config: %s must not include userinfo", EnvEmbeddingBaseURL)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("config: %s must not include a query or fragment", EnvEmbeddingBaseURL)
	}
	return nil
}

func requiredSecret(getenv func(string) string, envName, label string) (string, error) {
	value := getenv(envName)
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("config: %s (%s) is required", envName, label)
	}
	return value, nil
}

func validateSurrealURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("config: %s must be a valid ws:// or wss:// URL", EnvSurrealURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return fmt.Errorf("config: %s must use the ws or wss scheme", EnvSurrealURL)
	}
	if u.Host == "" {
		return fmt.Errorf("config: %s must include a host", EnvSurrealURL)
	}
	return nil
}
