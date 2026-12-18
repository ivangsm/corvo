package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/backup"
	"github.com/ivangsm/corvo/internal/identity"
)

const apiTestExport = "OPTION IMPORT;\nDEFINE TABLE backup_probe TYPE ANY SCHEMALESS;\nINSERT [ { id: backup_probe:one, name: 'alpha' } ];\n"

func newFakeBackupService(t *testing.T, count *atomic.Int64) (*backup.Service, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/export" {
			http.NotFound(w, r)
			return
		}
		if user, pass, ok := r.BasicAuth(); !ok || user != "root" || pass != "secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("surreal-ns") != "corvo_ns" || r.Header.Get("surreal-db") != "corvo_db" {
			http.Error(w, "missing target", http.StatusBadRequest)
			return
		}
		if count != nil {
			count.Add(1)
		}
		_, _ = io.WriteString(w, apiTestExport)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	svc, err := backup.New(backup.Config{
		SurrealURL: srv.URL,
		Username:   "root",
		Password:   "secret",
		Namespace:  "corvo_ns",
		Database:   "corvo_db",
		Dir:        dir,
		Interval:   time.Hour,
		Retention:  3,
		Prefix:     "corvo",
		Timeout:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("backup.New: %v", err)
	}
	return svc, dir
}

func TestAdminBackupEndpointAuthorizationDisabledAndSuccess(t *testing.T) {
	var calls atomic.Int64
	svc, backupDir := newFakeBackupService(t, &calls)
	env := newTestEnv(t, func(opts *api.Options) { opts.Backup = svc })
	boot := env.provisionOrg("Backup Org")
	ownerToken := boot.Token.Plain

	t.Run("unauthenticated rejected", func(t *testing.T) {
		rec := env.doJSON(http.MethodPost, "/v1/admin/backups", "", nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
	})

	t.Run("member human rejected", func(t *testing.T) {
		_, memberToken := env.createHumanToken(ownerToken, "Member")
		rec := env.doJSON(http.MethodPost, "/v1/admin/backups", memberToken, nil)
		assertError(t, rec, http.StatusForbidden, "forbidden", "")
		if calls.Load() != 0 {
			t.Fatalf("backup ran for member: calls=%d", calls.Load())
		}
	})

	t.Run("agent rejected", func(t *testing.T) {
		createRec := env.doJSON(http.MethodPost, "/v1/principals", ownerToken, map[string]any{
			"kind":         "agent",
			"display_name": "Backup Agent",
			"agent_parameters": map[string]any{
				"provider": "anthropic",
				"model":    "test-model",
			},
		})
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create agent status = %d; body=%s", createRec.Code, createRec.Body.String())
		}
		agent := decodeBody[createPrincipalResponse](t, createRec).Principal
		issueRec := env.doJSON(http.MethodPost, "/v1/principals/"+agent.ID+"/tokens", ownerToken, map[string]any{"label": "agent-test"})
		if issueRec.Code != http.StatusCreated {
			t.Fatalf("issue agent token status = %d; body=%s", issueRec.Code, issueRec.Body.String())
		}
		agentToken := decodeBody[identity.IssuedToken](t, issueRec).Plain
		rec := env.doJSON(http.MethodPost, "/v1/admin/backups", agentToken, nil)
		assertError(t, rec, http.StatusForbidden, "forbidden", "")
		if calls.Load() != 0 {
			t.Fatalf("backup ran for agent: calls=%d", calls.Load())
		}
	})

	t.Run("admin human triggers synchronous backup with audit and outbox", func(t *testing.T) {
		rec := env.do(http.MethodPost, "/v1/admin/backups", map[string]string{
			"Authorization": "Bearer " + ownerToken,
			"X-Request-ID":  "req-backup-trigger-1",
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
		}
		result := decodeBody[backup.Result](t, rec)
		if result.Filename == "" || result.Bytes != int64(len(apiTestExport)) || result.Timestamp.IsZero() {
			t.Fatalf("unexpected backup metadata: %+v", result)
		}
		if !strings.HasPrefix(result.Filename, "corvo-") || !strings.HasSuffix(result.Filename, ".surql") {
			t.Fatalf("filename = %q", result.Filename)
		}
		info, err := os.Stat(filepath.Join(backupDir, result.Filename))
		if err != nil {
			t.Fatalf("backup file missing: %v", err)
		}
		if info.Size() != int64(len(apiTestExport)) || info.Mode().Perm() != 0o600 {
			t.Fatalf("backup file size/mode = %d/%o", info.Size(), info.Mode().Perm())
		}
		if calls.Load() != 1 {
			t.Fatalf("export calls = %d, want 1", calls.Load())
		}
		ids := env.auditRequestIDs("backup.created")
		if !containsString(ids, "req-backup-trigger-1") {
			t.Fatalf("audit request ids = %v, want req-backup-trigger-1", ids)
		}
		rows := env.queryRows(`SELECT entity_id FROM outbox_event WHERE event_type = 'backup.created';`, nil)
		if len(rows) != 1 {
			t.Fatalf("outbox rows = %v, want 1", rows)
		}
		if got, _ := rows[0]["entity_id"].(string); got != result.Filename {
			t.Fatalf("outbox entity_id = %q, want %q", got, result.Filename)
		}
		metricsRec := env.doWithToken(http.MethodGet, "/metrics", ownerToken, nil)
		if metricsRec.Code != http.StatusOK {
			t.Fatalf("metrics status = %d, want 200; body=%s", metricsRec.Code, metricsRec.Body.String())
		}
		metricsBody := metricsRec.Body.String()
		for _, want := range []string{
			"corvo_backup_enabled 1",
			`corvo_backup_runs_total{result="success"} 1`,
			`corvo_backup_runs_total{result="failure"} 0`,
			"corvo_backup_last_success_timestamp_seconds ",
			"corvo_backup_last_size_bytes " + strconv.Itoa(len(apiTestExport)),
		} {
			if !strings.Contains(metricsBody, want) {
				t.Fatalf("metrics missing %q:\n%s", want, metricsBody)
			}
		}
	})

	t.Run("admin role human also authorized", func(t *testing.T) {
		_, adminToken := env.createHumanTokenWithRole(ownerToken, "Admin Two", "admin")
		rec := env.doJSON(http.MethodPost, "/v1/admin/backups", adminToken, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestAdminBackupEndpointDisabledReturns503(t *testing.T) {
	env := newTestEnv(t, nil)
	boot := env.provisionOrg("Backup Disabled Org")
	rec := env.doJSON(http.MethodPost, "/v1/admin/backups", boot.Token.Plain, nil)
	payload := assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
	if !strings.Contains(strings.ToLower(payload.Message), "disabled") {
		t.Fatalf("error message = %q, want explicit disabled reason", payload.Message)
	}
}
