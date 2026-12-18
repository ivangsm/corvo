package events

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/id"
	"github.com/ivangsm/corvo/internal/store"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

const defaultTestSurrealURL = "ws://127.0.0.1:18000"

var testDBSeq atomic.Int64

func testSurrealURL() string {
	if value := strings.TrimSpace(os.Getenv("CORVO_TEST_SURREAL_URL")); value != "" {
		return value
	}
	return defaultTestSurrealURL
}

func requireTestServer(t *testing.T, rawURL string) {
	t.Helper()
	failOrSkip := func(format string, args ...any) {
		if strings.TrimSpace(os.Getenv("CORVO_TEST_REQUIRE_SURREAL")) == "1" {
			t.Fatalf(format, args...)
		}
		t.Skipf(format, args...)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		failOrSkip("invalid test SurrealDB URL %q", rawURL)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		failOrSkip("test SurrealDB server at %s is unreachable: %v", rawURL, err)
	}
	_ = conn.Close()
}

func uniqueDBName(testName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(testName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "_")
	if len(name) > 48 {
		name = name[:48]
	}
	return fmt.Sprintf("corvo_events_%d_%d_%s", time.Now().UnixNano(), testDBSeq.Add(1), name)
}

func newTestStore(t *testing.T, poolSize int) *store.Store {
	t.Helper()
	rawURL := testSurrealURL()
	requireTestServer(t, rawURL)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := store.Open(ctx, store.Config{
		URL:       rawURL,
		Username:  "root",
		Password:  "root",
		Namespace: "corvo",
		Database:  uniqueDBName(t.Name()),
		PoolSize:  poolSize,
	})
	if err != nil {
		t.Fatalf("Open test store: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	if err := s.ApplyMigrations(ctx); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}
	return s
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func mustID(t *testing.T, prefix string) string {
	t.Helper()
	value, err := id.New(prefix)
	if err != nil {
		t.Fatalf("id.New(%s): %v", prefix, err)
	}
	return value
}

func requireRows(t *testing.T, s *store.Store, query string, vars map[string]any) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := s.Query(ctx, query, vars)
	rows, err := decodeRows(res, err)
	if err != nil {
		t.Fatalf("query failed: %v\nSQL: %s", err, query)
	}
	return rows
}

func sampleParams(orgID string) RecordParams {
	return RecordParams{
		OrgID:            orgID,
		ActorPrincipalID: "prn_actor",
		ActorKind:        "human",
		Action:           "project.create",
		ResourceType:     "project",
		ResourceID:       "prj_target",
		Outcome:          "success",
		RequestID:        "req_test",
		TraceID:          "trace_test",
		Metadata:         map[string]any{"b": "two", "a": "one"},
	}
}

func TestChainID(t *testing.T) {
	cases := []struct {
		name string
		p    RecordParams
		want string
	}{
		{"project wins", RecordParams{OrgID: "o", WorkspaceID: "w", ProjectID: "p"}, "project:p"},
		{"workspace fallback", RecordParams{OrgID: "o", WorkspaceID: "w"}, "workspace:w"},
		{"org fallback", RecordParams{OrgID: "o"}, "org:o"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ChainID(tc.p); got != tc.want {
				t.Fatalf("ChainID = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRecordTxGenesisAndMultiEventChain(t *testing.T) {
	s := newTestStore(t, 4)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	wsID := mustID(t, id.PrefixWorkspace)
	prjID := mustID(t, id.PrefixProject)
	w := NewWriter()

	p1 := sampleParams(orgID)
	p1.WorkspaceID = wsID
	p1.ProjectID = prjID
	p1.Outbox = &OutboxInput{
		EventType:  "project.created",
		EntityType: "project",
		EntityID:   prjID,
		Payload:    map[string]any{"b": 2, "a": 1},
	}
	var r1 RecordResult
	if err := s.Tx(ctx, func(tx *store.Tx) error {
		var err error
		r1, err = w.RecordTx(ctx, tx, p1)
		return err
	}); err != nil {
		t.Fatalf("RecordTx event 1: %v", err)
	}
	if !strings.HasPrefix(r1.AuditEventID, id.PrefixAuditEvent+"_") {
		t.Fatalf("audit id = %q", r1.AuditEventID)
	}
	if len(r1.AuditHash) != 64 || r1.AuditHash != strings.ToLower(r1.AuditHash) {
		t.Fatalf("audit hash = %q", r1.AuditHash)
	}
	if !strings.HasPrefix(r1.OutboxEventID, id.PrefixOutboxEvent+"_") || r1.OutboxSequence != 1 {
		t.Fatalf("outbox result = %+v", r1)
	}

	p2 := sampleParams(orgID)
	p2.WorkspaceID = wsID
	p2.ProjectID = prjID
	p2.Action = "project.update"
	p2.Metadata = nil
	p2.Outbox = &OutboxInput{
		EventType:  "project.updated",
		EntityType: "project",
		EntityID:   prjID,
		Payload:    nil,
	}
	var r2 RecordResult
	if err := s.Tx(ctx, func(tx *store.Tx) error {
		var err error
		r2, err = w.RecordTx(ctx, tx, p2)
		return err
	}); err != nil {
		t.Fatalf("RecordTx event 2: %v", err)
	}
	if r2.OutboxSequence != 2 {
		t.Fatalf("outbox sequence 2 = %d, want 2", r2.OutboxSequence)
	}

	chainID := "project:" + prjID
	if err := VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
	if err := VerifyChain(ctx, s, "project:missing"); err != nil {
		t.Fatalf("VerifyChain empty chain = %v, want nil", err)
	}
	if err := VerifyChain(ctx, s, "  "); err == nil {
		t.Fatalf("VerifyChain blank chain id: expected error")
	}
	if err := VerifyChain(ctx, nil, chainID); err == nil {
		t.Fatalf("VerifyChain nil store: expected error")
	}

	rows := requireRows(t, s,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, chain_id, chain_seq,
			actor_principal_id, actor_kind, action, resource_type, resource_id, outcome,
			request_id, trace_id, before_hash, after_hash, metadata_json, previous_hash, hash,
			created_at
		FROM audit_event WHERE chain_id = $chain_id ORDER BY chain_seq ASC;`,
		map[string]any{"chain_id": chainID})
	if len(rows) != 2 {
		t.Fatalf("audit rows = %d, want 2", len(rows))
	}
	if rows[0]["id"] != r1.AuditEventID || rows[1]["id"] != r2.AuditEventID {
		t.Fatalf("audit ids = %#v, %#v", rows[0]["id"], rows[1]["id"])
	}
	if seq, _ := intValue(rows[0]["chain_seq"]); seq != 1 {
		t.Fatalf("event1 seq = %v", rows[0]["chain_seq"])
	}
	if rows[0]["previous_hash"] != genesisHash {
		t.Fatalf("event1 previous_hash = %v, want genesis", rows[0]["previous_hash"])
	}
	if rows[1]["previous_hash"] != r1.AuditHash || rows[1]["hash"] != r2.AuditHash {
		t.Fatalf("event2 linkage mismatch: %#v", rows[1])
	}
	if rows[0]["metadata_json"] != `{"a":"one","b":"two"}` {
		t.Fatalf("event1 metadata_json = %v", rows[0]["metadata_json"])
	}
	if rows[1]["metadata_json"] != `{}` {
		t.Fatalf("event2 metadata_json = %v, want {}", rows[1]["metadata_json"])
	}
	if rows[0]["workspace_id"] != wsID || rows[0]["project_id"] != prjID || rows[0]["trace_id"] != "trace_test" {
		t.Fatalf("event1 scope fields: %#v", rows[0])
	}
	if rows[0]["before_hash"] != nil || rows[0]["after_hash"] != nil {
		t.Fatalf("unexpected before/after hashes: %#v", rows[0])
	}
	if created, ok := asTime(rows[0]["created_at"]); !ok || created.IsZero() {
		t.Fatalf("created_at not a datetime: %T(%v)", rows[0]["created_at"], rows[0]["created_at"])
	}

	outbox := requireRows(t, s,
		`SELECT record::id(id) AS id, org_id, workspace_id, project_id, sequence, event_type,
			entity_type, entity_id, payload_json
		FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": orgID})
	if len(outbox) != 2 {
		t.Fatalf("outbox rows = %d, want 2", len(outbox))
	}
	if outbox[0]["id"] != r1.OutboxEventID || outbox[1]["id"] != r2.OutboxEventID {
		t.Fatalf("outbox ids: %#v %#v", outbox[0]["id"], outbox[1]["id"])
	}
	if seq, _ := intValue(outbox[0]["sequence"]); seq != 1 {
		t.Fatalf("outbox seq 0 = %v", outbox[0]["sequence"])
	}
	if seq, _ := intValue(outbox[1]["sequence"]); seq != 2 {
		t.Fatalf("outbox seq 1 = %v", outbox[1]["sequence"])
	}
	if outbox[0]["payload_json"] != `{"a":1,"b":2}` || outbox[1]["payload_json"] != `{}` {
		t.Fatalf("outbox payloads: %v / %v", outbox[0]["payload_json"], outbox[1]["payload_json"])
	}
	if outbox[0]["workspace_id"] != wsID || outbox[0]["project_id"] != prjID {
		t.Fatalf("outbox scope fields: %#v", outbox[0])
	}
}

func TestRecordTxChainSelection(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	wsID := mustID(t, id.PrefixWorkspace)
	prjID := mustID(t, id.PrefixProject)
	w := NewWriter()

	write := func(p RecordParams) {
		t.Helper()
		if err := s.Tx(ctx, func(tx *store.Tx) error {
			_, err := w.RecordTx(ctx, tx, p)
			return err
		}); err != nil {
			t.Fatalf("RecordTx: %v", err)
		}
	}
	pOrg := sampleParams(orgID)
	write(pOrg)
	pWS := sampleParams(orgID)
	pWS.WorkspaceID = wsID
	write(pWS)
	pPrj := sampleParams(orgID)
	pPrj.WorkspaceID = wsID
	pPrj.ProjectID = prjID
	write(pPrj)

	for chainID, wantLen := range map[string]int{
		"org:" + orgID:      1,
		"workspace:" + wsID: 1,
		"project:" + prjID:  1,
	} {
		if err := VerifyChain(ctx, s, chainID); err != nil {
			t.Fatalf("VerifyChain(%s): %v", chainID, err)
		}
		rows := requireRows(t, s, `SELECT chain_seq FROM audit_event WHERE chain_id = $c;`, map[string]any{"c": chainID})
		if len(rows) != wantLen {
			t.Fatalf("chain %s rows = %d, want %d", chainID, len(rows), wantLen)
		}
	}
}

func TestRecordTxValidationWritesNoPartialRows(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	w := NewWriter()

	if _, err := w.RecordTx(ctx, nil, sampleParams(orgID)); err == nil {
		t.Fatalf("RecordTx(nil tx): expected error")
	}

	err := s.Tx(ctx, func(tx *store.Tx) error {
		bad := sampleParams(orgID)
		bad.Action = " "
		if _, err := w.RecordTx(ctx, tx, bad); err == nil {
			t.Fatalf("missing action: expected error")
		} else if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
			t.Fatalf("missing action error = %v, want invalid_argument", err)
		}

		badOutbox := sampleParams(orgID)
		badOutbox.Outbox = &OutboxInput{EventType: "", EntityType: "project", EntityID: "x"}
		if _, err := w.RecordTx(ctx, tx, badOutbox); err == nil {
			t.Fatalf("invalid outbox: expected error")
		}

		badMeta := sampleParams(orgID)
		badMeta.Metadata = map[string]any{"bad": make(chan int)}
		if _, err := w.RecordTx(ctx, tx, badMeta); err == nil {
			t.Fatalf("unserializable metadata: expected error")
		}

		badPayload := sampleParams(orgID)
		badPayload.Outbox = &OutboxInput{
			EventType: "x", EntityType: "x", EntityID: "x",
			Payload: map[string]any{"bad": func() {}},
		}
		if _, err := w.RecordTx(ctx, tx, badPayload); err == nil {
			t.Fatalf("unserializable outbox payload: expected error")
		}
		// Return nil so the transaction commits; validation must have prevented
		// every partial write.
		return nil
	})
	if err != nil {
		t.Fatalf("validation tx: %v", err)
	}
	if rows := requireRows(t, s, `SELECT record::id(id) AS id FROM audit_event;`, nil); len(rows) != 0 {
		t.Fatalf("audit rows after invalid calls = %d, want 0", len(rows))
	}
	if rows := requireRows(t, s, `SELECT record::id(id) AS id FROM outbox_event;`, nil); len(rows) != 0 {
		t.Fatalf("outbox rows after invalid calls = %d, want 0", len(rows))
	}
	if rows := requireRows(t, s, `SELECT record::id(id) AS id FROM audit_event WHERE request_id = 'x';`, nil); len(rows) != 0 {
		t.Fatalf("unexpected audit rows: %#v", rows)
	}
}

func TestRecordTxRollsBackWithCallerTx(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	w := NewWriter()
	sentinel := errors.New("caller abort")
	err := s.Tx(ctx, func(tx *store.Tx) error {
		if _, err := w.RecordTx(ctx, tx, sampleParams(orgID)); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Tx error = %v, want sentinel", err)
	}
	if rows := requireRows(t, s, `SELECT record::id(id) AS id FROM audit_event;`, nil); len(rows) != 0 {
		t.Fatalf("audit rows persisted after caller rollback: %d", len(rows))
	}
	if rows := requireRows(t, s, `SELECT record::id(id) AS id FROM outbox_event;`, nil); len(rows) != 0 {
		t.Fatalf("outbox rows persisted after caller rollback: %d", len(rows))
	}
}

func TestVerifyChainDetectsTampering(t *testing.T) {
	type tamperCase struct {
		name      string
		apply     func(t *testing.T, s *store.Store, chainID string, results []RecordResult)
		wantParts []string
	}
	cases := []tamperCase{
		{
			name: "tampered hash",
			apply: func(t *testing.T, s *store.Store, chainID string, results []RecordResult) {
				t.Helper()
				if err := s.Exec(context.Background(),
					`UPDATE audit_event SET hash = $hash WHERE chain_id = $chain_id AND chain_seq = 2;`,
					map[string]any{"hash": strings.Repeat("f", 64), "chain_id": chainID}); err != nil {
					t.Fatalf("tamper hash: %v", err)
				}
			},
			wantParts: []string{"seq 2"},
		},
		{
			name: "tampered previous link",
			apply: func(t *testing.T, s *store.Store, chainID string, results []RecordResult) {
				t.Helper()
				if err := s.Exec(context.Background(),
					`UPDATE audit_event SET previous_hash = $hash WHERE chain_id = $chain_id AND chain_seq = 3;`,
					map[string]any{"hash": genesisHash, "chain_id": chainID}); err != nil {
					t.Fatalf("tamper previous_hash: %v", err)
				}
			},
			wantParts: []string{"seq 3", "previous_hash"},
		},
		{
			name: "sequence gap",
			apply: func(t *testing.T, s *store.Store, chainID string, results []RecordResult) {
				t.Helper()
				if err := s.Exec(context.Background(),
					`UPDATE audit_event SET chain_seq = 5 WHERE chain_id = $chain_id AND chain_seq = 3;`,
					map[string]any{"chain_id": chainID}); err != nil {
					t.Fatalf("make sequence gap: %v", err)
				}
			},
			wantParts: []string{"seq 5", "non-contiguous"},
		},
		{
			name: "tampered metadata",
			apply: func(t *testing.T, s *store.Store, chainID string, results []RecordResult) {
				t.Helper()
				if err := s.Exec(context.Background(),
					`UPDATE audit_event SET metadata_json = '{"a":"tampered"}' WHERE chain_id = $chain_id AND chain_seq = 1;`,
					map[string]any{"chain_id": chainID}); err != nil {
					t.Fatalf("tamper metadata: %v", err)
				}
			},
			wantParts: []string{"seq 1", "hash mismatch"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t, 2)
			ctx := testContext(t)
			orgID := mustID(t, id.PrefixOrganization)
			prjID := mustID(t, id.PrefixProject)
			chainID := "project:" + prjID
			w := NewWriter()
			results := make([]RecordResult, 0, 3)
			for i := 0; i < 3; i++ {
				p := sampleParams(orgID)
				p.ProjectID = prjID
				p.Action = fmt.Sprintf("project.step.%d", i+1)
				var res RecordResult
				if err := s.Tx(ctx, func(tx *store.Tx) error {
					var err error
					res, err = w.RecordTx(ctx, tx, p)
					return err
				}); err != nil {
					t.Fatalf("RecordTx %d: %v", i+1, err)
				}
				results = append(results, res)
			}
			if err := VerifyChain(ctx, s, chainID); err != nil {
				t.Fatalf("VerifyChain before tamper: %v", err)
			}
			tc.apply(t, s, chainID, results)
			err := VerifyChain(ctx, s, chainID)
			if err == nil {
				t.Fatalf("VerifyChain after tamper: expected error")
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("VerifyChain error %q missing %q", err.Error(), part)
				}
			}
			if tc.name == "tampered hash" && !strings.Contains(err.Error(), results[1].AuditEventID) {
				t.Fatalf("VerifyChain error %q does not name event %s", err.Error(), results[1].AuditEventID)
			}
			if tc.name == "tampered metadata" && !strings.Contains(err.Error(), results[0].AuditEventID) {
				t.Fatalf("VerifyChain error %q does not name event %s", err.Error(), results[0].AuditEventID)
			}
		})
	}
}

func TestMetadataCanonicalizationIndependentOfInsertionOrder(t *testing.T) {
	a := map[string]any{}
	a["z"] = "last"
	a["a"] = map[string]any{"y": 2, "x": 1}
	a["m"] = "mid"
	b := map[string]any{}
	b["m"] = "mid"
	b["a"] = map[string]any{"x": 1, "y": 2}
	b["z"] = "last"

	ca, err := canonicalMetadataJSON(a)
	if err != nil {
		t.Fatalf("canonical A: %v", err)
	}
	cb, err := canonicalMetadataJSON(b)
	if err != nil {
		t.Fatalf("canonical B: %v", err)
	}
	if string(ca) != string(cb) {
		t.Fatalf("canonical forms differ:\nA=%s\nB=%s", ca, cb)
	}
	want := `{"a":{"x":1,"y":2},"m":"mid","z":"last"}`
	if string(ca) != want {
		t.Fatalf("canonical = %s, want %s", ca, want)
	}
	if empty, err := canonicalMetadataJSON(nil); err != nil || string(empty) != "{}" {
		t.Fatalf("nil canonical = %s, %v; want {}", empty, err)
	}
	if empty, err := canonicalMetadataJSON(map[string]any{}); err != nil || string(empty) != "{}" {
		t.Fatalf("empty canonical = %s, %v; want {}", empty, err)
	}
	html, err := canonicalMetadataJSON(map[string]any{"html": "<a&b>"})
	if err != nil {
		t.Fatalf("canonical html: %v", err)
	}
	if string(html) != `{"html":"<a&b>"}` {
		t.Fatalf("canonical html = %s, want unescaped", html)
	}

	// Same logical event hashed in two fresh databases with different map
	// insertion order yields the same audit hash.
	first := newTestStore(t, 2)
	second := newTestStore(t, 2)
	ctx := testContext(t)
	orgID := mustID(t, id.PrefixOrganization)
	prjID := mustID(t, id.PrefixProject)
	chainID := "project:" + prjID
	w := NewWriter()

	recordHash := func(s *store.Store, metadata map[string]any) RecordResult {
		t.Helper()
		p := sampleParams(orgID)
		p.ProjectID = prjID
		p.Metadata = metadata
		var res RecordResult
		if err := s.Tx(ctx, func(tx *store.Tx) error {
			var err error
			res, err = w.RecordTx(ctx, tx, p)
			return err
		}); err != nil {
			t.Fatalf("RecordTx: %v", err)
		}
		if err := VerifyChain(ctx, s, chainID); err != nil {
			t.Fatalf("VerifyChain: %v", err)
		}
		return res
	}
	r1 := recordHash(first, a)
	r2 := recordHash(second, b)
	if r1.AuditHash != r2.AuditHash {
		t.Fatalf("hashes differ across insertion order: %s vs %s", r1.AuditHash, r2.AuditHash)
	}
	rows := requireRows(t, first, `SELECT metadata_json FROM audit_event WHERE chain_id = $c;`, map[string]any{"c": chainID})
	if len(rows) != 1 || rows[0]["metadata_json"] != string(ca) {
		t.Fatalf("stored metadata_json = %#v, want %s", rows, ca)
	}
}

func TestOutboxSequencesPerOrganization(t *testing.T) {
	s := newTestStore(t, 2)
	ctx := testContext(t)
	orgA := mustID(t, id.PrefixOrganization)
	orgB := mustID(t, id.PrefixOrganization)
	w := NewWriter()
	record := func(orgID, eventType string, payload map[string]any) RecordResult {
		t.Helper()
		p := sampleParams(orgID)
		p.Outbox = &OutboxInput{EventType: eventType, EntityType: "entity", EntityID: orgID, Payload: payload}
		var res RecordResult
		if err := s.Tx(ctx, func(tx *store.Tx) error {
			var err error
			res, err = w.RecordTx(ctx, tx, p)
			return err
		}); err != nil {
			t.Fatalf("RecordTx: %v", err)
		}
		return res
	}
	rA1 := record(orgA, "a.one", map[string]any{"n": 1})
	rB1 := record(orgB, "b.one", nil)
	rA2 := record(orgA, "a.two", map[string]any{"n": 2})
	rB2 := record(orgB, "b.two", map[string]any{"n": 2})
	if rA1.OutboxSequence != 1 || rA2.OutboxSequence != 2 || rB1.OutboxSequence != 1 || rB2.OutboxSequence != 2 {
		t.Fatalf("sequences A=(%d,%d) B=(%d,%d)", rA1.OutboxSequence, rA2.OutboxSequence, rB1.OutboxSequence, rB2.OutboxSequence)
	}
	for orgID, want := range map[string][]string{
		orgA: {`{"n":1}`, `{"n":2}`},
		orgB: {`{}`, `{"n":2}`},
	} {
		rows := requireRows(t, s,
			`SELECT sequence, payload_json FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
			map[string]any{"org": orgID})
		if len(rows) != len(want) {
			t.Fatalf("org %s outbox rows = %d, want %d", orgID, len(rows), len(want))
		}
		for i, row := range rows {
			seq, _ := intValue(row["sequence"])
			if seq != i+1 || row["payload_json"] != want[i] {
				t.Fatalf("org %s row %d = %#v", orgID, i, row)
			}
		}
	}
}

func TestConcurrentRecordTxRetriesWithoutChainOrOutboxCorruption(t *testing.T) {
	s := newTestStore(t, 8)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	orgID := mustID(t, id.PrefixOrganization)
	prjID := mustID(t, id.PrefixProject)
	chainID := "project:" + prjID
	w := NewWriter()

	const workers = 5
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			var lastErr error
			for attempt := 1; attempt <= 20; attempt++ {
				lastErr = s.Tx(ctx, func(tx *store.Tx) error {
					p := sampleParams(orgID)
					p.ProjectID = prjID
					p.Action = fmt.Sprintf("project.concurrent.%d", worker)
					p.Outbox = &OutboxInput{
						EventType:  "project.concurrent",
						EntityType: "project",
						EntityID:   prjID,
						Payload:    map[string]any{"worker": worker},
					}
					_, err := w.RecordTx(ctx, tx, p)
					return err
				})
				if lastErr == nil {
					return
				}
				if !store.IsConflict(lastErr) {
					errCh <- fmt.Errorf("worker %d non-conflict error: %w", worker, lastErr)
					return
				}
				delay := time.Duration(5+rand.IntN(20)) * time.Millisecond
				select {
				case <-ctx.Done():
					errCh <- fmt.Errorf("worker %d retry wait: %w (last: %v)", worker, ctx.Err(), lastErr)
					return
				case <-time.After(delay):
				}
			}
			errCh <- fmt.Errorf("worker %d exhausted retries: %w", worker, lastErr)
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	if err := VerifyChain(ctx, s, chainID); err != nil {
		t.Fatalf("VerifyChain after concurrent writes: %v", err)
	}
	auditRows := requireRows(t, s,
		`SELECT chain_seq FROM audit_event WHERE chain_id = $c ORDER BY chain_seq ASC;`,
		map[string]any{"c": chainID})
	if len(auditRows) != workers {
		t.Fatalf("audit rows = %d, want %d", len(auditRows), workers)
	}
	for i, row := range auditRows {
		if seq, _ := intValue(row["chain_seq"]); seq != i+1 {
			t.Fatalf("audit row %d seq = %v, want %d", i, row["chain_seq"], i+1)
		}
	}
	outboxRows := requireRows(t, s,
		`SELECT sequence FROM outbox_event WHERE org_id = $org ORDER BY sequence ASC;`,
		map[string]any{"org": orgID})
	if len(outboxRows) != workers {
		t.Fatalf("outbox rows = %d, want %d", len(outboxRows), workers)
	}
	for i, row := range outboxRows {
		if seq, _ := intValue(row["sequence"]); seq != i+1 {
			t.Fatalf("outbox row %d seq = %v, want %d", i, row["sequence"], i+1)
		}
	}
	// Audit actor/action must be one of the committed workers and metadata valid.
	actionRows := requireRows(t, s,
		`SELECT action FROM audit_event WHERE chain_id = $c;`,
		map[string]any{"c": chainID})
	actions := make(map[string]struct{}, len(actionRows))
	for _, row := range actionRows {
		actions[stringValue(row["action"])] = struct{}{}
	}
	if len(actions) != workers {
		t.Fatalf("distinct actions = %d, want %d: %#v", len(actions), workers, actions)
	}
}

func asTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case models.CustomDateTime:
		return x.Time, true
	case *models.CustomDateTime:
		if x != nil {
			return x.Time, true
		}
	}
	return time.Time{}, false
}
