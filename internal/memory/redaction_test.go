package memory

import (
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
)

func TestStoreRedactsSecretsBeforePersistence(t *testing.T) {
	s := newTestStore(t, 2)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter())
	ctx := testContext(t)

	in := baseStoreInput(f, "secret-key", "db_password=supersecret JWT eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.sigvalue", "sha256:secret")
	in.Rationale = "ws://user:rationalepass@db.internal:8000/rpc"
	in.Links = []LinkInput{{
		ToKind:   "file",
		ToRef:    "runbook",
		Relation: "supports",
		Evidence: "bootstrap_token=evidenceSecret",
	}}
	res, err := svc.Store(ctx, f.Actor, metaFor("redact_store"), in)
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	for _, secret := range []string{"supersecret", "eyJhbGciOiJIUzI1NiJ9", "rationalepass", "evidenceSecret"} {
		for _, text := range []string{res.Memory.Content, res.Revision.Content, res.Revision.Rationale} {
			if strings.Contains(text, secret) {
				t.Fatalf("returned memory leaked %q: %q", secret, text)
			}
		}
		if res.Revision.LinksJSON != nil && strings.Contains(*res.Revision.LinksJSON, secret) {
			t.Fatalf("returned links leaked %q: %s", secret, *res.Revision.LinksJSON)
		}
		for _, edge := range res.Links {
			if strings.Contains(edge.Evidence, secret) {
				t.Fatalf("returned edge evidence leaked %q: %q", secret, edge.Evidence)
			}
		}
	}
	if !strings.Contains(res.Memory.Content, "[REDACTED]") || !strings.Contains(res.Revision.Rationale, "[REDACTED]") {
		t.Fatalf("expected redaction markers: content=%q rationale=%q", res.Memory.Content, res.Revision.Rationale)
	}
	rows := requireRows(t, s,
		`SELECT content FROM memory_entry WHERE record::id(id) = $id;`, map[string]any{"id": res.Memory.ID})
	if len(rows) != 1 || strings.Contains(stringValue(rows[0]["content"]), "supersecret") {
		t.Fatalf("stored memory_entry leaked content: %#v", rows)
	}
	revRows := requireRows(t, s,
		`SELECT content, rationale, links_json FROM memory_revision WHERE record::id(id) = $id;`, map[string]any{"id": res.Revision.ID})
	if len(revRows) != 1 {
		t.Fatalf("memory_revision rows = %d, want 1", len(revRows))
	}
	for _, col := range []string{"content", "rationale", "links_json"} {
		text := stringValue(revRows[0][col])
		for _, secret := range []string{"supersecret", "eyJhbGciOiJIUzI1NiJ9", "rationalepass", "evidenceSecret"} {
			if strings.Contains(text, secret) {
				t.Fatalf("stored memory_revision.%s leaked %q: %s", col, secret, text)
			}
		}
	}
	if _, err := svc.History(ctx, f.Actor, f.OrgID, f.ProjectID, "secret-key"); err != nil {
		t.Fatalf("History after redaction: %v", err)
	}
}

func TestStoreSkipRedactionAndReportsRedaction(t *testing.T) {
	s := newTestStore(t, 2)
	f := seedTenant(t, s)
	svc := New(s, events.NewWriter())
	ctx := testContext(t)

	in := baseStoreInput(f, "doc-secret-example", "API_KEY_REQUIRED: \"true\"\npassword: hashedPassword\ncorvo_context", "sha256:doc")
	res, err := svc.Store(ctx, f.Actor, metaFor("redact_report"), in)
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	if !res.Redacted || !strings.Contains(res.Memory.Content, "[REDACTED]") || !strings.Contains(res.Memory.Content, "corvo_context") {
		t.Fatalf("default redaction = %+v content=%q", res.Redacted, res.Memory.Content)
	}

	agentActor := events.Actor{PrincipalID: f.PrincipalID, OrgID: f.OrgID, Kind: "agent", Role: "agent"}
	denied := baseStoreInput(f, "doc-denied", "plain", "sha256:denied")
	denied.SkipRedaction = true
	if _, err := svc.Store(ctx, agentActor, metaFor("redact_skip_agent"), denied); !apperr.IsCode(err, apperr.CodeForbidden) {
		t.Fatalf("agent skip_redaction error = %v, want forbidden", err)
	}

	raw := baseStoreInput(f, "doc-preserve", "API_KEY_REQUIRED: \"true\"\npassword: hashedPassword\ncorvo_context", "sha256:raw")
	raw.SkipRedaction = true
	resRaw, err := svc.Store(ctx, f.Actor, metaFor("redact_skip"), raw)
	if err != nil {
		t.Fatalf("Store skip redaction: %v", err)
	}
	if resRaw.Redacted || resRaw.Memory.Content != raw.Content {
		t.Fatalf("skip_redaction mutated content: redacted=%v content=%q", resRaw.Redacted, resRaw.Memory.Content)
	}
}
