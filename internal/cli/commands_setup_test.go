package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	opencodeassets "github.com/ivangsm/corvo/integrations/opencode"
)

func runSetupCommand(t *testing.T, args []string, env map[string]string) cliResult {
	t.Helper()
	if env == nil {
		env = map[string]string{}
	}
	var stdout, stderr bytes.Buffer
	getenv := func(key string) string { return env[key] }
	r := &runner{
		ctx:    context.Background(),
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		getenv: getenv,
	}
	err := r.dispatchSetup(args)
	res := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		res.code = ExitOK
		return res
	}
	var hr *helpRequest
	if errors.As(err, &hr) {
		res.code = ExitOK
		return res
	}
	var ue *usageError
	if errors.As(err, &ue) {
		if ue.msg != "" {
			fmt.Fprintf(&stderr, "corvo: %s\n", ue.msg)
		}
		if ue.usage != "" {
			fmt.Fprint(&stderr, ue.usage)
			if !strings.HasSuffix(ue.usage, "\n") {
				fmt.Fprintln(&stderr)
			}
		}
		res.code = ExitUsage
		res.stderr = stderr.String()
		return res
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			fmt.Fprintf(&stderr, "corvo: %s\n", ee.msg)
		}
		res.code = ee.code
		res.stderr = stderr.String()
		return res
	}
	fmt.Fprintf(&stderr, "corvo: %v\n", err)
	res.code = ExitRuntime
	res.stderr = stderr.String()
	return res
}

func decodeSetupResult(t *testing.T, stdout string) setupOpencodeResult {
	t.Helper()
	var out setupOpencodeResult
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode setup JSON: %v; stdout=%q", err, stdout)
	}
	return out
}

func assertSetupFile(t *testing.T, path string, want []byte, mode os.FileMode) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("content mismatch for %s", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode().Perm() != mode {
		t.Fatalf("mode for %s = %o, want %o", path, info.Mode().Perm(), mode)
	}
}

func assertNoSetupTokenLeak(t *testing.T, res cliResult, token string) {
	t.Helper()
	if token != "" && strings.Contains(res.stdout+res.stderr, token) {
		t.Fatalf("token leaked in output: stdout=%q stderr=%q", res.stdout, res.stderr)
	}
}

func containsSetupPath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func TestSetupOpencodeFreshInstall(t *testing.T) {
	home := t.TempDir()
	token := "setup-secret-token-12345"
	res := runSetupCommand(t, []string{
		"opencode",
		"--home", home,
		"--url", "http://127.0.0.1:9090",
		"--token", token,
		"--project", "prj_fresh",
	}, nil)
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	assertNoSetupTokenLeak(t, res, token)

	out := decodeSetupResult(t, res.stdout)
	if out.DryRun || out.SkipMCP {
		t.Fatalf("unexpected flags in result: %+v", out)
	}
	pluginPath := filepath.Join(home, ".config", "opencode", "plugins", "corvo", "index.ts")
	skillPath := filepath.Join(home, ".config", "opencode", "skills", "corvo", "SKILL.md")
	wrapperPath := filepath.Join(home, ".config", "opencode", "bin", "corvo-mcp-wrapper.sh")
	envPath := filepath.Join(home, ".config", "corvo", "opencode.env")
	configPath := filepath.Join(home, ".config", "opencode", "opencode.jsonc")
	if out.Paths.Plugin != pluginPath || out.Paths.Skill != skillPath ||
		out.Paths.Wrapper != wrapperPath || out.Paths.Env != envPath ||
		out.Paths.OpencodeConfig != configPath {
		t.Fatalf("unexpected paths: %+v", out.Paths)
	}
	for _, path := range []string{pluginPath, skillPath, wrapperPath, envPath, configPath} {
		if !containsSetupPath(out.Installed, path) {
			t.Fatalf("installed missing %s: %v", path, out.Installed)
		}
		if !containsSetupPath(out.Changed, path) {
			t.Fatalf("changed missing %s: %v", path, out.Changed)
		}
	}

	assertSetupFile(t, pluginPath, opencodeassets.Plugin, 0o644)
	assertSetupFile(t, skillPath, opencodeassets.Skill, 0o644)
	assertSetupFile(t, wrapperPath, opencodeassets.Wrapper, 0o755)

	envRaw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	wantEnv := "CORVO_URL=http://127.0.0.1:9090\nCORVO_TOKEN=" + token + "\nCORVO_PROJECT_ID=prj_fresh\n"
	if string(envRaw) != wantEnv {
		t.Fatalf("env content mismatch: got %q", string(envRaw))
	}
	assertSetupFile(t, envPath, []byte(wantEnv), 0o600)

	configRaw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(configRaw, &cfg); err != nil {
		t.Fatalf("decode config: %v; raw=%s", err, configRaw)
	}
	mcp, ok := cfg["mcp"].(map[string]any)
	if !ok {
		t.Fatalf("config mcp missing: %s", configRaw)
	}
	servers, ok := mcp["servers"].(map[string]any)
	if !ok {
		t.Fatalf("config mcp.servers missing: %s", configRaw)
	}
	corvo, ok := servers["corvo"].(map[string]any)
	if !ok {
		t.Fatalf("config mcp.servers.corvo missing: %s", configRaw)
	}
	if corvo["type"] != "local" || corvo["protocol"] != "legacy" {
		t.Fatalf("unexpected corvo entry: %+v", corvo)
	}
	command, ok := corvo["command"].([]any)
	if !ok || len(command) != 1 || command[0] != wrapperPath {
		t.Fatalf("unexpected corvo command: %+v", corvo["command"])
	}
	timeout, ok := corvo["timeout"].(map[string]any)
	if !ok || timeout["startup"] != float64(10000) || timeout["catalog"] != float64(10000) {
		t.Fatalf("unexpected timeout: %+v", corvo["timeout"])
	}
	assertSetupFile(t, configPath, configRaw, 0o644)
}

func TestSetupOpencodePreservesExistingConfigAndEnv(t *testing.T) {
	home := t.TempDir()
	opencodeDir := filepath.Join(home, ".config", "opencode")
	corvoDir := filepath.Join(home, ".config", "corvo")
	if err := os.MkdirAll(opencodeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(corvoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(opencodeDir, "opencode.jsonc")
	existingConfig := `{
  // keep existing settings
  "$schema": "https://opencode.ai/config.json",
  "theme": "tokyonight",
  "plugin": ["other-plugin"],
  "note": "keep /* not a comment */ and // slash",
  "custom": { "nested": [1, 2, 3], "url": "https://example.test/a?x=1&y=2" },
  "mcp": {
    "solidcraft": { "type": "remote", "url": "https://solidcraft.example/mcp" },
    "servers": {
      "solidcraft": { "type": "local", "command": ["/usr/local/bin/solidcraft", "--mcp"], "protocol": "legacy", "timeout": { "startup": 5000 } },
      "other": { "type": "local", "command": ["other"], "enabled": true, },
    },
  },
}`
	if err := os.WriteFile(configPath, []byte(existingConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(corvoDir, "opencode.env")
	oldToken := "old-secret-token-999"
	existingEnv := "# keep this comment\nCORVO_URL=http://old.example:8080\nCORVO_TOKEN=" + oldToken + "\nCORVO_PROJECT_ID=prj_old\nEXTRA=keep\n"
	if err := os.WriteFile(envPath, []byte(existingEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	res := runSetupCommand(t, []string{
		"opencode",
		"--home", home,
		"--url", "https://new.example/",
	}, nil)
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	assertNoSetupTokenLeak(t, res, oldToken)

	envRaw, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	envText := string(envRaw)
	for _, want := range []string{
		"# keep this comment",
		"CORVO_URL=https://new.example/",
		"CORVO_TOKEN=" + oldToken,
		"CORVO_PROJECT_ID=prj_old",
		"EXTRA=keep",
	} {
		if !strings.Contains(envText, want) {
			t.Fatalf("env missing %q: %q", want, envText)
		}
	}
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("env mode = %o, want 600", info.Mode().Perm())
	}

	configRaw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	cfg, err := decodeJSONCObject(configRaw)
	if err != nil {
		t.Fatalf("decode updated config: %v; raw=%s", err, configRaw)
	}
	if cfg["$schema"] != "https://opencode.ai/config.json" || cfg["theme"] != "tokyonight" {
		t.Fatalf("top-level keys lost: %+v", cfg)
	}
	if cfg["note"] != "keep /* not a comment */ and // slash" {
		t.Fatalf("string with comment tokens changed: %+v", cfg["note"])
	}
	plugins, ok := cfg["plugin"].([]any)
	if !ok || len(plugins) != 1 || plugins[0] != "other-plugin" {
		t.Fatalf("plugin list changed: %+v", cfg["plugin"])
	}
	custom, ok := cfg["custom"].(map[string]any)
	if !ok || custom["url"] != "https://example.test/a?x=1&y=2" {
		t.Fatalf("custom key changed: %+v", cfg["custom"])
	}
	mcp, ok := cfg["mcp"].(map[string]any)
	if !ok {
		t.Fatalf("mcp missing: %+v", cfg)
	}
	solidcraftLegacy, ok := mcp["solidcraft"].(map[string]any)
	if !ok || solidcraftLegacy["url"] != "https://solidcraft.example/mcp" {
		t.Fatalf("mcp.solidcraft legacy changed: %+v", mcp["solidcraft"])
	}
	servers, ok := mcp["servers"].(map[string]any)
	if !ok {
		t.Fatalf("mcp.servers missing: %+v", mcp)
	}
	solidcraft, ok := servers["solidcraft"].(map[string]any)
	if !ok || solidcraft["type"] != "local" {
		t.Fatalf("mcp.servers.solidcraft changed: %+v", servers["solidcraft"])
	}
	other, ok := servers["other"].(map[string]any)
	if !ok || other["enabled"] != true {
		t.Fatalf("mcp.servers.other changed: %+v", servers["other"])
	}
	if _, ok := servers["corvo"].(map[string]any); !ok {
		t.Fatalf("mcp.servers.corvo missing: %+v", servers)
	}
	info, err = os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want preserved 600", info.Mode().Perm())
	}
}

func TestSetupOpencodeEnforcesEnvModeWithoutEnvFlags(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "corvo")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(configDir, "opencode.env")
	original := "CORVO_URL=http://127.0.0.1:9090\nCORVO_TOKEN=mode-secret-token\nCORVO_PROJECT_ID=prj_mode\n"
	if err := os.WriteFile(envPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(envPath, 0o644); err != nil {
		t.Fatal(err)
	}

	res := runSetupCommand(t, []string{"opencode", "--home", home, "--skip-mcp"}, nil)
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	assertNoSetupTokenLeak(t, res, "mode-secret-token")
	out := decodeSetupResult(t, res.stdout)
	if !containsSetupPath(out.Changed, envPath) {
		t.Fatalf("changed = %v, want env path %s", out.Changed, envPath)
	}
	got, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Fatalf("env content changed when only enforcing mode: %q", got)
	}
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("env mode = %o, want 600", info.Mode().Perm())
	}
}

func TestSetupOpencodeIdempotent(t *testing.T) {
	home := t.TempDir()
	args := []string{
		"opencode",
		"--home", home,
		"--url", "http://127.0.0.1:9090",
		"--token", "idempotent-secret",
		"--project", "prj_idem",
	}
	first := runSetupCommand(t, args, nil)
	if first.code != ExitOK {
		t.Fatalf("first run exit = %d; stderr=%s", first.code, first.stderr)
	}
	firstOut := decodeSetupResult(t, first.stdout)
	if len(firstOut.Changed) == 0 {
		t.Fatalf("first run reported no changes")
	}
	paths := []string{
		firstOut.Paths.Plugin,
		firstOut.Paths.Skill,
		firstOut.Paths.Wrapper,
		firstOut.Paths.Env,
		firstOut.Paths.OpencodeConfig,
	}
	snapshot := map[string][]byte{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		snapshot[path] = raw
	}

	second := runSetupCommand(t, args, nil)
	if second.code != ExitOK {
		t.Fatalf("second run exit = %d; stderr=%s", second.code, second.stderr)
	}
	assertNoSetupTokenLeak(t, second, "idempotent-secret")
	secondOut := decodeSetupResult(t, second.stdout)
	if len(secondOut.Changed) != 0 {
		t.Fatalf("second run changed files: %v", secondOut.Changed)
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s after second run: %v", path, err)
		}
		if !bytes.Equal(raw, snapshot[path]) {
			t.Fatalf("content changed on second run: %s", path)
		}
	}
}

func TestSetupOpencodeDryRun(t *testing.T) {
	home := t.TempDir()
	token := "dry-run-secret-token"
	res := runSetupCommand(t, []string{
		"opencode",
		"--home", home,
		"--url", "http://127.0.0.1:9090",
		"--token", token,
		"--project", "prj_dry",
		"--dry-run",
	}, nil)
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	assertNoSetupTokenLeak(t, res, token)
	out := decodeSetupResult(t, res.stdout)
	if !out.DryRun {
		t.Fatalf("dry_run = false, want true")
	}
	if len(out.Changed) != 5 {
		t.Fatalf("changed = %v, want all 5 targets", out.Changed)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("dry-run created files: %v", entries)
	}
}

func TestSetupOpencodeSkipMCP(t *testing.T) {
	home := t.TempDir()
	opencodeDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(opencodeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(opencodeDir, "opencode.jsonc")
	existing := []byte(`{"theme":"untouched"}` + "\n")
	if err := os.WriteFile(configPath, existing, 0o644); err != nil {
		t.Fatal(err)
	}

	res := runSetupCommand(t, []string{
		"opencode",
		"--home", home,
		"--token", "skip-mcp-secret",
		"--project", "prj_skip",
		"--skip-mcp",
	}, nil)
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	assertNoSetupTokenLeak(t, res, "skip-mcp-secret")
	out := decodeSetupResult(t, res.stdout)
	if !out.SkipMCP {
		t.Fatalf("skip_mcp = false, want true")
	}
	if out.Paths.OpencodeConfig != "" {
		t.Fatalf("opencode config path reported with skip-mcp: %q", out.Paths.OpencodeConfig)
	}
	if containsSetupPath(out.Installed, configPath) || containsSetupPath(out.Changed, configPath) {
		t.Fatalf("config listed with skip-mcp: installed=%v changed=%v", out.Installed, out.Changed)
	}
	got, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, existing) {
		t.Fatalf("config modified with skip-mcp: %s", got)
	}
	if _, err := os.Stat(out.Paths.Plugin); err != nil {
		t.Fatalf("plugin not installed: %v", err)
	}
	if _, err := os.Stat(out.Paths.Env); err != nil {
		t.Fatalf("env not installed: %v", err)
	}

	freshHome := t.TempDir()
	fresh := runSetupCommand(t, []string{"opencode", "--home", freshHome, "--skip-mcp"}, nil)
	if fresh.code != ExitOK {
		t.Fatalf("fresh skip-mcp exit = %d; stderr=%s", fresh.code, fresh.stderr)
	}
	if _, err := os.Stat(filepath.Join(freshHome, ".config", "opencode", "opencode.jsonc")); !os.IsNotExist(err) {
		t.Fatalf("config created with skip-mcp: err=%v", err)
	}
}

func TestSetupOpencodeUsesExistingJSONConfig(t *testing.T) {
	home := t.TempDir()
	opencodeDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(opencodeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(opencodeDir, "opencode.json")
	existing := []byte(`{"theme":"keep","mcp":{"servers":{"other":{"type":"local","command":["other"]}}}}` + "\n")
	if err := os.WriteFile(jsonPath, existing, 0o600); err != nil {
		t.Fatal(err)
	}

	res := runSetupCommand(t, []string{"opencode", "--home", home, "--project", "prj_json"}, nil)
	if res.code != ExitOK {
		t.Fatalf("exit code = %d; stderr=%s", res.code, res.stderr)
	}
	out := decodeSetupResult(t, res.stdout)
	if out.Paths.OpencodeConfig != jsonPath {
		t.Fatalf("config path = %q, want %q", out.Paths.OpencodeConfig, jsonPath)
	}
	if _, err := os.Stat(filepath.Join(opencodeDir, "opencode.jsonc")); !os.IsNotExist(err) {
		t.Fatalf("opencode.jsonc should not be created: err=%v", err)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg["theme"] != "keep" {
		t.Fatalf("existing key lost: %+v", cfg)
	}
	info, err := os.Stat(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}
}

func TestSetupOpencodeInvalidConfigDoesNotModify(t *testing.T) {
	token := "invalid-config-secret"
	cases := []struct {
		name    string
		content string
	}{
		{name: "malformed_json", content: `{"mcp": {"servers": {`},
		{name: "unterminated_comment", content: `{"theme":"x" /* broken`},
		{name: "mcp_not_object", content: `{"mcp": []}`},
		{name: "servers_not_object", content: `{"mcp": {"servers": "bad"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			opencodeDir := filepath.Join(home, ".config", "opencode")
			if err := os.MkdirAll(opencodeDir, 0o755); err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(opencodeDir, "opencode.jsonc")
			if err := os.WriteFile(configPath, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			res := runSetupCommand(t, []string{
				"opencode",
				"--home", home,
				"--url", "http://127.0.0.1:9090",
				"--token", token,
				"--project", "prj_bad",
			}, nil)
			if res.code == ExitOK {
				t.Fatalf("expected failure for %s; stdout=%s", tc.name, res.stdout)
			}
			assertNoSetupTokenLeak(t, res, token)
			got, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.content {
				t.Fatalf("config modified on error: got %q", string(got))
			}
			for _, path := range []string{
				filepath.Join(home, ".config", "opencode", "plugins", "corvo", "index.ts"),
				filepath.Join(home, ".config", "opencode", "skills", "corvo", "SKILL.md"),
				filepath.Join(home, ".config", "opencode", "bin", "corvo-mcp-wrapper.sh"),
				filepath.Join(home, ".config", "corvo", "opencode.env"),
			} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("%s should not exist after error: err=%v", path, err)
				}
			}
		})
	}
}

func TestSetupOpencodeValidationDoesNotLeakToken(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "bad_scheme", args: []string{"opencode", "--url", "ftp://example.test"}},
		{name: "missing_host", args: []string{"opencode", "--url", "https://"}},
		{name: "blank_url", args: []string{"opencode", "--url", "   "}},
		{name: "blank_token", args: []string{"opencode", "--token", "   "}},
		{name: "token_newline", args: []string{"opencode", "--token", "secret-token\nINJECT=1"}},
		{name: "project_newline", args: []string{"opencode", "--project", "prj\nINJECT=1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			args := append([]string{}, tc.args...)
			args = append(args, "--home", home)
			res := runSetupCommand(t, args, nil)
			if res.code != ExitUsage {
				t.Fatalf("exit code = %d, want %d; stdout=%s stderr=%s", res.code, ExitUsage, res.stdout, res.stderr)
			}
			if strings.Contains(res.stdout+res.stderr, "secret-token") {
				t.Fatalf("token leaked: %q %q", res.stdout, res.stderr)
			}
			entries, err := os.ReadDir(home)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("invalid input created files: %v", entries)
			}
		})
	}
}

func TestSetupOpencodeDefaultsToHomeAndCreatesEnvTemplate(t *testing.T) {
	home := t.TempDir()
	res := runSetupCommand(t, []string{"opencode"}, map[string]string{"HOME": home})
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want 0; stderr=%s", res.code, res.stderr)
	}
	out := decodeSetupResult(t, res.stdout)
	raw, err := os.ReadFile(out.Paths.Env)
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	want := "CORVO_URL=\nCORVO_TOKEN=\nCORVO_PROJECT_ID=\n"
	if string(raw) != want {
		t.Fatalf("env content = %q, want %q", string(raw), want)
	}
	info, err := os.Stat(out.Paths.Env)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("env mode = %o, want 600", info.Mode().Perm())
	}
}
