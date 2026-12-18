package config

import (
	"strings"
	"testing"
	"time"
)

const testBootstrapToken = "0123456789abcdef0123456789abcdef"

func envMap(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func validEnv() map[string]string {
	return map[string]string{
		EnvSurrealURL:      "ws://127.0.0.1:18000",
		EnvSurrealUsername: "root",
		EnvSurrealPassword: "root",
		EnvBootstrapToken:  testBootstrapToken,
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(envMap(validEnv()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:8080" {
		t.Errorf("ListenAddr = %q, want %q", cfg.ListenAddr, "127.0.0.1:8080")
	}
	if cfg.SurrealNamespace != "corvo" {
		t.Errorf("SurrealNamespace = %q, want %q", cfg.SurrealNamespace, "corvo")
	}
	if cfg.SurrealDatabase != "corvo" {
		t.Errorf("SurrealDatabase = %q, want %q", cfg.SurrealDatabase, "corvo")
	}
	if cfg.PoolSize != 8 {
		t.Errorf("PoolSize = %d, want 8", cfg.PoolSize)
	}
	if cfg.RateLimitRPS != 500 {
		t.Errorf("RateLimitRPS = %v, want 500", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst != 2000 {
		t.Errorf("RateLimitBurst = %d, want 2000", cfg.RateLimitBurst)
	}
	if cfg.SurrealURL != "ws://127.0.0.1:18000" || cfg.SurrealUsername != "root" || cfg.SurrealPassword != "root" {
		t.Errorf("unexpected secrets loaded: %+v", cfg)
	}
	if cfg.BootstrapToken != testBootstrapToken {
		t.Errorf("BootstrapToken = %q, want %q", cfg.BootstrapToken, testBootstrapToken)
	}
}

func TestLoadValidCustom(t *testing.T) {
	env := map[string]string{
		EnvListenAddr:       "0.0.0.0:9090",
		EnvSurrealURL:       "wss://db.example.com:8000",
		EnvSurrealUsername:  "admin",
		EnvSurrealPassword:  "s3cr3t-password-value",
		EnvSurrealNamespace: "ns1",
		EnvSurrealDatabase:  "db1",
		EnvPoolSize:         "64",
		EnvBootstrapToken:   "0123456789abcdef0123456789abcdef",
	}
	cfg, err := Load(envMap(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{
		ListenAddr:        "0.0.0.0:9090",
		SurrealURL:        "wss://db.example.com:8000",
		SurrealUsername:   "admin",
		SurrealPassword:   "s3cr3t-password-value",
		SurrealNamespace:  "ns1",
		SurrealDatabase:   "db1",
		PoolSize:          64,
		BootstrapToken:    "0123456789abcdef0123456789abcdef",
		RateLimitRPS:      500,
		RateLimitBurst:    2000,
		EmbeddingProvider: "none",
		BackupDir:         "",
		BackupInterval:    24 * time.Hour,
		BackupRetention:   7,
		BackupPrefix:      "corvo",
	}
	if cfg != want {
		t.Errorf("Load = %+v, want %+v", cfg, want)
	}
}

func TestLoadPoolBoundsAccepted(t *testing.T) {
	for _, value := range []string{"1", "64"} {
		env := validEnv()
		env[EnvPoolSize] = value
		if _, err := Load(envMap(env)); err != nil {
			t.Errorf("PoolSize %s: unexpected error: %v", value, err)
		}
	}
}

func TestLoadMissingOrWeakSecrets(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(map[string]string)
		secret   string
		wantText string
	}{
		{
			name:     "missing url",
			mutate:   func(env map[string]string) { delete(env, EnvSurrealURL) },
			wantText: EnvSurrealURL,
		},
		{
			name:     "blank url",
			mutate:   func(env map[string]string) { env[EnvSurrealURL] = "   " },
			wantText: EnvSurrealURL,
		},
		{
			name:     "missing username",
			mutate:   func(env map[string]string) { delete(env, EnvSurrealUsername) },
			wantText: EnvSurrealUsername,
		},
		{
			name:     "blank username",
			mutate:   func(env map[string]string) { env[EnvSurrealUsername] = " \t " },
			wantText: EnvSurrealUsername,
		},
		{
			name:     "missing password",
			mutate:   func(env map[string]string) { delete(env, EnvSurrealPassword) },
			wantText: EnvSurrealPassword,
		},
		{
			name:     "blank password",
			mutate:   func(env map[string]string) { env[EnvSurrealPassword] = "   " },
			wantText: EnvSurrealPassword,
		},
		{
			name:     "missing bootstrap token",
			mutate:   func(env map[string]string) { delete(env, EnvBootstrapToken) },
			wantText: EnvBootstrapToken,
		},
		{
			name:     "blank bootstrap token",
			mutate:   func(env map[string]string) { env[EnvBootstrapToken] = "    " },
			wantText: EnvBootstrapToken,
		},
		{
			name: "short bootstrap token",
			mutate: func(env map[string]string) {
				env[EnvBootstrapToken] = "short-secret-value-0123456789ab"
			},
			secret:   "short-secret-value-0123456789ab",
			wantText: EnvBootstrapToken,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := validEnv()
			tc.mutate(env)
			_, err := Load(envMap(env))
			if err == nil {
				t.Fatalf("Load: expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Errorf("error %q does not mention %q", err, tc.wantText)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Errorf("error leaks secret value: %q", err)
			}
			for _, secret := range []string{env[EnvSurrealPassword], env[EnvBootstrapToken]} {
				if secret != "" && strings.TrimSpace(secret) != "" && strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks secret value %q: %q", secret, err)
				}
			}
		})
	}
}

func TestLoadInvalidURL(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:18000",
		"https://127.0.0.1:18000",
		"127.0.0.1:18000",
		"ws://",
		"not a url",
		"ws://bad host:18000",
		"ws://[::1",
	} {
		env := validEnv()
		env[EnvSurrealURL] = raw
		if _, err := Load(envMap(env)); err == nil {
			t.Errorf("URL %q: expected error, got nil", raw)
		}
	}
}

func TestLoadInvalidPoolSize(t *testing.T) {
	for _, raw := range []string{"0", "-1", "65", "abc", " ", "8.5"} {
		env := validEnv()
		env[EnvPoolSize] = raw
		if _, err := Load(envMap(env)); err == nil {
			t.Errorf("PoolSize %q: expected error, got nil", raw)
		}
	}
}

func TestLoadInvalidListenAddr(t *testing.T) {
	env := validEnv()
	env[EnvListenAddr] = "   "
	if _, err := Load(envMap(env)); err == nil {
		t.Fatalf("expected error for blank ListenAddr, got nil")
	}
}

func TestLoadRateLimitConfig(t *testing.T) {
	env := validEnv()
	env[EnvRateLimitRPS] = "12.5"
	env[EnvRateLimitBurst] = "42"
	cfg, err := Load(envMap(env))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RateLimitRPS != 12.5 || cfg.RateLimitBurst != 42 {
		t.Fatalf("rate limit config = %v/%d, want 12.5/42", cfg.RateLimitRPS, cfg.RateLimitBurst)
	}

	for _, raw := range []string{"0", "-1", "abc", "NaN", "Inf", "+Inf", " ", "1.5x"} {
		env := validEnv()
		env[EnvRateLimitRPS] = raw
		_, err := Load(envMap(env))
		if err == nil {
			t.Errorf("RateLimitRPS %q: expected error, got nil", raw)
			continue
		}
		if !strings.Contains(err.Error(), EnvRateLimitRPS) {
			t.Errorf("RateLimitRPS %q: error %q does not mention %s", raw, err, EnvRateLimitRPS)
		}
	}
	for _, raw := range []string{"0", "-1", "1.5", "abc", " ", "999999999999999999999999"} {
		env := validEnv()
		env[EnvRateLimitBurst] = raw
		_, err := Load(envMap(env))
		if err == nil {
			t.Errorf("RateLimitBurst %q: expected error, got nil", raw)
			continue
		}
		if !strings.Contains(err.Error(), EnvRateLimitBurst) {
			t.Errorf("RateLimitBurst %q: error %q does not mention %s", raw, err, EnvRateLimitBurst)
		}
	}
}

func TestLoadBackupConfig(t *testing.T) {
	env := validEnv()
	cfg, err := Load(envMap(env))
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	if cfg.BackupDir != "" || cfg.BackupInterval != 24*time.Hour || cfg.BackupRetention != 7 || cfg.BackupPrefix != "corvo" {
		t.Fatalf("backup defaults = %+v", cfg)
	}

	env[EnvBackupDir] = " /var/lib/corvo/backups "
	env[EnvBackupInterval] = "6h"
	env[EnvBackupRetention] = "3"
	env[EnvBackupPrefix] = "prod.corvo_1"
	cfg, err = Load(envMap(env))
	if err != nil {
		t.Fatalf("Load custom backup config: %v", err)
	}
	if cfg.BackupDir != "/var/lib/corvo/backups" || cfg.BackupInterval != 6*time.Hour ||
		cfg.BackupRetention != 3 || cfg.BackupPrefix != "prod.corvo_1" {
		t.Fatalf("custom backup config = %+v", cfg)
	}

	invalid := []struct {
		env  string
		raw  string
		want string
	}{
		{EnvBackupDir, "   ", EnvBackupDir},
		{EnvBackupInterval, "0s", EnvBackupInterval},
		{EnvBackupInterval, "-1m", EnvBackupInterval},
		{EnvBackupInterval, "30s", EnvBackupInterval},
		{EnvBackupInterval, "not-a-duration", EnvBackupInterval},
		{EnvBackupRetention, "0", EnvBackupRetention},
		{EnvBackupRetention, "-2", EnvBackupRetention},
		{EnvBackupRetention, "abc", EnvBackupRetention},
		{EnvBackupPrefix, " ", EnvBackupPrefix},
		{EnvBackupPrefix, "../evil", EnvBackupPrefix},
		{EnvBackupPrefix, "bad prefix", EnvBackupPrefix},
		{EnvBackupPrefix, "-leading", EnvBackupPrefix},
	}
	for _, tc := range invalid {
		env := validEnv()
		env[tc.env] = tc.raw
		_, err := Load(envMap(env))
		if err == nil {
			t.Errorf("%s=%q: expected error, got nil", tc.env, tc.raw)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s=%q: error %q does not mention %s", tc.env, tc.raw, err, tc.want)
		}
	}
}

func TestLoadEnv(t *testing.T) {
	t.Setenv(EnvListenAddr, "127.0.0.1:9999")
	t.Setenv(EnvSurrealURL, "ws://127.0.0.1:18000")
	t.Setenv(EnvSurrealUsername, "envuser")
	t.Setenv(EnvSurrealPassword, "envpass")
	t.Setenv(EnvSurrealNamespace, "envns")
	t.Setenv(EnvSurrealDatabase, "envdb")
	t.Setenv(EnvPoolSize, "3")
	t.Setenv(EnvBootstrapToken, testBootstrapToken)

	cfg, err := LoadEnv()
	if err != nil {
		t.Fatalf("LoadEnv: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9999" || cfg.SurrealUsername != "envuser" || cfg.SurrealPassword != "envpass" ||
		cfg.SurrealNamespace != "envns" || cfg.SurrealDatabase != "envdb" || cfg.PoolSize != 3 ||
		cfg.BootstrapToken != testBootstrapToken {
		t.Errorf("unexpected config: %+v", cfg)
	}
}
