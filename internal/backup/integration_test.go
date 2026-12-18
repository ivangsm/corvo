package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var integrationSeq atomic.Int64

type sqlStatement struct {
	Status string          `json:"status"`
	Result json.RawMessage `json:"result"`
	Kind   string          `json:"kind"`
}

func testSurrealRawURL() string {
	if v := strings.TrimSpace(os.Getenv("CORVO_TEST_SURREAL_URL")); v != "" {
		return v
	}
	return "ws://127.0.0.1:18000"
}

func requireSurreal(t *testing.T, rawURL string) {
	t.Helper()
	fail := func(format string, args ...any) {
		if os.Getenv("CORVO_TEST_REQUIRE_SURREAL") == "1" {
			t.Fatalf(format, args...)
		}
		t.Skipf(format, args...)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		fail("invalid CORVO_TEST_SURREAL_URL %q", rawURL)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		fail("test SurrealDB at %s unreachable: %v", rawURL, err)
	}
	_ = conn.Close()
}

func sqlExec(ctx context.Context, client *http.Client, httpBase, ns, db, query string) ([]sqlStatement, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/sql", strings.NewReader(query))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("root", "root")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if ns != "" {
		req.Header.Set("surreal-ns", ns)
	}
	if db != "" {
		req.Header.Set("surreal-db", db)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &httpError{status: resp.StatusCode, body: string(body)}
	}
	var results []sqlStatement
	if err := json.Unmarshal(body, &results); err != nil {
		return nil, err
	}
	for _, stmt := range results {
		if stmt.Status != "OK" {
			return results, &sqlStatusError{statement: stmt}
		}
	}
	return results, nil
}

type httpError struct {
	status int
	body   string
}

func (e *httpError) Error() string {
	return "HTTP " + http.StatusText(e.status) + ": " + strings.TrimSpace(e.body)
}

type sqlStatusError struct {
	statement sqlStatement
}

func (e *sqlStatusError) Error() string {
	raw, _ := json.Marshal(e.statement)
	return "SQL statement failed: " + string(raw)
}

func TestIntegrationBackupAndRestoreToNewDatabase(t *testing.T) {
	rawURL := testSurrealRawURL()
	requireSurreal(t, rawURL)
	httpBase, err := surrealHTTPBaseURL(rawURL)
	if err != nil {
		t.Fatalf("derive HTTP base URL: %v", err)
	}
	httpClient := &http.Client{Timeout: 20 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ns := "corvo_backup_test_" + time.Now().UTC().Format("20060102150405") + "_" + itoa(integrationSeq.Add(1))
	srcDB := "src"
	dstDB := "dst"
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = sqlExec(cleanupCtx, httpClient, httpBase.String(), "", "",
			"USE NS "+ns+"; REMOVE DATABASE "+dstDB+"; REMOVE DATABASE "+srcDB+"; REMOVE NAMESPACE "+ns+";")
	})

	createQuery := "DEFINE NAMESPACE " + ns + "; USE NS " + ns + "; DEFINE DATABASE " + srcDB + "; USE DB " + srcDB + ";" +
		"DEFINE TABLE backup_probe TYPE ANY SCHEMALESS;" +
		"CREATE backup_probe:one SET name = 'alpha', score = 42;"
	if _, err := sqlExec(ctx, httpClient, httpBase.String(), "", "", createQuery); err != nil {
		t.Fatalf("seed source namespace/database: %v", err)
	}

	backupDir := t.TempDir()
	svc, err := New(Config{
		SurrealURL: rawURL,
		Username:   "root",
		Password:   "root",
		Namespace:  ns,
		Database:   srcDB,
		Dir:        backupDir,
		Interval:   time.Hour,
		Retention:  2,
		Prefix:     "corvo",
		Timeout:    20 * time.Second,
	})
	if err != nil {
		t.Fatalf("backup.New: %v", err)
	}
	result, err := svc.BackupOnce(ctx)
	if err != nil {
		t.Fatalf("BackupOnce: %v", err)
	}
	if result.Bytes <= 0 {
		t.Fatalf("backup result bytes = %d, want > 0", result.Bytes)
	}
	exportPath := filepath.Join(backupDir, result.Filename)
	content, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("read export file: %v", err)
	}
	if int64(len(content)) != result.Bytes {
		t.Fatalf("file bytes = %d, result bytes = %d", len(content), result.Bytes)
	}
	for _, want := range []string{"OPTION IMPORT;", "DEFINE TABLE backup_probe", "backup_probe:one", "alpha", "42"} {
		if !bytes.Contains(content, []byte(want)) {
			t.Fatalf("export missing %q:\n%s", want, string(content))
		}
	}

	// Restore requires the destination namespace/database to exist first.
	if _, err := sqlExec(ctx, httpClient, httpBase.String(), "", "",
		"USE NS "+ns+"; DEFINE DATABASE "+dstDB+";"); err != nil {
		t.Fatalf("create destination database: %v", err)
	}
	importReq, err := http.NewRequestWithContext(ctx, http.MethodPost, httpBase.String()+"/import", bytes.NewReader(content))
	if err != nil {
		t.Fatalf("build import request: %v", err)
	}
	importReq.SetBasicAuth("root", "root")
	importReq.Header.Set("Accept", "application/json")
	importReq.Header.Set("Content-Type", "text/plain; charset=utf-8")
	importReq.Header.Set("surreal-ns", ns)
	importReq.Header.Set("surreal-db", dstDB)
	importResp, err := httpClient.Do(importReq)
	if err != nil {
		t.Fatalf("POST /import: %v", err)
	}
	importBody, _ := io.ReadAll(importResp.Body)
	_ = importResp.Body.Close()
	if importResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /import status = %d, want 200; body=%s", importResp.StatusCode, string(importBody))
	}

	queryResults, err := sqlExec(ctx, httpClient, httpBase.String(), ns, dstDB, "SELECT * FROM backup_probe;")
	if err != nil {
		t.Fatalf("query restored database: %v", err)
	}
	if len(queryResults) == 0 {
		t.Fatalf("restored query returned no result statements")
	}
	var rows []struct {
		ID    string  `json:"id"`
		Name  string  `json:"name"`
		Score float64 `json:"score"`
	}
	if err := json.Unmarshal(queryResults[len(queryResults)-1].Result, &rows); err != nil {
		t.Fatalf("decode restored rows: %v; raw=%s", err, string(queryResults[len(queryResults)-1].Result))
	}
	if len(rows) != 1 || rows[0].Name != "alpha" || rows[0].Score != 42 || rows[0].ID != "backup_probe:one" {
		t.Fatalf("unexpected restored rows: %+v", rows)
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("read backup dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != result.Filename {
		t.Fatalf("unexpected backup dir contents after backup: %v", entries)
	}
}

func itoa(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
