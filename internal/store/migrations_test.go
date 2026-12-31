package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ivangsm/corvo/internal/id"
)

func mustID(t *testing.T, prefix string) string {
	t.Helper()
	value, err := id.New(prefix)
	if err != nil {
		t.Fatalf("id.New(%s): %v", prefix, err)
	}
	return value
}

func embeddedMigrationCount(t *testing.T) int {
	t.Helper()
	migs, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatalf("loadEmbeddedMigrations: %v", err)
	}
	return len(migs)
}

func TestParseMigrations(t *testing.T) {
	fsys := fstest.MapFS{
		"0010_beta.surql":  &fstest.MapFile{Data: []byte("SELECT 10;")},
		"0002_alpha.surql": &fstest.MapFile{Data: []byte("SELECT 2;")},
		"README.txt":       &fstest.MapFile{Data: []byte("ignored")},
	}
	migs, err := parseMigrations(fsys)
	if err != nil {
		t.Fatalf("parseMigrations: %v", err)
	}
	if len(migs) != 2 {
		t.Fatalf("got %d migrations, want 2", len(migs))
	}
	if migs[0].Version != 2 || migs[0].Name != "0002_alpha" || migs[0].SQL != "SELECT 2;" {
		t.Errorf("unexpected first migration: %+v", migs[0])
	}
	if migs[1].Version != 10 || migs[1].Name != "0010_beta" || migs[1].SQL != "SELECT 10;" {
		t.Errorf("unexpected second migration: %+v", migs[1])
	}
	sum := sha256.Sum256([]byte("SELECT 2;"))
	if migs[0].Checksum != hex.EncodeToString(sum[:]) {
		t.Errorf("checksum = %q, want %q", migs[0].Checksum, hex.EncodeToString(sum[:]))
	}

	if _, err := parseMigrations(fstest.MapFS{"nodigits.surql": &fstest.MapFile{Data: []byte("")}}); err == nil {
		t.Errorf("expected error for filename without version")
	}
	if _, err := parseMigrations(fstest.MapFS{
		"0001_a.surql": &fstest.MapFile{Data: []byte("")},
		"1_b.surql":    &fstest.MapFile{Data: []byte("")},
	}); err == nil {
		t.Errorf("expected error for duplicate version")
	}
}

func TestApplyMigrationsFreshDatabase(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)

	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}

	history := requireRows(t, s, `SELECT version, name, checksum, applied_at FROM corvo_migration ORDER BY version ASC;`, nil)
	wantMigrations := embeddedMigrationCount(t)
	if len(history) != wantMigrations {
		t.Fatalf("migration history rows = %d, want %d: %#v", len(history), wantMigrations, history)
	}
	if v, ok := intValue(history[0]["version"]); !ok || v != 1 || history[0]["name"] != "0001_identity_core" {
		t.Fatalf("unexpected migration record: %#v", history[0])
	}
	for i, row := range history {
		if v, ok := intValue(row["version"]); !ok || v != i+1 {
			t.Fatalf("unexpected migration version at index %d: %#v", i, row)
		}
		if c, ok := row["checksum"].(string); !ok || len(c) != 64 {
			t.Fatalf("unexpected migration checksum: %#v", row["checksum"])
		}
	}
	if c, ok := history[0]["checksum"].(string); !ok || len(c) != 64 {
		t.Fatalf("unexpected migration checksum: %#v", history[0]["checksum"])
	}
	requireTime(t, history[0]["applied_at"], "applied_at default")

	orgID := mustID(t, id.PrefixOrganization)
	wsID := mustID(t, id.PrefixWorkspace)
	projectID := mustID(t, id.PrefixProject)
	humanID := mustID(t, id.PrefixPrincipal)
	agentID := mustID(t, id.PrefixPrincipal)
	profileID := mustID(t, id.PrefixAgentProfile)
	tokenID := mustID(t, id.PrefixAPIToken)
	auditID := mustID(t, id.PrefixAuditEvent)
	outboxID := mustID(t, id.PrefixOutboxEvent)

	requireExec(t, s, `CREATE organization SET id = $id, name = 'Acme';`, map[string]any{"id": orgID})
	requireExec(t, s, `CREATE workspace SET id = $id, org_id = $org_id, name = 'Core';`,
		map[string]any{"id": wsID, "org_id": orgID})
	requireExec(t, s, `CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Corvo';`,
		map[string]any{"id": projectID, "org_id": orgID, "workspace_id": wsID})
	requireExec(t, s, `CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Ada', email = 'ada@example.com', role = 'owner';`,
		map[string]any{"id": humanID, "org_id": orgID})
	requireExec(t, s, `CREATE principal SET id = $id, org_id = $org_id, kind = 'agent', display_name = 'Scout', role = 'agent';`,
		map[string]any{"id": agentID, "org_id": orgID})
	requireExec(t, s, `CREATE agent_profile SET id = $id, principal_id = $principal_id, org_id = $org_id, provider = 'anthropic', model = 'claude', model_version = 'v1', reasoning_mode = 'extended', reasoning_effort = 'high', harness = 'claude-code', harness_version = '1.0', client_version = '0.1', execution_mode = 'auto', parameters_json = '{"temperature":0}';`,
		map[string]any{"id": profileID, "principal_id": agentID, "org_id": orgID})
	requireExec(t, s, `CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id, token_hash = 'sha256:token1', token_hint = '...abcd', label = 'default';`,
		map[string]any{"id": tokenID, "org_id": orgID, "principal_id": humanID})
	requireExec(t, s, `CREATE audit_event SET id = $id, org_id = $org_id, workspace_id = $workspace_id, project_id = $project_id, chain_id = 'chain-1', chain_seq = 1, actor_principal_id = $actor_id, actor_kind = 'human', action = 'project.create', resource_type = 'project', resource_id = $project_id, outcome = 'allow', request_id = 'req_1', previous_hash = '', hash = 'hash-1';`,
		map[string]any{"id": auditID, "org_id": orgID, "workspace_id": wsID, "project_id": projectID, "actor_id": humanID})
	requireExec(t, s, `CREATE outbox_event SET id = $id, org_id = $org_id, workspace_id = $workspace_id, project_id = $project_id, sequence = 1, event_type = 'project.created', entity_type = 'project', entity_id = $project_id, payload_json = '{}';`,
		map[string]any{"id": outboxID, "org_id": orgID, "workspace_id": wsID, "project_id": projectID})

	// Verify each domain table has its row and declared values/defaults.
	orgRows := requireRows(t, s, `SELECT name, created_at, updated_at FROM organization;`, nil)
	if len(orgRows) != 1 || orgRows[0]["name"] != "Acme" {
		t.Fatalf("organization row: %#v", orgRows)
	}
	requireTime(t, orgRows[0]["created_at"], "organization created_at default")
	requireTime(t, orgRows[0]["updated_at"], "organization updated_at default")

	wsRows := requireRows(t, s, `SELECT org_id, name FROM workspace;`, nil)
	if len(wsRows) != 1 || wsRows[0]["org_id"] != orgID || wsRows[0]["name"] != "Core" {
		t.Fatalf("workspace row: %#v", wsRows)
	}
	projectRows := requireRows(t, s, `SELECT org_id, workspace_id, name, description FROM project;`, nil)
	if len(projectRows) != 1 || projectRows[0]["org_id"] != orgID || projectRows[0]["workspace_id"] != wsID ||
		projectRows[0]["name"] != "Corvo" || projectRows[0]["description"] != nil {
		t.Fatalf("project row: %#v", projectRows)
	}
	principalRows := requireRows(t, s, `SELECT kind, display_name, email, role, status FROM principal ORDER BY display_name ASC;`, nil)
	if len(principalRows) != 2 {
		t.Fatalf("principal rows: %#v", principalRows)
	}
	if principalRows[0]["display_name"] != "Ada" || principalRows[0]["kind"] != "human" ||
		principalRows[0]["email"] != "ada@example.com" || principalRows[0]["role"] != "owner" || principalRows[0]["status"] != "active" {
		t.Fatalf("human principal row: %#v", principalRows[0])
	}
	if principalRows[1]["display_name"] != "Scout" || principalRows[1]["kind"] != "agent" ||
		principalRows[1]["email"] != nil || principalRows[1]["role"] != "agent" || principalRows[1]["status"] != "active" {
		t.Fatalf("agent principal row: %#v", principalRows[1])
	}
	profileRows := requireRows(t, s, `SELECT principal_id, org_id, provider, model, model_version, parameters_json FROM agent_profile;`, nil)
	if len(profileRows) != 1 || profileRows[0]["principal_id"] != agentID || profileRows[0]["org_id"] != orgID ||
		profileRows[0]["provider"] != "anthropic" || profileRows[0]["model"] != "claude" ||
		profileRows[0]["model_version"] != "v1" || profileRows[0]["parameters_json"] != `{"temperature":0}` {
		t.Fatalf("agent_profile row: %#v", profileRows)
	}
	tokenRows := requireRows(t, s, `SELECT org_id, principal_id, token_hash, token_hint, label, status, expires_at, last_used_at, revoked_at FROM api_token;`, nil)
	if len(tokenRows) != 1 || tokenRows[0]["org_id"] != orgID || tokenRows[0]["principal_id"] != humanID ||
		tokenRows[0]["token_hash"] != "sha256:token1" || tokenRows[0]["token_hint"] != "...abcd" ||
		tokenRows[0]["label"] != "default" || tokenRows[0]["status"] != "active" ||
		tokenRows[0]["expires_at"] != nil || tokenRows[0]["last_used_at"] != nil || tokenRows[0]["revoked_at"] != nil {
		t.Fatalf("api_token row: %#v", tokenRows)
	}
	auditRows := requireRows(t, s, `SELECT org_id, workspace_id, project_id, chain_id, chain_seq, actor_principal_id, actor_kind, action, resource_type, resource_id, outcome, request_id, trace_id, before_hash, after_hash, metadata_json, previous_hash, hash, created_at FROM audit_event;`, nil)
	if len(auditRows) != 1 || auditRows[0]["org_id"] != orgID || auditRows[0]["workspace_id"] != wsID ||
		auditRows[0]["project_id"] != projectID || auditRows[0]["chain_id"] != "chain-1" ||
		auditRows[0]["actor_principal_id"] != humanID || auditRows[0]["actor_kind"] != "human" ||
		auditRows[0]["action"] != "project.create" || auditRows[0]["resource_type"] != "project" ||
		auditRows[0]["resource_id"] != projectID || auditRows[0]["outcome"] != "allow" ||
		auditRows[0]["request_id"] != "req_1" || auditRows[0]["trace_id"] != nil ||
		auditRows[0]["before_hash"] != nil || auditRows[0]["after_hash"] != nil ||
		auditRows[0]["metadata_json"] != nil || auditRows[0]["previous_hash"] != "" ||
		auditRows[0]["hash"] != "hash-1" {
		t.Fatalf("audit_event row: %#v", auditRows[0])
	}
	if seq, ok := intValue(auditRows[0]["chain_seq"]); !ok || seq != 1 {
		t.Fatalf("audit_event chain_seq: %#v", auditRows[0]["chain_seq"])
	}
	requireTime(t, auditRows[0]["created_at"], "audit_event created_at default")
	outboxRows := requireRows(t, s, `SELECT org_id, workspace_id, project_id, sequence, event_type, entity_type, entity_id, payload_json, created_at FROM outbox_event;`, nil)
	if len(outboxRows) != 1 || outboxRows[0]["org_id"] != orgID || outboxRows[0]["workspace_id"] != wsID ||
		outboxRows[0]["project_id"] != projectID || outboxRows[0]["event_type"] != "project.created" ||
		outboxRows[0]["entity_type"] != "project" || outboxRows[0]["entity_id"] != projectID ||
		outboxRows[0]["payload_json"] != "{}" {
		t.Fatalf("outbox_event row: %#v", outboxRows[0])
	}
	if seq, ok := intValue(outboxRows[0]["sequence"]); !ok || seq != 1 {
		t.Fatalf("outbox_event sequence: %#v", outboxRows[0]["sequence"])
	}
	requireTime(t, outboxRows[0]["created_at"], "outbox_event created_at default")

	// Explicit timestamps are allowed on DEFAULT time::now() fields.
	explicitTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	secondOrgID := mustID(t, id.PrefixOrganization)
	requireExec(t, s, `CREATE organization SET id = $id, name = 'Explicit', created_at = $ts, updated_at = $ts;`,
		map[string]any{"id": secondOrgID, "ts": explicitTime})
	explicitRows := requireRows(t, s, `SELECT created_at FROM organization WHERE name = 'Explicit';`, nil)
	if len(explicitRows) != 1 {
		t.Fatalf("explicit organization row: %#v", explicitRows)
	}
	if got := requireTime(t, explicitRows[0]["created_at"], "explicit created_at"); !got.Equal(explicitTime) {
		t.Fatalf("explicit created_at = %s, want %s", got, explicitTime)
	}

	// SCHEMAFULL rejects undeclared fields and ASSERT enforces principal.kind.
	if err := s.Exec(ctx, `CREATE organization SET id = $id, name = 'Bad', undeclared_field = 'x';`,
		map[string]any{"id": mustID(t, id.PrefixOrganization)}); err == nil {
		t.Errorf("SCHEMAFULL accepted undeclared field")
	}
	if err := s.Exec(ctx, `CREATE principal SET id = $id, org_id = $org_id, kind = 'robot', display_name = 'R', role = 'agent';`,
		map[string]any{"id": mustID(t, id.PrefixPrincipal), "org_id": orgID}); err == nil {
		t.Errorf("principal kind ASSERT accepted robot")
	}

	// Unique indexes reject duplicates even with new record IDs.
	uniqueChecks := []struct {
		name string
		sql  string
		vars map[string]any
	}{
		{
			name: "organization id",
			sql:  `CREATE organization SET id = $id, name = 'Dup';`,
			vars: map[string]any{"id": orgID},
		},
		{
			name: "agent_profile principal_id",
			sql:  `CREATE agent_profile SET id = $id, principal_id = $principal_id, org_id = $org_id, provider = 'p', model = 'm';`,
			vars: map[string]any{"id": mustID(t, id.PrefixAgentProfile), "principal_id": agentID, "org_id": orgID},
		},
		{
			name: "api_token token_hash",
			sql:  `CREATE api_token SET id = $id, org_id = $org_id, principal_id = $principal_id, token_hash = 'sha256:token1', token_hint = 'h', label = 'l';`,
			vars: map[string]any{"id": mustID(t, id.PrefixAPIToken), "org_id": orgID, "principal_id": humanID},
		},
		{
			name: "audit_event chain_id chain_seq",
			sql:  `CREATE audit_event SET id = $id, org_id = $org_id, chain_id = 'chain-1', chain_seq = 1, actor_principal_id = $actor_id, actor_kind = 'human', action = 'a', resource_type = 'r', resource_id = 'r1', outcome = 'allow', request_id = 'req_2', previous_hash = '', hash = 'h2';`,
			vars: map[string]any{"id": mustID(t, id.PrefixAuditEvent), "org_id": orgID, "actor_id": humanID},
		},
		{
			name: "outbox_event org_id sequence",
			sql:  `CREATE outbox_event SET id = $id, org_id = $org_id, sequence = 1, event_type = 'e', entity_type = 't', entity_id = 'i', payload_json = '{}';`,
			vars: map[string]any{"id": mustID(t, id.PrefixOutboxEvent), "org_id": orgID},
		},
	}
	for _, tc := range uniqueChecks {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Exec(ctx, tc.sql, tc.vars); err == nil {
				t.Errorf("duplicate insert succeeded; expected unique index error")
			}
		})
	}

	// Second call is a no-op.
	before := len(requireRows(t, s, `SELECT version FROM corvo_migration;`, nil))
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("second ApplyMigrations: %v", err)
	}
	after := len(requireRows(t, s, `SELECT version FROM corvo_migration;`, nil))
	wantMigrations = embeddedMigrationCount(t)
	if before != wantMigrations || after != wantMigrations {
		t.Fatalf("migration history rows before=%d after=%d, want %d and %d", before, after, wantMigrations, wantMigrations)
	}
	// Existing data remains untouched.
	if rows := requireRows(t, s, `SELECT name FROM organization;`, nil); len(rows) != 2 {
		t.Fatalf("organization rows after second ApplyMigrations = %d, want 2", len(rows))
	}
}

func TestApplyMigrationsConcurrent(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)

	const callers = 8
	start := make(chan struct{})
	errCh := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := s.ApplyMigrations(ctx); err != nil {
				errCh <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent ApplyMigrations: %v", err)
	}
	rows := requireRows(t, s, `SELECT version FROM corvo_migration;`, nil)
	wantMigrations := embeddedMigrationCount(t)
	if len(rows) != wantMigrations {
		t.Fatalf("migration history rows = %d, want %d", len(rows), wantMigrations)
	}
}

func TestMigrationChecksumMismatch(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)

	mig := migration{
		Version:  999,
		Name:     "fake_one",
		Checksum: "checksum-a",
		SQL: `
			DEFINE TABLE IF NOT EXISTS fake_table SCHEMAFULL;
			DEFINE FIELD IF NOT EXISTS name ON fake_table TYPE string;
		`,
	}
	if err := s.applyMigrations(ctx, []migration{mig}); err != nil {
		t.Fatalf("apply initial fake migration: %v", err)
	}
	if err := s.applyMigrations(ctx, []migration{mig}); err != nil {
		t.Fatalf("re-apply identical fake migration: %v", err)
	}

	mismatch := mig
	mismatch.Checksum = "checksum-b"
	err := s.applyMigrations(ctx, []migration{mismatch})
	if err == nil {
		t.Fatalf("expected checksum mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("unexpected mismatch error: %v", err)
	}
	rows := requireRows(t, s, `SELECT version, checksum FROM corvo_migration;`, nil)
	if len(rows) != 1 || rows[0]["checksum"] != "checksum-a" {
		t.Fatalf("migration record changed after mismatch: %#v", rows)
	}

	// The embedded migration list also rejects a checksum mismatch for an
	// already-applied version.
	embedded, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatalf("loadEmbeddedMigrations: %v", err)
	}
	if len(embedded) == 0 {
		t.Fatalf("no embedded migrations found")
	}
	if err := s.applyMigrations(ctx, embedded); err != nil {
		t.Fatalf("apply embedded migrations: %v", err)
	}
	tampered := append([]migration(nil), embedded...)
	tampered[0].Checksum = strings.Repeat("0", 64)
	err = s.applyMigrations(ctx, tampered)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("embedded checksum mismatch: err = %v, want checksum mismatch error", err)
	}
}

func TestFailedMigrationNotRecordedAndRetryable(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)

	good := migration{
		Version:  1,
		Name:     "base",
		Checksum: "c1",
		SQL: `
			DEFINE TABLE IF NOT EXISTS base_table SCHEMAFULL;
			DEFINE FIELD IF NOT EXISTS name ON base_table TYPE string;
		`,
	}
	bad := migration{
		Version:  2,
		Name:     "broken",
		Checksum: "c2",
		SQL: `
			DEFINE TABLE IF NOT EXISTS broken_table SCHEMAFULL;
			DEFINE FIELD IF NOT EXISTS name ON broken_table TYPE string;
			THIS IS NOT VALID SURREALQL;
		`,
	}
	if err := s.applyMigrations(ctx, []migration{good, bad}); err == nil {
		t.Fatalf("expected bad migration to fail")
	}
	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		t.Fatalf("appliedMigrations: %v", err)
	}
	if len(applied) != 1 || applied[1].Checksum != "c1" {
		t.Fatalf("failed migration was recorded or base missing: %#v", applied)
	}

	// Retrying after fixing the pending migration succeeds and applies it.
	fixed := migration{
		Version:  2,
		Name:     "broken",
		Checksum: "c2-fixed",
		SQL: `
			DEFINE TABLE IF NOT EXISTS fixed_table SCHEMAFULL;
			DEFINE FIELD IF NOT EXISTS name ON fixed_table TYPE string;
		`,
	}
	if err := s.applyMigrations(ctx, []migration{good, fixed}); err != nil {
		t.Fatalf("retry with fixed migration: %v", err)
	}
	requireExec(t, s, `CREATE fixed_table SET name = 'ok';`, nil)
	rows := requireRows(t, s, `SELECT name FROM fixed_table;`, nil)
	if len(rows) != 1 || rows[0]["name"] != "ok" {
		t.Fatalf("fixed table row: %#v", rows)
	}
	applied, err = s.appliedMigrations(ctx)
	if err != nil {
		t.Fatalf("appliedMigrations after retry: %v", err)
	}
	if len(applied) != 2 || applied[2].Checksum != "c2-fixed" {
		t.Fatalf("unexpected applied migrations after retry: %#v", applied)
	}
}

func TestApplyMigrationsConcurrentAcrossStores(t *testing.T) {
	first := newTestStore(t, 2)
	ctx := testContext(t)

	second, err := Open(ctx, first.cfg)
	if err != nil {
		t.Fatalf("Open second store: %v", err)
	}
	t.Cleanup(func() {
		_ = second.Close()
	})

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*Store{first, second} {
		wg.Add(1)
		go func(idx int, st *Store) {
			defer wg.Done()
			<-start
			errs[idx] = st.ApplyMigrations(ctx)
		}(i, s)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent ApplyMigrations across stores (store %d, other=%v): %v", i, errs[1-i], err)
		}
	}
	rows := requireRows(t, first, `SELECT version FROM corvo_migration;`, nil)
	wantMigrations := embeddedMigrationCount(t)
	if len(rows) != wantMigrations {
		t.Fatalf("migration history rows = %d, want %d", len(rows), wantMigrations)
	}
}

func TestApplyMigrationsAfterClosedStore(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := testContext(t)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	err := s.ApplyMigrations(ctx)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("ApplyMigrations on closed store error = %v, want ErrClosed", err)
	}
}

func TestApplyMigrationsOnPopulatedPreDetailDatabase(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	migs, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatalf("loadEmbeddedMigrations: %v", err)
	}
	if len(migs) < 13 {
		t.Fatalf("expected at least 13 migrations, got %d", len(migs))
	}
	// Simulate an existing production database at migration 12 with task rows.
	base := make([]migration, 0, 12)
	for _, m := range migs {
		if m.Version <= 12 {
			base = append(base, m)
		}
	}
	if err := s.applyMigrations(ctx, base); err != nil {
		t.Fatalf("apply base migrations: %v", err)
	}

	orgID := mustID(t, id.PrefixOrganization)
	wsID := mustID(t, id.PrefixWorkspace)
	projectID := mustID(t, id.PrefixProject)
	principalID := mustID(t, id.PrefixPrincipal)
	taskID := mustID(t, id.PrefixTask)
	requireExec(t, s, `CREATE organization SET id = $id, name = 'Legacy';`, map[string]any{"id": orgID})
	requireExec(t, s, `CREATE workspace SET id = $id, org_id = $org_id, name = 'Legacy WS';`,
		map[string]any{"id": wsID, "org_id": orgID})
	requireExec(t, s, `CREATE project SET id = $id, org_id = $org_id, workspace_id = $workspace_id, name = 'Legacy Project';`,
		map[string]any{"id": projectID, "org_id": orgID, "workspace_id": wsID})
	requireExec(t, s, `CREATE principal SET id = $id, org_id = $org_id, kind = 'human', display_name = 'Legacy User', role = 'owner';`,
		map[string]any{"id": principalID, "org_id": orgID})
	requireExec(t, s, `CREATE task SET id = $id, org_id = $org_id, workspace_id = $workspace_id,
		project_id = $project_id, workflow_id = 'wfl_legacy', workflow_version = 1,
		title = 'Existing task', status = 'todo', priority = 2, created_by = $created_by;`,
		map[string]any{
			"id": taskID, "org_id": orgID, "workspace_id": wsID, "project_id": projectID, "created_by": principalID,
		})

	// Applying every remaining embedded migration must succeed on the populated
	// SCHEMAFULL table and backfill the new required columns.
	if err := s.applyMigrations(ctx, migs); err != nil {
		t.Fatalf("apply migrations on populated database: %v", err)
	}
	rows := requireRows(t, s, `SELECT position, time_estimate_seconds, sprint_points, start_date, tags_json FROM task;`, nil)
	if len(rows) != 1 {
		t.Fatalf("migrated task rows = %d, want 1", len(rows))
	}
	row := rows[0]
	for _, field := range []string{"position", "time_estimate_seconds", "sprint_points"} {
		if v, ok := intValue(row[field]); !ok || v != 0 {
			t.Fatalf("backfilled %s = %#v, want 0", field, row[field])
		}
	}
	if row["start_date"] != nil || row["tags_json"] != nil {
		t.Fatalf("nullable detail fields = %#v / %#v, want NONE", row["start_date"], row["tags_json"])
	}
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("re-apply embedded migrations after upgrade: %v", err)
	}
}

func TestNewMigrationsRequireExistingRowBackfill(t *testing.T) {
	migs, err := loadEmbeddedMigrations()
	if err != nil {
		t.Fatalf("loadEmbeddedMigrations: %v", err)
	}
	knownTables := map[string]bool{}
	tableRE := regexp.MustCompile(`(?i)^DEFINE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_]*)`)
	fieldOnRE := regexp.MustCompile(`(?i)^DEFINE\s+FIELD\s+(?:IF\s+NOT\s+EXISTS\s+|OVERWRITE\s+)?[A-Za-z_][A-Za-z0-9_]*\s+ON\s+([A-Za-z_][A-Za-z0-9_]*)`)
	typeRE := regexp.MustCompile(`(?is)\bTYPE\s+(.+?)(?:\s+(?:FLEXIBLE|DEFAULT|READONLY|VALUE|ASSERT|PERMISSIONS|COMMENT|MIGRATE|REFERENCE|INLINE|GRAPHQL)\b|$)`)
	for _, m := range migs {
		stmtTables := map[string]bool{}
		for _, raw := range strings.Split(m.SQL, ";") {
			stmt := strings.TrimSpace(stripSQLComments(raw))
			if stmt == "" {
				continue
			}
			if match := tableRE.FindStringSubmatch(stmt); match != nil {
				stmtTables[match[1]] = true
				continue
			}
			fieldMatch := fieldOnRE.FindStringSubmatch(stmt)
			if fieldMatch == nil {
				continue
			}
			table := fieldMatch[1]
			if m.Version < 13 || !knownTables[table] {
				continue
			}
			if strings.Contains(strings.ToUpper(stmt), "MIGRATE EXISTING ROWS") {
				continue
			}
			typeMatch := typeRE.FindStringSubmatch(stmt)
			if typeMatch == nil {
				continue
			}
			fieldType := strings.ToLower(strings.TrimSpace(typeMatch[1]))
			if strings.HasPrefix(fieldType, "option<") || fieldType == "option" || fieldType == "any" {
				continue
			}
			t.Fatalf("migration %d (%s) adds required field %q (TYPE %s) to existing table %q without MIGRATE EXISTING ROWS",
				m.Version, m.Name, stmt, fieldType, table)
		}
		for table := range stmtTables {
			knownTables[table] = true
		}
	}
}

func stripSQLComments(sql string) string {
	var b strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		if idx := strings.Index(line, "--"); idx >= 0 {
			line = line[:idx]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
