// Package backup implements scheduled and on-demand SurrealDB exports of the
// configured namespace and database via the SurrealDB HTTP API.
package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// DefaultInterval is the default delay between scheduled backups.
	DefaultInterval = 24 * time.Hour
	// DefaultRetention is the default number of backups retained per prefix.
	DefaultRetention = 7
	// DefaultPrefix is the default filename prefix for backup archives.
	DefaultPrefix = "corvo"
	// DefaultTimeout bounds a single export operation.
	DefaultTimeout = 2 * time.Minute
	// ExportExtension is the file extension of SurrealDB .surql exports.
	ExportExtension = ".surql"

	filenameTimestampLayout = "20060102T150405Z"
	maxErrorBodyBytes       = 512
	maxPrefixLen            = 64
)

// Config configures a backup Service. Dir is the destination directory; the
// service writes it with 0700 and archive files with 0600.
type Config struct {
	SurrealURL string
	Username   string
	Password   string
	Namespace  string
	Database   string
	Dir        string
	Interval   time.Duration
	Retention  int
	Prefix     string
	Timeout    time.Duration
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Result describes one completed backup archive.
type Result struct {
	Filename  string    `json:"filename"`
	Bytes     int64     `json:"bytes"`
	Timestamp time.Time `json:"timestamp"`
}

// Stats is a point-in-time snapshot of backup service state.
type Stats struct {
	Enabled      bool
	LastSuccess  time.Time
	LastAttempt  time.Time
	LastDuration time.Duration
	LastBytes    int64
	RunsSuccess  uint64
	RunsFailure  uint64
}

// Service exports SurrealDB to atomic local archive files and applies
// retention. It is safe for concurrent use; export operations are serialized.
type Service struct {
	baseURL    *url.URL
	username   string
	password   string
	namespace  string
	database   string
	dir        string
	interval   time.Duration
	retention  int
	prefix     string
	timeout    time.Duration
	httpClient *http.Client
	logger     *slog.Logger

	sem chan struct{}

	mu           sync.Mutex
	enabled      bool
	lastSuccess  time.Time
	lastAttempt  time.Time
	lastDuration time.Duration
	lastBytes    int64
	runsSuccess  uint64
	runsFailure  uint64
}

// New validates cfg and returns a backup Service.
func New(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.SurrealURL) == "" {
		return nil, errors.New("backup: SurrealURL is required")
	}
	baseURL, err := surrealHTTPBaseURL(cfg.SurrealURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Username) == "" {
		return nil, errors.New("backup: username is required")
	}
	if strings.TrimSpace(cfg.Password) == "" {
		return nil, errors.New("backup: password is required")
	}
	if err := validateHeaderValue("namespace", cfg.Namespace); err != nil {
		return nil, err
	}
	if err := validateHeaderValue("database", cfg.Database); err != nil {
		return nil, err
	}
	dir := strings.TrimSpace(cfg.Dir)
	if dir == "" {
		return nil, errors.New("backup: directory is required")
	}
	if strings.ContainsRune(dir, 0) {
		return nil, errors.New("backup: directory must not contain NUL bytes")
	}
	interval := cfg.Interval
	if interval == 0 {
		interval = DefaultInterval
	}
	if interval < 0 {
		return nil, errors.New("backup: interval must be positive")
	}
	retention := cfg.Retention
	if retention == 0 {
		retention = DefaultRetention
	}
	if retention < 0 {
		return nil, errors.New("backup: retention must be at least 1")
	}
	prefix := cfg.Prefix
	if prefix == "" {
		prefix = DefaultPrefix
	}
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout < 0 {
		return nil, errors.New("backup: timeout must be positive")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{
		baseURL:    baseURL,
		username:   cfg.Username,
		password:   cfg.Password,
		namespace:  cfg.Namespace,
		database:   cfg.Database,
		dir:        dir,
		interval:   interval,
		retention:  retention,
		prefix:     prefix,
		timeout:    timeout,
		httpClient: client,
		logger:     logger,
		sem:        make(chan struct{}, 1),
		enabled:    true,
	}, nil
}

func surrealHTTPBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("backup: invalid SurrealURL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "ws", "http":
		u.Scheme = "http"
	case "wss", "https":
		u.Scheme = "https"
	default:
		return nil, errors.New("backup: SurrealURL scheme must be ws, wss, http, or https")
	}
	if u.Host == "" {
		return nil, errors.New("backup: SurrealURL must include a host")
	}
	if u.User != nil {
		return nil, errors.New("backup: SurrealURL must not include userinfo")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("backup: SurrealURL must not include a query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func validateHeaderValue(name, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("backup: %s is required", name)
	}
	for _, r := range value {
		if r == '\r' || r == '\n' || r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("backup: %s must not contain control characters", name)
		}
	}
	return nil
}

func validatePrefix(prefix string) error {
	if prefix == "" || len(prefix) > maxPrefixLen {
		return fmt.Errorf("backup: prefix must be between 1 and %d characters", maxPrefixLen)
	}
	for i, r := range prefix {
		alnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		allowed := alnum || (i > 0 && (r == '-' || r == '_' || r == '.'))
		if !allowed {
			return errors.New("backup: prefix must start with a letter or digit and contain only letters, digits, '.', '_' or '-'")
		}
	}
	return nil
}

// Enabled reports whether the service is configured to take backups.
func (s *Service) Enabled() bool {
	return s != nil && s.enabled
}

// Stats returns a concurrency-safe snapshot of service state.
func (s *Service) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{
		Enabled:      s.enabled,
		LastSuccess:  s.lastSuccess,
		LastAttempt:  s.lastAttempt,
		LastDuration: s.lastDuration,
		LastBytes:    s.lastBytes,
		RunsSuccess:  s.runsSuccess,
		RunsFailure:  s.runsFailure,
	}
}

// Run executes an initial backup immediately and then one backup per interval
// until ctx is canceled. Errors are logged and retried on the next interval;
// they never terminate the loop. Run returns nil when ctx is canceled.
func (s *Service) Run(ctx context.Context) error {
	if s == nil {
		return errors.New("backup: service is nil")
	}
	if ctx == nil {
		return errors.New("backup: context must not be nil")
	}
	_ = s.runCycle(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = s.runCycle(ctx)
		}
	}
}

func (s *Service) runCycle(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	_, err := s.BackupOnce(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// BackupOnce performs a synchronous export and writes it atomically. Only one
// export runs at a time; waiting for a concurrent export respects ctx.
func (s *Service) BackupOnce(ctx context.Context) (Result, error) {
	if s == nil || !s.enabled {
		return Result{}, errors.New("backup: service is disabled")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return Result{}, fmt.Errorf("backup: waiting for in-flight backup: %w", ctx.Err())
	}
	defer func() { <-s.sem }()

	start := time.Now()
	result, err := s.execute(ctx, start)
	s.recordOutcome(result, err, start)
	if err != nil {
		s.logger.Error("backup failed", "error", err, "duration", time.Since(start).String())
		return Result{}, err
	}
	s.logger.Info("backup completed",
		"filename", result.Filename,
		"bytes", result.Bytes,
		"timestamp", result.Timestamp.Format(time.RFC3339),
		"duration", time.Since(start).String(),
	)
	return result, nil
}

func (s *Service) recordOutcome(result Result, err error, start time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastAttempt = time.Now().UTC()
	s.lastDuration = time.Since(start)
	if err != nil {
		s.runsFailure++
		return
	}
	s.runsSuccess++
	s.lastSuccess = result.Timestamp
	s.lastBytes = result.Bytes
}

func (s *Service) execute(ctx context.Context, start time.Time) (Result, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Result{}, fmt.Errorf("backup: create backup directory: %w", err)
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return Result{}, fmt.Errorf("backup: secure backup directory: %w", err)
	}

	tmp, err := os.CreateTemp(s.dir, "."+s.prefix+"-*.tmp")
	if err != nil {
		return Result{}, fmt.Errorf("backup: create temporary backup file: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return Result{}, fmt.Errorf("backup: set temporary file permissions: %w", err)
	}

	exportCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	capture := &prefixCapture{w: tmp, limit: 1024}
	bytesWritten, err := s.export(exportCtx, capture)
	if err != nil {
		return Result{}, err
	}
	if bytesWritten == 0 {
		return Result{}, errors.New("backup: export returned an empty body")
	}
	if !strings.Contains(string(capture.buf), "OPTION IMPORT;") {
		return Result{}, errors.New("backup: export response is not a SurrealQL export (missing OPTION IMPORT marker)")
	}
	if err := tmp.Sync(); err != nil {
		return Result{}, fmt.Errorf("backup: sync temporary backup file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Result{}, fmt.Errorf("backup: close temporary backup file: %w", err)
	}

	timestamp := start.UTC().Truncate(time.Second)
	filename, err := s.uniqueFilename(timestamp)
	if err != nil {
		return Result{}, err
	}
	finalPath := filepath.Join(s.dir, filename)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return Result{}, fmt.Errorf("backup: commit backup file: %w", err)
	}
	committed = true
	if err := os.Chmod(finalPath, 0o600); err != nil {
		return Result{}, fmt.Errorf("backup: set backup file permissions: %w", err)
	}
	// Best-effort directory fsync for rename durability. Some filesystems do
	// not support syncing directory descriptors; that is not a backup failure.
	if dirFile, openErr := os.Open(s.dir); openErr == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}

	s.applyRetention(finalPath)

	return Result{
		Filename:  filename,
		Bytes:     bytesWritten,
		Timestamp: timestamp,
	}, nil
}

type prefixCapture struct {
	w     io.Writer
	buf   []byte
	limit int
}

func (p *prefixCapture) Write(b []byte) (int, error) {
	if remaining := p.limit - len(p.buf); remaining > 0 {
		if len(b) < remaining {
			remaining = len(b)
		}
		p.buf = append(p.buf, b[:remaining]...)
	}
	return p.w.Write(b)
}

func (s *Service) export(ctx context.Context, dst io.Writer) (int64, error) {
	u := *s.baseURL
	u.Path = u.Path + "/export"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, fmt.Errorf("backup: build export request: %w", err)
	}
	req.SetBasicAuth(s.username, s.password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("surreal-ns", s.namespace)
	req.Header.Set("surreal-db", s.database)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("backup: export request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return 0, fmt.Errorf("backup: export returned status %d: %s", resp.StatusCode, sanitizeErrorBody(body))
	}
	written, err := io.Copy(dst, resp.Body)
	if err != nil {
		return written, fmt.Errorf("backup: read export response: %w", err)
	}
	return written, nil
}

func sanitizeErrorBody(raw []byte) string {
	body := strings.TrimSpace(string(raw))
	body = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		return r
	}, body)
	if body == "" {
		return http.StatusText(http.StatusInternalServerError)
	}
	return body
}

func (s *Service) uniqueFilename(timestamp time.Time) (string, error) {
	base := fmt.Sprintf("%s-%s%s", s.prefix, timestamp.UTC().Format(filenameTimestampLayout), ExportExtension)
	candidate := base
	for i := 1; ; i++ {
		_, err := os.Lstat(filepath.Join(s.dir, candidate))
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", fmt.Errorf("backup: inspect backup filename: %w", err)
		}
		candidate = fmt.Sprintf("%s-%s-%d%s", s.prefix, timestamp.UTC().Format(filenameTimestampLayout), i, ExportExtension)
	}
}

func (s *Service) applyRetention(keepPath string) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		s.logger.Warn("backup retention cleanup failed", "error", err)
		return
	}
	type ownedBackup struct {
		name      string
		timestamp time.Time
	}
	owned := make([]ownedBackup, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == filepath.Base(keepPath) {
			continue
		}
		ts, ok := s.parseOwnedFilename(entry.Name())
		if !ok {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		owned = append(owned, ownedBackup{name: entry.Name(), timestamp: ts})
	}
	// The newly committed backup is the newest; keepPath always survives. Sort
	// existing owned archives newest-first and retain only the remaining slots.
	sort.Slice(owned, func(i, j int) bool {
		if !owned[i].timestamp.Equal(owned[j].timestamp) {
			return owned[i].timestamp.After(owned[j].timestamp)
		}
		return owned[i].name > owned[j].name
	})
	remaining := s.retention - 1
	if remaining < 0 {
		remaining = 0
	}
	for i := remaining; i < len(owned); i++ {
		path := filepath.Join(s.dir, owned[i].name)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("backup retention remove failed", "filename", owned[i].name, "error", err)
		}
	}
}

func (s *Service) parseOwnedFilename(name string) (time.Time, bool) {
	prefix := s.prefix + "-"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ExportExtension) {
		return time.Time{}, false
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ExportExtension)
	base := middle
	if idx := strings.IndexByte(middle, '-'); idx >= 0 {
		suffix := middle[idx+1:]
		if suffix == "" {
			return time.Time{}, false
		}
		for _, r := range suffix {
			if r < '0' || r > '9' {
				return time.Time{}, false
			}
		}
		base = middle[:idx]
	}
	ts, err := time.Parse(filenameTimestampLayout, base)
	if err != nil {
		return time.Time{}, false
	}
	return ts.UTC(), true
}
