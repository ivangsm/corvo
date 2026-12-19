package backup

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"testing"
	"time"
)

const sampleExport = `-- ------------------------------
-- OPTION
-- ------------------------------

OPTION IMPORT;

-- ------------------------------
-- TABLE: backup_probe
-- ------------------------------

DEFINE TABLE backup_probe TYPE ANY SCHEMALESS PERMISSIONS NONE;

INSERT [ { id: backup_probe:one, name: 'alpha', score: 42 } ];
`

func exportServer(t *testing.T, checks func(*http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if checks != nil {
			checks(r)
		}
		if r.Method != http.MethodGet || r.URL.Path != "/export" {
			http.NotFound(w, r)
			return
		}
		if user, pass, ok := r.BasicAuth(); !ok || user != "root" || pass != "secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if got := r.Header.Get("surreal-ns"); got != "corvo_ns" {
			http.Error(w, "wrong namespace", http.StatusBadRequest)
			return
		}
		if got := r.Header.Get("surreal-db"); got != "corvo_db" {
			http.Error(w, "wrong database", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/surrealdb")
		_, _ = io.WriteString(w, sampleExport)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testConfig(t *testing.T, rawURL, dir string) Config {
	t.Helper()
	return Config{
		SurrealURL: rawURL,
		Username:   "root",
		Password:   "secret",
		Namespace:  "corvo_ns",
		Database:   "corvo_db",
		Dir:        dir,
		Interval:   time.Hour,
		Retention:  3,
		Prefix:     "corvo",
		Timeout:    2 * time.Second,
	}
}

func TestSurrealHTTPBaseURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"ws://127.0.0.1:8000", "http://127.0.0.1:8000"},
		{"wss://db.example.com:8000/", "https://db.example.com:8000"},
		{"http://127.0.0.1:8000/base/", "http://127.0.0.1:8000/base"},
		{"https://db.example.com", "https://db.example.com"},
	}
	for _, tc := range cases {
		u, err := surrealHTTPBaseURL(tc.raw)
		if err != nil {
			t.Errorf("surrealHTTPBaseURL(%q): %v", tc.raw, err)
			continue
		}
		if got := u.String(); got != tc.want {
			t.Errorf("surrealHTTPBaseURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	for _, raw := range []string{"", "ftp://host", "ws://", "ws://user:pass@host:8000", "ws://host:8000?ns=x", "ws://host:8000#frag"} {
		if _, err := surrealHTTPBaseURL(raw); err == nil {
			t.Errorf("surrealHTTPBaseURL(%q): expected error, got nil", raw)
		}
	}
}

func TestNewValidation(t *testing.T) {
	base := testConfig(t, "ws://127.0.0.1:8000", t.TempDir())
	if _, err := New(base); err != nil {
		t.Fatalf("New valid config: %v", err)
	}
	invalid := []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing url", func(c *Config) { c.SurrealURL = "" }},
		{"bad url", func(c *Config) { c.SurrealURL = "http://bad host" }},
		{"missing username", func(c *Config) { c.Username = " " }},
		{"missing password", func(c *Config) { c.Password = "" }},
		{"header injection namespace", func(c *Config) { c.Namespace = "ns\r\nX: y" }},
		{"missing database", func(c *Config) { c.Database = "" }},
		{"missing dir", func(c *Config) { c.Dir = "  " }},
		{"negative interval", func(c *Config) { c.Interval = -time.Second }},
		{"negative retention", func(c *Config) { c.Retention = -1 }},
		{"bad prefix slash", func(c *Config) { c.Prefix = "../evil" }},
		{"bad prefix leading dash", func(c *Config) { c.Prefix = "-corvo" }},
		{"negative timeout", func(c *Config) { c.Timeout = -time.Second }},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			if _, err := New(cfg); err == nil {
				t.Fatalf("expected validation error, got nil")
			}
		})
	}
}

func TestBackupOnceSuccessPermissionsAndStats(t *testing.T) {
	srv := exportServer(t, nil)
	root := t.TempDir()
	dir := filepath.Join(root, "nested", "backups")
	svc, err := New(testConfig(t, srv.URL, dir))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	before := time.Now().UTC().Add(-time.Second)
	res, err := svc.BackupOnce(context.Background())
	if err != nil {
		t.Fatalf("BackupOnce: %v", err)
	}
	pattern := regexp.MustCompile(`^corvo-\d{8}T\d{6}Z\.surql$`)
	if !pattern.MatchString(res.Filename) {
		t.Fatalf("filename = %q, want pattern %s", res.Filename, pattern)
	}
	if res.Bytes != int64(len(sampleExport)) {
		t.Fatalf("bytes = %d, want %d", res.Bytes, len(sampleExport))
	}
	if res.Timestamp.Before(before) || res.Timestamp.After(time.Now().UTC().Add(time.Second)) {
		t.Fatalf("timestamp = %v outside expected window", res.Timestamp)
	}
	if res.Timestamp.Location() != time.UTC {
		t.Fatalf("timestamp location = %v, want UTC", res.Timestamp.Location())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir mode = %o, want 700", perm)
	}
	filePath := filepath.Join(dir, res.Filename)
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup mode = %o, want 600", perm)
	}
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(content) != sampleExport {
		t.Fatalf("backup content mismatch")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != res.Filename {
		t.Fatalf("unexpected dir entries after atomic write: %v", entries)
	}
	stats := svc.Stats()
	if stats.RunsSuccess != 1 || stats.RunsFailure != 0 || stats.LastBytes != res.Bytes || !stats.LastSuccess.Equal(res.Timestamp) {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if !stats.Enabled {
		t.Fatalf("stats.Enabled = false, want true")
	}
}

func TestBackupOnceHTTPFailuresLeaveNoArtifacts(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		timeout time.Duration
	}{
		{
			name: "non-2xx",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "boom\ncredential-free", http.StatusInternalServerError)
			},
		},
		{
			name: "unauthorized",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "denied", http.StatusUnauthorized)
			},
		},
		{
			name: "empty export",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
		},
		{
			name: "non-export body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "<html>not a surrealdb export</html>")
			},
		},
		{
			name: "truncated body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "4096")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "partial")
			},
		},
		{
			name: "timeout",
			handler: func(w http.ResponseWriter, r *http.Request) {
				<-r.Context().Done()
			},
			timeout: 60 * time.Millisecond,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)
			dir := t.TempDir()
			cfg := testConfig(t, srv.URL, dir)
			if tc.timeout > 0 {
				cfg.Timeout = tc.timeout
			}
			svc, err := New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if _, err := svc.BackupOnce(context.Background()); err == nil {
				t.Fatalf("expected backup error, got nil")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read dir: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("failed backup left artifacts: %v", entries)
			}
			stats := svc.Stats()
			if stats.RunsFailure != 1 || stats.RunsSuccess != 0 {
				t.Fatalf("unexpected stats after failure: %+v", stats)
			}
		})
	}
}

func TestBackupOnceDiskError(t *testing.T) {
	srv := exportServer(t, nil)
	root := t.TempDir()
	notDir := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}
	svc, err := New(testConfig(t, srv.URL, notDir))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := svc.BackupOnce(context.Background()); err == nil {
		t.Fatalf("expected error for non-directory backup dir, got nil")
	}
	stats := svc.Stats()
	if stats.RunsFailure != 1 || stats.RunsSuccess != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestRetentionKeepsNewestAndIgnoresForeignFiles(t *testing.T) {
	srv := exportServer(t, nil)
	dir := t.TempDir()
	oldOwned := "corvo-20200101T000000Z.surql"
	oldOwnedSuffix := "corvo-20200101T000000Z-1.surql"
	keptOwned := "corvo-20200102T000000Z.surql"
	foreign := "other-20190101T000000Z.surql"
	unrelated := "corvo-notes.txt"
	for _, name := range []string{oldOwned, oldOwnedSuffix, keptOwned, foreign, unrelated} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	cfg := testConfig(t, srv.URL, dir)
	cfg.Retention = 2
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := svc.BackupOnce(context.Background())
	if err != nil {
		t.Fatalf("BackupOnce: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	got := map[string]bool{}
	for _, entry := range entries {
		got[entry.Name()] = true
	}
	if !got[res.Filename] || !got[keptOwned] {
		t.Fatalf("newest owned backups missing: %v", got)
	}
	if got[oldOwned] || got[oldOwnedSuffix] {
		t.Fatalf("old owned backups were not pruned: %v", got)
	}
	if !got[foreign] || !got[unrelated] {
		t.Fatalf("foreign files were touched: %v", got)
	}
	if len(got) != 4 {
		t.Fatalf("dir entries = %v, want exactly 4", got)
	}
}

func TestRunTakesInitialBackupAndRepeatsUntilCanceled(t *testing.T) {
	var count atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/export" {
			http.NotFound(w, r)
			return
		}
		count.Add(1)
		_, _ = io.WriteString(w, sampleExport)
	}))
	t.Cleanup(srv.Close)
	cfg := testConfig(t, srv.URL, t.TempDir())
	cfg.Interval = 20 * time.Millisecond
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for svc.Stats().RunsSuccess < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if stats := svc.Stats(); stats.RunsSuccess < 2 {
		cancel()
		t.Fatalf("expected initial and scheduled backups: count=%d stats=%+v", count.Load(), stats)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error on cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Run did not stop after cancel")
	}
	if stats := svc.Stats(); stats.RunsSuccess < 2 {
		t.Fatalf("stats = %+v, want at least 2 successes", stats)
	}
	if count.Load() < 2 {
		t.Fatalf("expected initial and scheduled requests, got %d", count.Load())
	}
}

func TestRunContinuesAfterFailure(t *testing.T) {
	var attempts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			http.Error(w, "transient", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, sampleExport)
	}))
	t.Cleanup(srv.Close)
	cfg := testConfig(t, srv.URL, t.TempDir())
	cfg.Interval = 20 * time.Millisecond
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for svc.Stats().RunsSuccess == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	stats := svc.Stats()
	if stats.RunsFailure != 1 || stats.RunsSuccess == 0 {
		t.Fatalf("stats = %+v, want 1 failure then successes", stats)
	}
	if attempts.Load() < 2 {
		t.Fatalf("attempts = %d, want >= 2", attempts.Load())
	}
}

func TestRunNilContextValidation(t *testing.T) {
	svc, err := New(testConfig(t, "ws://127.0.0.1:8000", t.TempDir()))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := svc.Run(nil); err == nil {
		t.Fatalf("Run(nil) error = nil, want validation error")
	}
	var nilSvc *Service
	if err := nilSvc.Run(context.Background()); err == nil {
		t.Fatalf("nil service Run error = nil, want validation error")
	}
}
