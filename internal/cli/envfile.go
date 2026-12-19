package cli

import (
	"os"
	"path/filepath"
	"strings"
)

var corvoEnvFileKeys = map[string]bool{
	"CORVO_URL":             true,
	"CORVO_TOKEN":           true,
	"CORVO_PROJECT_ID":      true,
	"CORVO_BOOTSTRAP_TOKEN": true,
	"CORVO_OPENCODE_ENV":    true,
}

func loadOpenCodeEnv(getenv func(string) string) map[string]string {
	if getenv == nil {
		return nil
	}
	path := strings.TrimSpace(getenv("CORVO_OPENCODE_ENV"))
	if path == "" {
		home := strings.TrimSpace(getenv("HOME"))
		if home == "" {
			return nil
		}
		path = filepath.Join(home, ".config", "corvo", "opencode.env")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		idx := strings.Index(trimmed, "=")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:idx])
		if !corvoEnvFileKeys[key] {
			continue
		}
		out[key] = strings.TrimSpace(trimmed[idx+1:])
	}
	return out
}
