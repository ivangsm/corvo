// Package config loads and validates Corvo's process configuration.
package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	EnvListenAddr             = "CORVO_LISTEN_ADDR"
	EnvSurrealURL             = "CORVO_SURREAL_URL"
	EnvSurrealUsername        = "CORVO_SURREAL_USERNAME"
	EnvSurrealPassword        = "CORVO_SURREAL_PASSWORD"
	EnvSurrealAllowInsecureWS = "CORVO_SURREAL_ALLOW_INSECURE_WS"
	EnvSurrealNamespace       = "CORVO_SURREAL_NAMESPACE"
	EnvSurrealDatabase        = "CORVO_SURREAL_DATABASE"
	EnvPoolSize               = "CORVO_POOL_SIZE"
	EnvBootstrapToken         = "CORVO_BOOTSTRAP_TOKEN"
	EnvRateLimitRPS           = "CORVO_RATE_LIMIT_RPS"
	EnvRateLimitBurst         = "CORVO_RATE_LIMIT_BURST"

	EnvEmbeddingProvider = "CORVO_EMBEDDING_PROVIDER"
	EnvEmbeddingBaseURL  = "CORVO_EMBEDDING_BASE_URL"
	EnvEmbeddingModel    = "CORVO_EMBEDDING_MODEL"
	EnvEmbeddingAPIKey   = "CORVO_EMBEDDING_API_KEY"

	EnvBackupDir       = "CORVO_BACKUP_DIR"
	EnvBackupInterval  = "CORVO_BACKUP_INTERVAL"
	EnvBackupRetention = "CORVO_BACKUP_RETENTION"
	EnvBackupPrefix    = "CORVO_BACKUP_PREFIX"

	defaultListenAddr       = "127.0.0.1:8080"
	defaultSurrealNamespace = "corvo"
	defaultSurrealDatabase  = "corvo"
	defaultPoolSize         = 8
	defaultRateLimitRPS     = 500.0
	defaultRateLimitBurst   = 2000

	defaultEmbeddingProvider      = "none"
	embeddingProviderNone         = "none"
	embeddingProviderOpenAICompat = "openai-compatible"

	defaultBackupInterval  = 24 * time.Hour
	minBackupInterval      = time.Minute
	defaultBackupRetention = 7
	defaultBackupPrefix    = "corvo"
	maxBackupPrefixLen     = 64

	minPoolSize          = 1
	maxPoolSize          = 64
	minBootstrapTokenLen = 32
)

// Config holds the server's runtime configuration.
type Config struct {
	ListenAddr             string
	SurrealURL             string
	SurrealUsername        string
	SurrealPassword        string
	SurrealAllowInsecureWS bool
	SurrealNamespace       string
	SurrealDatabase        string
	PoolSize               int
	BootstrapToken         string
	RateLimitRPS           float64
	RateLimitBurst         int
	EmbeddingProvider      string
	EmbeddingBaseURL       string
	EmbeddingModel         string
	EmbeddingAPIKey        string

	// BackupDir is the destination directory for automated backups. Empty
	// disables backups and corvod logs that fact explicitly at startup.
	BackupDir       string
	BackupInterval  time.Duration
	BackupRetention int
	BackupPrefix    string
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
		RateLimitRPS:      defaultRateLimitRPS,
		RateLimitBurst:    defaultRateLimitBurst,
		EmbeddingProvider: defaultEmbeddingProvider,
		BackupInterval:    defaultBackupInterval,
		BackupRetention:   defaultBackupRetention,
		BackupPrefix:      defaultBackupPrefix,
	}

	if raw := getenv(EnvListenAddr); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s must not be blank", EnvListenAddr)
		}
		cfg.ListenAddr = trimmed
	}

	allowInsecureWS, err := optionalBool(getenv, EnvSurrealAllowInsecureWS)
	if err != nil {
		return Config{}, err
	}
	cfg.SurrealAllowInsecureWS = allowInsecureWS

	if raw := getenv(EnvSurrealURL); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s is required", EnvSurrealURL)
		}
		if err := validateSurrealURL(trimmed, allowInsecureWS); err != nil {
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

	if raw := getenv(EnvRateLimitRPS); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s must be a positive number", EnvRateLimitRPS)
		}
		n, convErr := strconv.ParseFloat(trimmed, 64)
		if convErr != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return Config{}, fmt.Errorf("config: %s must be a positive number", EnvRateLimitRPS)
		}
		cfg.RateLimitRPS = n
	}
	if raw := getenv(EnvRateLimitBurst); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return Config{}, fmt.Errorf("config: %s must be a positive integer", EnvRateLimitBurst)
		}
		n, convErr := strconv.Atoi(trimmed)
		if convErr != nil || n <= 0 {
			return Config{}, fmt.Errorf("config: %s must be a positive integer", EnvRateLimitBurst)
		}
		cfg.RateLimitBurst = n
	}

	rawToken := getenv(EnvBootstrapToken)
	trimmedToken := strings.TrimSpace(rawToken)
	if trimmedToken == "" {
		return Config{}, fmt.Errorf("config: %s is required", EnvBootstrapToken)
	}
	if rawToken != trimmedToken {
		return Config{}, fmt.Errorf("config: %s must not have leading or trailing whitespace", EnvBootstrapToken)
	}
	if len(trimmedToken) < minBootstrapTokenLen {
		return Config{}, fmt.Errorf("config: %s must be at least %d characters", EnvBootstrapToken, minBootstrapTokenLen)
	}
	if isDegenerateToken(trimmedToken) {
		return Config{}, fmt.Errorf("config: %s must not be a degenerate repeated token", EnvBootstrapToken)
	}
	cfg.BootstrapToken = rawToken

	if err := loadEmbeddingConfig(getenv, &cfg); err != nil {
		return Config{}, err
	}
	if err := loadBackupConfig(getenv, &cfg); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func loadBackupConfig(getenv func(string) string, cfg *Config) error {
	if raw := getenv(EnvBackupDir); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return fmt.Errorf("config: %s must not be blank", EnvBackupDir)
		}
		if strings.ContainsRune(trimmed, 0) {
			return fmt.Errorf("config: %s must not contain NUL bytes", EnvBackupDir)
		}
		cfg.BackupDir = trimmed
	}
	if raw := getenv(EnvBackupInterval); raw != "" {
		trimmed := strings.TrimSpace(raw)
		d, err := time.ParseDuration(trimmed)
		if trimmed == "" || err != nil || d < minBackupInterval {
			return fmt.Errorf("config: %s must be a Go duration of at least %s", EnvBackupInterval, minBackupInterval)
		}
		cfg.BackupInterval = d
	}
	if raw := getenv(EnvBackupRetention); raw != "" {
		trimmed := strings.TrimSpace(raw)
		n, err := strconv.Atoi(trimmed)
		if trimmed == "" || err != nil || n < 1 {
			return fmt.Errorf("config: %s must be an integer of at least 1", EnvBackupRetention)
		}
		cfg.BackupRetention = n
	}
	if raw := getenv(EnvBackupPrefix); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if err := validateBackupPrefix(trimmed); err != nil {
			return err
		}
		cfg.BackupPrefix = trimmed
	}
	return nil
}

func validateBackupPrefix(prefix string) error {
	if prefix == "" || len(prefix) > maxBackupPrefixLen {
		return fmt.Errorf("config: %s must be between 1 and %d characters", EnvBackupPrefix, maxBackupPrefixLen)
	}
	for i, r := range prefix {
		alnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		allowed := alnum || (i > 0 && (r == '-' || r == '_' || r == '.'))
		if !allowed {
			return fmt.Errorf("config: %s must start with a letter or digit and contain only letters, digits, '.', '_' or '-'", EnvBackupPrefix)
		}
	}
	return nil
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
	if scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return fmt.Errorf("config: %s must use https for non-loopback hosts", EnvEmbeddingBaseURL)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func requiredSecret(getenv func(string) string, envName, label string) (string, error) {
	value := getenv(envName)
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("config: %s (%s) is required", envName, label)
	}
	return value, nil
}

func isDegenerateToken(value string) bool {
	if value == "" {
		return true
	}
	var first rune
	for i, r := range value {
		if i == 0 {
			first = r
			continue
		}
		if r != first {
			return false
		}
	}
	return true
}

func optionalBool(getenv func(string) string, envName string) (bool, error) {
	raw := strings.TrimSpace(getenv(envName))
	if raw == "" {
		return false, nil
	}
	switch strings.ToLower(raw) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("config: %s must be true or false", envName)
	}
}

func validateSurrealURL(raw string, allowInsecureWS bool) error {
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
	if scheme == "ws" && !isLoopbackHost(u.Hostname()) && !allowInsecureWS {
		return fmt.Errorf("config: %s must use wss for non-loopback hosts (or set %s=true for a trusted internal network)", EnvSurrealURL, EnvSurrealAllowInsecureWS)
	}
	return nil
}
