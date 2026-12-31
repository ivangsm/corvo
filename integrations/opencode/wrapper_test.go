package opencodeassets

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeWrapperScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "corvo-mcp-wrapper.sh")
	if err := os.WriteFile(path, Wrapper, 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	return path
}

func writeFakeMCP(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "corvo-mcp")
	content := "#!/bin/sh\nprintf 'PROJECT=%s\\nURL=%s\\nTOKEN=%s\\n' \"${CORVO_PROJECT_ID:-}\" \"${CORVO_URL:-}\" \"${CORVO_TOKEN:-}\"\n"
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write fake corvo-mcp: %v", err)
	}
	return path
}

func runWrapper(t *testing.T, wrapperPath, cwd string, env map[string]string) (string, string, error) {
	t.Helper()
	cmd := exec.Command("sh", wrapperPath)
	cmd.Dir = cwd
	keys := []string{"HOME", "PATH", "TMPDIR", "CORVO_OPENCODE_ENV", "CORVO_MCP_BIN", "CORVO_PROJECT_ID", "CORVO_URL", "CORVO_TOKEN", "CORVO_BIN"}
	envList := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := env[key]; ok {
			envList = append(envList, key+"="+value)
		}
	}
	if _, ok := env["PATH"]; !ok {
		envList = append(envList, "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	}
	cmd.Env = envList
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func repoWithBinding(t *testing.T, projectID string) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".corvo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".corvo", "project.json"), []byte(`{"project_id":"`+projectID+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func baseWrapperEnv(t *testing.T) map[string]string {
	t.Helper()
	home := t.TempDir()
	return map[string]string{
		"HOME":               home,
		"PATH":               "/usr/bin:/bin:/usr/sbin:/sbin",
		"CORVO_OPENCODE_ENV": filepath.Join(home, "opencode.env"),
		"CORVO_MCP_BIN":      writeFakeMCP(t),
	}
}

func TestWrapperEnvFileTrimmingAndBindingResolution(t *testing.T) {
	repo := repoWithBinding(t, "prj_binding")
	sub := filepath.Join(repo, "apps", "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	env := baseWrapperEnv(t)
	envFile := "  CORVO_URL = http://example.test:9090  \r\nCORVO_TOKEN = tok=with=equals\r\nCORVO_PROJECT_ID = prj_file\r\n"
	if err := os.WriteFile(env["CORVO_OPENCODE_ENV"], []byte(envFile), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runWrapper(t, writeWrapperScript(t), sub, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	for _, want := range []string{
		"PROJECT=prj_binding",
		"URL=http://example.test:9090",
		"TOKEN=tok=with=equals",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("wrapper stdout = %q, want %q", stdout, want)
		}
	}
}

func TestWrapperPrefersAgentTokenFromEnvFile(t *testing.T) {
	repo := repoWithBinding(t, "prj_binding")
	env := baseWrapperEnv(t)
	envFile := "CORVO_TOKEN=owner-token\nCORVO_AGENT_TOKEN=agent-token\n"
	if err := os.WriteFile(env["CORVO_OPENCODE_ENV"], []byte(envFile), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runWrapper(t, writeWrapperScript(t), repo, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, "TOKEN=agent-token\n") {
		t.Fatalf("wrapper stdout = %q, want agent token", stdout)
	}
	env["CORVO_TOKEN"] = "explicit-token"
	stdout, stderr, err = runWrapper(t, writeWrapperScript(t), repo, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, "TOKEN=explicit-token\n") {
		t.Fatalf("wrapper stdout = %q, want explicit process token", stdout)
	}
}

func TestWrapperExplicitEnvOverridesBinding(t *testing.T) {
	repo := repoWithBinding(t, "prj_binding")
	env := baseWrapperEnv(t)
	env["CORVO_PROJECT_ID"] = "  prj_explicit  "
	stdout, stderr, err := runWrapper(t, writeWrapperScript(t), repo, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, "PROJECT=prj_explicit\n") {
		t.Fatalf("wrapper stdout = %q, want explicit project", stdout)
	}
}

func TestWrapperFallsBackToEnvFileAndRejectsParentWithoutGit(t *testing.T) {
	parent := t.TempDir()
	if err := os.MkdirAll(filepath.Join(parent, ".corvo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, ".corvo", "project.json"), []byte(`{"project_id":"prj_parent"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(parent, "unversioned")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	env := baseWrapperEnv(t)
	if err := os.WriteFile(env["CORVO_OPENCODE_ENV"], []byte("CORVO_PROJECT_ID=prj_file_fallback\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runWrapper(t, writeWrapperScript(t), child, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, "PROJECT=prj_file_fallback\n") {
		t.Fatalf("wrapper stdout = %q, want env file fallback (not parent binding)", stdout)
	}
}

func TestWrapperRepoWithoutBindingIgnoresEnvFileFallback(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := baseWrapperEnv(t)
	if err := os.WriteFile(env["CORVO_OPENCODE_ENV"], []byte("CORVO_PROJECT_ID=prj_file_fallback\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runWrapper(t, writeWrapperScript(t), repo, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, "PROJECT=\n") {
		t.Fatalf("wrapper stdout = %q, want empty project inside unbound repository", stdout)
	}
}

func TestWrapperRepoWithoutBindingHonorsExplicitEnv(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := baseWrapperEnv(t)
	env["CORVO_PROJECT_ID"] = "prj_explicit"
	if err := os.WriteFile(env["CORVO_OPENCODE_ENV"], []byte("CORVO_PROJECT_ID=prj_file_fallback\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runWrapper(t, writeWrapperScript(t), repo, env)
	if err != nil {
		t.Fatalf("wrapper failed: %v stderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, "PROJECT=prj_explicit\n") {
		t.Fatalf("wrapper stdout = %q, want explicit project", stdout)
	}
}

func TestWrapperFailsClosedOnInvalidBinding(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, repo string)
		wantErr string
	}{
		{
			name: "malformed JSON",
			setup: func(t *testing.T, repo string) {
				if err := os.WriteFile(filepath.Join(repo, ".corvo", "project.json"), []byte(`{"project_id":`), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "invalid project binding",
		},
		{
			name: "null project id",
			setup: func(t *testing.T, repo string) {
				if err := os.WriteFile(filepath.Join(repo, ".corvo", "project.json"), []byte(`{"project_id":null}`), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "invalid project binding",
		},
		{
			name: "symlink binding",
			setup: func(t *testing.T, repo string) {
				target := filepath.Join(t.TempDir(), "target.json")
				if err := os.WriteFile(target, []byte(`{"project_id":"prj_target"}`), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(repo, ".corvo", "project.json")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(repo, ".corvo", "project.json")); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "symlink",
		},
		{
			name: "oversized binding",
			setup: func(t *testing.T, repo string) {
				raw := `{"project_id":"prj_big"}` + strings.Repeat(" ", 65536)
				if err := os.WriteFile(filepath.Join(repo, ".corvo", "project.json"), []byte(raw), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "exceeds",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := repoWithBinding(t, "prj_ok")
			tc.setup(t, repo)
			env := baseWrapperEnv(t)
			if err := os.WriteFile(env["CORVO_OPENCODE_ENV"], []byte("CORVO_PROJECT_ID=prj_file_fallback\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, err := runWrapper(t, writeWrapperScript(t), repo, env)
			if err == nil {
				t.Fatalf("wrapper succeeded, want failure; stdout=%q", stdout)
			}
			if stdout != "" {
				t.Fatalf("wrapper executed corvo-mcp despite invalid binding: stdout=%q", stdout)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("wrapper stderr = %q, want %q", stderr, tc.wantErr)
			}
		})
	}
}
