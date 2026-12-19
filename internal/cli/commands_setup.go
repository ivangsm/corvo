package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	opencodeassets "github.com/ivangsm/corvo/integrations/opencode"
)

const setupUsage = `Usage: corvo setup <opencode> [flags]

Subcommands:
  opencode [--url URL] [--token TOKEN] [--project ID] [--home DIR]
           [--skip-mcp] [--dry-run]
`

const setupOpencodeUsage = `Usage: corvo setup opencode [flags]

Installs the OpenCode Corvo plugin, skill, and MCP launcher wrapper under
$HOME/.config/opencode, writes $HOME/.config/corvo/opencode.env (mode 0600),
and registers the Corvo MCP server in the existing OpenCode config while
preserving all other settings. Flags:
  --url URL       Corvo API base URL (http or https)
  --token TOKEN   Corvo API token
  --project ID    Corvo project ID
  --home DIR      Home directory override (default $HOME)
  --skip-mcp      Install assets/env only; do not touch OpenCode config
  --dry-run       Report planned changes without writing files
`

var opencodeEnvKeys = []string{"CORVO_URL", "CORVO_TOKEN", "CORVO_PROJECT_ID"}

type setupOpencodePaths struct {
	Plugin         string `json:"plugin"`
	Skill          string `json:"skill"`
	Wrapper        string `json:"wrapper"`
	Env            string `json:"env"`
	OpencodeConfig string `json:"opencode_config,omitempty"`
}

type setupOpencodeResult struct {
	DryRun    bool               `json:"dry_run"`
	SkipMCP   bool               `json:"skip_mcp"`
	Installed []string           `json:"installed"`
	Changed   []string           `json:"changed"`
	Paths     setupOpencodePaths `json:"paths"`
}

type setupPlannedFile struct {
	path        string
	data        []byte
	mode        os.FileMode
	exists      bool
	sameContent bool
	needsMode   bool
	changed     bool
}

func (r *runner) dispatchSetup(args []string) error {
	sub, rest, err := r.subcommand("setup", args, setupUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "opencode":
		return r.cmdSetupOpencode(rest)
	default:
		return &usageError{msg: "unknown setup subcommand " + sub, usage: setupUsage}
	}
}

func (r *runner) cmdSetupOpencode(args []string) error {
	fs := flag.NewFlagSet("setup opencode", flag.ContinueOnError)
	urlFlag := fs.String("url", "", "Corvo API base URL")
	tokenFlag := fs.String("token", "", "Corvo API token")
	projectFlag := fs.String("project", "", "Corvo project ID")
	homeFlag := fs.String("home", "", "home directory override")
	skipMCP := fs.Bool("skip-mcp", false, "skip OpenCode MCP configuration")
	dryRun := fs.Bool("dry-run", false, "report planned changes without writing")
	if err := parseFlags(fs, args, setupOpencodeUsage); err != nil {
		return err
	}

	urlSet := wasSet(fs, "url")
	tokenSet := wasSet(fs, "token")
	projectSet := wasSet(fs, "project")
	urlValue := strings.TrimSpace(*urlFlag)
	tokenValue := strings.TrimSpace(*tokenFlag)
	projectValue := strings.TrimSpace(*projectFlag)

	if urlSet {
		if err := validateSetupURL(urlValue); err != nil {
			return usagef(setupOpencodeUsage, "invalid --url: %v", err)
		}
	}
	if tokenSet {
		if tokenValue == "" {
			return usagef(setupOpencodeUsage, "--token must not be blank")
		}
		if err := validateSetupEnvValue(tokenValue); err != nil {
			return usagef(setupOpencodeUsage, "--token %v", err)
		}
	}
	if projectSet {
		if projectValue == "" {
			return usagef(setupOpencodeUsage, "--project must not be blank")
		}
		if err := validateSetupEnvValue(projectValue); err != nil {
			return usagef(setupOpencodeUsage, "--project %v", err)
		}
	}

	home := strings.TrimSpace(*homeFlag)
	if home == "" {
		home = strings.TrimSpace(r.getenv("HOME"))
		if home == "" {
			if resolved, err := os.UserHomeDir(); err == nil {
				home = strings.TrimSpace(resolved)
			}
		}
	}
	if home == "" {
		return usagef(setupOpencodeUsage, "--home is required when HOME is not set")
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	opencodeDir := filepath.Join(absHome, ".config", "opencode")
	pluginPath := filepath.Join(opencodeDir, "plugins", "corvo", "index.ts")
	skillPath := filepath.Join(opencodeDir, "skills", "corvo", "SKILL.md")
	wrapperPath := filepath.Join(opencodeDir, "bin", "corvo-mcp-wrapper.sh")
	envPath := filepath.Join(absHome, ".config", "corvo", "opencode.env")

	paths := setupOpencodePaths{
		Plugin:  pluginPath,
		Skill:   skillPath,
		Wrapper: wrapperPath,
		Env:     envPath,
	}

	// Plan everything in memory before writing so validation or JSONC parse
	// errors leave the filesystem untouched.
	pluginPlan, err := planSetupFile(pluginPath, opencodeassets.Plugin, 0o644, true)
	if err != nil {
		return err
	}
	skillPlan, err := planSetupFile(skillPath, opencodeassets.Skill, 0o644, true)
	if err != nil {
		return err
	}
	wrapperPlan, err := planSetupFile(wrapperPath, opencodeassets.Wrapper, 0o755, true)
	if err != nil {
		return err
	}

	var envPlan *setupPlannedFile
	envExists, err := fileExists(envPath)
	if err != nil {
		return err
	}
	existingEnv := ""
	if envExists {
		raw, err := os.ReadFile(envPath)
		if err != nil {
			return fmt.Errorf("read %s: %w", envPath, err)
		}
		existingEnv = string(raw)
	}
	envFlagsSet := urlSet || tokenSet || projectSet
	desiredEnv := existingEnv
	if envFlagsSet || !envExists {
		updates := map[string]string{}
		if urlSet {
			updates["CORVO_URL"] = urlValue
		}
		if tokenSet {
			updates["CORVO_TOKEN"] = tokenValue
		}
		if projectSet {
			updates["CORVO_PROJECT_ID"] = projectValue
		}
		desiredEnv = mergeOpencodeEnv(existingEnv, updates, envExists)
	}
	plan, err := planSetupFile(envPath, []byte(desiredEnv), 0o600, true)
	if err != nil {
		return err
	}
	envPlan = &plan

	var configPlan *setupPlannedFile
	if !*skipMCP {
		configPath, exists, err := selectOpencodeConfigPath(opencodeDir)
		if err != nil {
			return err
		}
		paths.OpencodeConfig = configPath
		var mode os.FileMode = 0o644
		var root map[string]any
		var oldCanonical []byte
		if exists {
			info, err := os.Stat(configPath)
			if err != nil {
				return fmt.Errorf("stat %s: %w", configPath, err)
			}
			if info.IsDir() {
				return fmt.Errorf("%s is a directory", configPath)
			}
			mode = info.Mode().Perm()
			raw, err := os.ReadFile(configPath)
			if err != nil {
				return fmt.Errorf("read %s: %w", configPath, err)
			}
			root, err = decodeJSONCObject(raw)
			if err != nil {
				return usagef(setupOpencodeUsage, "cannot parse %s: %v", configPath, err)
			}
			oldCanonical, err = encodeJSONConfig(root)
			if err != nil {
				return fmt.Errorf("encode %s: %w", configPath, err)
			}
		} else {
			root = map[string]any{}
		}
		if err := setCorvoMCPServer(root, wrapperPath); err != nil {
			return usagef(setupOpencodeUsage, "cannot update %s: %v", configPath, err)
		}
		newConfig, err := encodeJSONConfig(root)
		if err != nil {
			return fmt.Errorf("encode %s: %w", configPath, err)
		}
		same := exists && bytes.Equal(oldCanonical, newConfig)
		plan := setupPlannedFile{
			path:        configPath,
			data:        newConfig,
			mode:        mode,
			exists:      exists,
			sameContent: same,
			changed:     !exists || !same,
		}
		configPlan = &plan
	}

	plans := []setupPlannedFile{pluginPlan, skillPlan, wrapperPlan}
	if envPlan != nil {
		plans = append(plans, *envPlan)
	}
	if configPlan != nil {
		plans = append(plans, *configPlan)
	}

	installed := []string{pluginPath, skillPath, wrapperPath, envPath}
	if configPlan != nil {
		installed = append(installed, configPlan.path)
	}
	changed := make([]string, 0, len(plans))
	for _, plan := range plans {
		if plan.changed {
			changed = append(changed, plan.path)
		}
	}

	if !*dryRun {
		for _, plan := range plans {
			if !plan.changed {
				continue
			}
			if plan.exists && plan.sameContent {
				if err := os.Chmod(plan.path, plan.mode); err != nil {
					return fmt.Errorf("chmod %s: %w", plan.path, err)
				}
				continue
			}
			if err := atomicWriteSetupFile(plan.path, plan.data, plan.mode); err != nil {
				return err
			}
		}
	}

	return r.writeJSON(setupOpencodeResult{
		DryRun:    *dryRun,
		SkipMCP:   *skipMCP,
		Installed: installed,
		Changed:   changed,
		Paths:     paths,
	})
}

func validateSetupURL(raw string) error {
	if raw == "" {
		return errors.New("must not be blank")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return errors.New("must not contain control characters")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return errors.New("must be a valid URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("must use http or https")
	}
	if parsed.Host == "" {
		return errors.New("must include a host")
	}
	return nil
}

func validateSetupEnvValue(value string) error {
	if strings.ContainsAny(value, "\r\n\x00") {
		return errors.New("must not contain control characters")
	}
	return nil
}

func fileExists(path string) (bool, error) {
	info, err := os.Stat(path)
	if err == nil {
		if info.IsDir() {
			return false, fmt.Errorf("%s is a directory", path)
		}
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("stat %s: %w", path, err)
}

func planSetupFile(path string, data []byte, mode os.FileMode, enforceMode bool) (setupPlannedFile, error) {
	plan := setupPlannedFile{
		path: path,
		data: data,
		mode: mode,
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			plan.changed = true
			return plan, nil
		}
		return plan, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.IsDir() {
		return plan, fmt.Errorf("%s is a directory", path)
	}
	plan.exists = true
	raw, err := os.ReadFile(path)
	if err != nil {
		return plan, fmt.Errorf("read %s: %w", path, err)
	}
	plan.sameContent = bytes.Equal(raw, data)
	if enforceMode {
		plan.needsMode = info.Mode().Perm() != mode
	}
	plan.changed = !plan.sameContent || plan.needsMode
	return plan, nil
}

func mergeOpencodeEnv(existing string, updates map[string]string, exists bool) string {
	if !exists {
		lines := make([]string, 0, len(opencodeEnvKeys))
		for _, key := range opencodeEnvKeys {
			lines = append(lines, key+"="+updates[key])
		}
		return strings.Join(lines, "\n") + "\n"
	}
	normalized := strings.ReplaceAll(existing, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(lines)+len(opencodeEnvKeys))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		idx := strings.Index(line, "=")
		if idx <= 0 {
			out = append(out, line)
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if value, ok := updates[key]; ok {
			out = append(out, key+"="+value)
			seen[key] = true
			continue
		}
		out = append(out, line)
	}
	for _, key := range opencodeEnvKeys {
		if value, ok := updates[key]; ok && !seen[key] {
			out = append(out, key+"="+value)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func selectOpencodeConfigPath(opencodeDir string) (string, bool, error) {
	jsoncPath := filepath.Join(opencodeDir, "opencode.jsonc")
	jsonPath := filepath.Join(opencodeDir, "opencode.json")
	for _, candidate := range []string{jsoncPath, jsonPath} {
		exists, err := fileExists(candidate)
		if err != nil {
			return "", false, err
		}
		if exists {
			return candidate, true, nil
		}
	}
	return jsoncPath, false, nil
}

func setCorvoMCPServer(root map[string]any, wrapperPath string) error {
	mcp := map[string]any{}
	if raw, ok := root["mcp"]; ok && raw != nil {
		typed, ok := raw.(map[string]any)
		if !ok {
			return errors.New("mcp must be a JSON object")
		}
		mcp = typed
	}
	servers := map[string]any{}
	if raw, ok := mcp["servers"]; ok && raw != nil {
		typed, ok := raw.(map[string]any)
		if !ok {
			return errors.New("mcp.servers must be a JSON object")
		}
		servers = typed
	}
	servers["corvo"] = map[string]any{
		"type":     "local",
		"command":  []any{wrapperPath},
		"protocol": "legacy",
		"timeout": map[string]any{
			"startup": 10000,
			"catalog": 10000,
		},
	}
	mcp["servers"] = servers
	root["mcp"] = mcp
	return nil
}

func encodeJSONConfig(obj map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(obj); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeJSONCObject(raw []byte) (map[string]any, error) {
	cleaned, err := stripJSONC(raw)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(cleaned))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("config root must be a JSON object")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("unexpected trailing JSON value")
		}
		return nil, err
	}
	return obj, nil
}

func stripJSONC(raw []byte) ([]byte, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	withoutComments := make([]byte, 0, len(raw))
	inString := false
	escaped := false
	for i := 0; i < len(raw); {
		c := raw[i]
		if inString {
			withoutComments = append(withoutComments, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			i++
			continue
		}
		if c == '"' {
			inString = true
			withoutComments = append(withoutComments, c)
			i++
			continue
		}
		if c == '/' && i+1 < len(raw) && raw[i+1] == '/' {
			withoutComments = append(withoutComments, ' ', ' ')
			i += 2
			for i < len(raw) && raw[i] != '\n' && raw[i] != '\r' {
				withoutComments = append(withoutComments, ' ')
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(raw) && raw[i+1] == '*' {
			withoutComments = append(withoutComments, ' ', ' ')
			i += 2
			closed := false
			for i < len(raw) {
				if raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/' {
					withoutComments = append(withoutComments, ' ', ' ')
					i += 2
					closed = true
					break
				}
				if raw[i] == '\n' || raw[i] == '\r' {
					withoutComments = append(withoutComments, raw[i])
				} else {
					withoutComments = append(withoutComments, ' ')
				}
				i++
			}
			if !closed {
				return nil, errors.New("unterminated block comment")
			}
			continue
		}
		withoutComments = append(withoutComments, c)
		i++
	}

	cleaned := make([]byte, 0, len(withoutComments))
	inString = false
	escaped = false
	for i := 0; i < len(withoutComments); i++ {
		c := withoutComments[i]
		if inString {
			cleaned = append(cleaned, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			cleaned = append(cleaned, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(withoutComments) && isJSONWhitespace(withoutComments[j]) {
				j++
			}
			if j < len(withoutComments) && (withoutComments[j] == '}' || withoutComments[j] == ']') {
				cleaned = append(cleaned, ' ')
				continue
			}
		}
		cleaned = append(cleaned, c)
	}
	return cleaned, nil
}

func isJSONWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func atomicWriteSetupFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".corvo-setup-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	return nil
}
