package learning

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/id"
)

func TestCaptureRedactionDedupeAndList(t *testing.T) {
	f := newFixture(t)
	rawSummary := "summary with sk-summary12345 and <private>hidden summary</private>"
	rawContent := "Observed session:\n" +
		"<private>top secret plan\nsecond line</private>\n" +
		"key sk-proj-abc123XYZ\n" +
		"Authorization: Bearer eyJtokenvalue123\n" +
		"password=hunter2\n" +
		"api_key=apikeysecret99\n" +
		"aws AKIAIOSFODNN7EXAMPLE\n" +
		"token corvo_corvotoken1234567890abcdef1234567890"
	metadata := map[string]any{
		"api_key": "metaapikey123",
		"nested":  map[string]any{"token": "metatoken123", "safe": "plain value"},
		"list":    []any{"Bearer listbearer123", map[string]any{"password": "listpass123"}},
		"count":   3,
		"flag":    true,
	}
	secrets := []string{
		"top secret plan", "second line", "sk-proj-abc123XYZ", "eyJtokenvalue123",
		"hunter2", "apikeysecret99", "AKIAIOSFODNN7EXAMPLE", "corvo_corvotoken1234567890abcdef1234567890",
		"sk-summary12345", "hidden summary", "metaapikey123", "metatoken123",
		"listbearer123", "listpass123",
	}
	input := RecordCaptureInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
		Source:      "mcp",
		Kind:        "session.summary",
		Summary:     rawSummary,
		Content:     rawContent,
		Metadata:    metadata,
	}
	first, err := f.svc.RecordCapture(f.ctx, f.agent, metaFor("cap_first"), input)
	if err != nil {
		t.Fatalf("RecordCapture: %v", err)
	}
	if first.Deduplicated {
		t.Fatalf("first capture Deduplicated = true, want false")
	}
	if !first.Redacted {
		t.Fatalf("first capture Redacted = false, want true")
	}
	ev := first.Event
	if !id.Valid(id.PrefixCaptureEvent, ev.ID) {
		t.Fatalf("capture id %q is not a valid capture event id", ev.ID)
	}
	if ev.OrgID != f.orgID || ev.WorkspaceID == nil || *ev.WorkspaceID != f.wsID ||
		ev.ProjectID == nil || *ev.ProjectID != f.projectID {
		t.Fatalf("capture scope = %+v", ev)
	}
	if ev.Source != "mcp" || ev.Kind != "session.summary" || ev.Status != "recorded" || ev.CreatedBy != f.agent.PrincipalID {
		t.Fatalf("capture metadata = %+v", ev)
	}
	if len(ev.DedupeHash) != 64 {
		t.Fatalf("dedupe_hash length = %d, want 64", len(ev.DedupeHash))
	}
	requireTimestamp(t, ev.CreatedAt, "capture.created_at")
	for _, secret := range secrets {
		if strings.Contains(ev.Summary, secret) || strings.Contains(ev.Content, secret) {
			t.Fatalf("capture returned raw secret %q: summary=%q content=%q", secret, ev.Summary, ev.Content)
		}
		if ev.MetadataJSON != nil && strings.Contains(*ev.MetadataJSON, secret) {
			t.Fatalf("capture metadata leaked secret %q: %s", secret, *ev.MetadataJSON)
		}
	}
	if !strings.Contains(ev.Summary, "[REDACTED]") || !strings.Contains(ev.Content, "[REDACTED]") {
		t.Fatalf("capture content not redacted: summary=%q content=%q", ev.Summary, ev.Content)
	}
	if !strings.Contains(ev.Content, "Authorization: Bearer [REDACTED]") {
		t.Fatalf("bearer pattern not preserved context: %q", ev.Content)
	}
	if ev.MetadataJSON == nil {
		t.Fatalf("capture metadata_json is nil, want redacted JSON")
	}
	var decodedMeta map[string]any
	if err := json.Unmarshal([]byte(*ev.MetadataJSON), &decodedMeta); err != nil {
		t.Fatalf("metadata_json is not valid JSON: %v (%s)", err, *ev.MetadataJSON)
	}
	if decodedMeta["api_key"] != "[REDACTED]" || decodedMeta["count"] != float64(3) || decodedMeta["flag"] != true {
		t.Fatalf("metadata redaction mismatch: %#v", decodedMeta)
	}
	nested := decodedMeta["nested"].(map[string]any)
	if nested["token"] != "[REDACTED]" || nested["safe"] != "plain value" {
		t.Fatalf("nested metadata mismatch: %#v", nested)
	}
	if !strings.Contains(*ev.MetadataJSON, "plain value") {
		t.Fatalf("safe metadata value lost: %s", *ev.MetadataJSON)
	}

	stored := requireRows(t, f.s,
		`SELECT content, summary, metadata_json, status, dedupe_hash, workspace_id, project_id, created_by
			FROM capture_event WHERE record::id(id) = $id LIMIT 1;`, map[string]any{"id": ev.ID})
	if len(stored) != 1 || stored[0]["content"] != ev.Content || stored[0]["summary"] != ev.Summary ||
		stored[0]["metadata_json"] != *ev.MetadataJSON || stored[0]["status"] != "recorded" ||
		stored[0]["dedupe_hash"] != ev.DedupeHash || stored[0]["created_by"] != f.agent.PrincipalID {
		t.Fatalf("stored capture row mismatch: %#v", stored)
	}
	for _, secret := range secrets {
		if strings.Contains(stringValue(stored[0]["content"]), secret) ||
			strings.Contains(stringValue(stored[0]["summary"]), secret) ||
			strings.Contains(stringValue(stored[0]["metadata_json"]), secret) {
			t.Fatalf("stored capture row leaked secret %q", secret)
		}
	}

	auditRows := requireRows(t, f.s,
		`SELECT action, resource_type, resource_id, metadata_json FROM audit_event WHERE action = 'capture.record';`, nil)
	if len(auditRows) != 1 || auditRows[0]["resource_id"] != ev.ID || auditRows[0]["resource_type"] != "capture_event" {
		t.Fatalf("audit rows = %#v", auditRows)
	}
	outboxRows := requireRows(t, f.s,
		`SELECT event_type, entity_type, entity_id, payload_json FROM outbox_event WHERE event_type = 'capture.recorded';`, nil)
	if len(outboxRows) != 1 || outboxRows[0]["entity_id"] != ev.ID || outboxRows[0]["entity_type"] != "capture_event" {
		t.Fatalf("outbox rows = %#v", outboxRows)
	}
	assertAuditAndOutboxClean(t, f.s, secrets)
	if err := events.VerifyChain(f.ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain project chain: %v", err)
	}

	// Same input inside the rolling 24h window returns the existing event with
	// no new mutation, audit row, or outbox row.
	replay, err := f.svc.RecordCapture(f.ctx, f.agent, metaFor("cap_replay"), input)
	if err != nil {
		t.Fatalf("RecordCapture replay: %v", err)
	}
	if !replay.Deduplicated || !replay.Redacted || replay.Event.ID != ev.ID || replay.Event.Content != ev.Content {
		t.Fatalf("replay result = %+v, want deduplicated existing event", replay)
	}
	if n := countRows(t, f.s, "capture_event", "org_id = $org_id AND project_id = $project_id", map[string]any{"org_id": f.orgID, "project_id": f.projectID}); n != 1 {
		t.Fatalf("capture_event rows after replay = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "", nil); n != 1 {
		t.Fatalf("audit_event rows after replay = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "", nil); n != 1 {
		t.Fatalf("outbox_event rows after replay = %d, want 1", n)
	}

	// Replaying already-redacted text is still deduplicated but reports
	// Redacted=false because redaction changed nothing in this call.
	cleanReplay, err := f.svc.RecordCapture(f.ctx, f.agent, metaFor("cap_clean_replay"), RecordCaptureInput{
		OrgID:       f.orgID,
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
		Source:      "mcp",
		Kind:        "session.summary",
		Summary:     ev.Summary,
		Content:     ev.Content,
		Metadata:    map[string]any{"plain": "ok"},
	})
	if err != nil {
		t.Fatalf("RecordCapture clean replay: %v", err)
	}
	if !cleanReplay.Deduplicated || cleanReplay.Redacted || cleanReplay.Event.ID != ev.ID {
		t.Fatalf("clean replay result = %+v", cleanReplay)
	}

	// Different content or source creates a new event.
	diffContent, err := f.svc.RecordCapture(f.ctx, f.agent, metaFor("cap_diff_content"), RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "mcp", Kind: "session.summary", Summary: rawSummary, Content: rawContent + "\nextra",
	})
	if err != nil || diffContent.Deduplicated || diffContent.Event.ID == ev.ID {
		t.Fatalf("different content result = (%+v, %v)", diffContent, err)
	}
	diffSource, err := f.svc.RecordCapture(f.ctx, f.agent, metaFor("cap_diff_source"), RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "cli", Kind: "session.summary", Summary: rawSummary, Content: rawContent,
	})
	if err != nil || diffSource.Deduplicated || diffSource.Event.ID == ev.ID || diffSource.Event.ID == diffContent.Event.ID {
		t.Fatalf("different source result = (%+v, %v)", diffSource, err)
	}
	otherProject, err := f.svc.RecordCapture(f.ctx, f.agent, metaFor("cap_other_project"), RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.otherProjectID,
		Source: "mcp", Kind: "session.summary", Summary: rawSummary, Content: rawContent,
	})
	if err != nil || otherProject.Deduplicated || otherProject.Event.ID == ev.ID {
		t.Fatalf("different project result = (%+v, %v)", otherProject, err)
	}
	otherTenant, err := f.svc.RecordCapture(f.ctx, f.otherActor, metaFor("cap_other_org"), RecordCaptureInput{
		OrgID: f.otherOrgID, WorkspaceID: f.otherWSID, ProjectID: f.otherProj,
		Source: "mcp", Kind: "session.summary", Summary: rawSummary, Content: rawContent,
	})
	if err != nil || otherTenant.Deduplicated || otherTenant.Event.ID == ev.ID {
		t.Fatalf("other tenant capture result = (%+v, %v)", otherTenant, err)
	}
	if err := events.VerifyChain(f.ctx, f.s, "project:"+f.otherProj); err != nil {
		t.Fatalf("VerifyChain other tenant chain: %v", err)
	}
	if n := countRows(t, f.s, "capture_event", "", nil); n != 5 {
		t.Fatalf("capture_event total = %d, want 5", n)
	}

	// Project listing is scoped, sorted, and excludes other projects/tenants.
	listed, err := f.svc.ListCaptureEvents(f.ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListCaptureEvents project: %v", err)
	}
	if len(listed) != 3 {
		t.Fatalf("project capture events = %d, want 3", len(listed))
	}
	seen := map[string]bool{}
	for i, item := range listed {
		if item.ProjectID == nil || *item.ProjectID != f.projectID {
			t.Fatalf("listed event %s has wrong project: %+v", item.ID, item)
		}
		seen[item.ID] = true
		if i > 0 {
			prev := listed[i-1]
			if prev.CreatedAt > item.CreatedAt || (prev.CreatedAt == item.CreatedAt && prev.ID > item.ID) {
				t.Fatalf("capture list not sorted: %s then %s", prev.CreatedAt, item.CreatedAt)
			}
		}
	}
	for _, expected := range []string{ev.ID, diffContent.Event.ID, diffSource.Event.ID} {
		if !seen[expected] {
			t.Fatalf("project list missing event %s", expected)
		}
	}

	// Empty project list returns a non-nil empty slice.
	empty, err := f.svc.ListCaptureEvents(f.ctx, f.human, f.orgID, f.ws2ProjectID)
	if err != nil {
		t.Fatalf("ListCaptureEvents empty project: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty project list = %#v, want non-nil empty", empty)
	}

	// Blank projectID lists all capture events in the organization.
	orgList, err := f.svc.ListCaptureEvents(f.ctx, f.human, f.orgID, "")
	if err != nil {
		t.Fatalf("ListCaptureEvents org: %v", err)
	}
	if len(orgList) != 4 {
		t.Fatalf("org capture events = %d, want 4", len(orgList))
	}
	for _, item := range orgList {
		if item.OrgID != f.orgID {
			t.Fatalf("org list leaked event from %s", item.OrgID)
		}
	}
	otherList, err := f.svc.ListCaptureEvents(f.ctx, f.otherActor, f.otherOrgID, "")
	if err != nil || len(otherList) != 1 || otherList[0].ID != otherTenant.Event.ID {
		t.Fatalf("other org list = (%#v, %v)", otherList, err)
	}
	_, err = f.svc.ListCaptureEvents(f.ctx, f.otherActor, f.orgID, f.projectID)
	requireAppCode(t, err, apperr.CodeForbidden)
	_, err = f.svc.ListCaptureEvents(f.ctx, f.otherActor, f.otherOrgID, f.projectID)
	requireAppCode(t, err, apperr.CodeNotFound)
}

func TestCaptureWindowStatusValidationAndRollback(t *testing.T) {
	f := newFixture(t)

	// An event with the same dedupe hash created 25h ago is outside the rolling
	// 24h window and does not suppress a new capture.
	oldHash := computeCaptureDedupeHash(f.orgID, f.projectID, "hook", "old.event", "old summary", "old content")
	oldID := mustID(t, id.PrefixCaptureEvent)
	requireExec(t, f.s,
		`CREATE capture_event SET id = $id, org_id = $org_id, workspace_id = NONE, project_id = $project_id,
			source = 'hook', kind = 'old.event', summary = 'old summary', content = 'old content',
			dedupe_hash = $hash, status = 'recorded', created_by = $created_by,
			created_at = time::now() - 25h;`,
		map[string]any{
			"id": oldID, "org_id": f.orgID, "project_id": f.projectID,
			"hash": oldHash, "created_by": f.human.PrincipalID,
		})
	oldReplay, err := f.svc.RecordCapture(f.ctx, f.human, metaFor("old_event"), RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "hook", Kind: "old.event", Summary: "old summary", Content: "old content",
	})
	if err != nil {
		t.Fatalf("RecordCapture outside window: %v", err)
	}
	if oldReplay.Deduplicated || oldReplay.Event.ID == oldID {
		t.Fatalf("outside-window capture was deduplicated: %+v", oldReplay)
	}
	if n := countRows(t, f.s, "capture_event", "org_id = $org_id AND kind = 'old.event'", map[string]any{"org_id": f.orgID}); n != 2 {
		t.Fatalf("old.event rows = %d, want 2", n)
	}

	// Discarded events do not participate in dedupe.
	discarded, err := f.svc.RecordCapture(f.ctx, f.human, metaFor("discard_first"), RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "manual", Kind: "discard.event", Summary: "discard summary", Content: "discard content",
	})
	if err != nil {
		t.Fatalf("RecordCapture discard first: %v", err)
	}
	requireExec(t, f.s, `UPDATE capture_event SET status = 'discarded' WHERE record::id(id) = $id;`,
		map[string]any{"id": discarded.Event.ID})
	afterDiscard, err := f.svc.RecordCapture(f.ctx, f.human, metaFor("discard_second"), RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "manual", Kind: "discard.event", Summary: "discard summary", Content: "discard content",
	})
	if err != nil {
		t.Fatalf("RecordCapture discard second: %v", err)
	}
	if afterDiscard.Deduplicated || afterDiscard.Event.ID == discarded.Event.ID {
		t.Fatalf("discarded event suppressed new capture: %+v", afterDiscard)
	}
	if n := countRows(t, f.s, "capture_event", "kind = 'discard.event'", nil); n != 2 {
		t.Fatalf("discard.event rows = %d, want 2", n)
	}

	// Org-level capture leaves optional pointers nil and dedupes with NONE
	// project scope.
	orgInput := RecordCaptureInput{
		OrgID: f.orgID, Source: "manual", Kind: "org.note", Summary: "org summary", Content: "org content",
	}
	orgCapture, err := f.svc.RecordCapture(f.ctx, f.human, metaFor("org_capture"), orgInput)
	if err != nil {
		t.Fatalf("RecordCapture org-level: %v", err)
	}
	if orgCapture.Event.WorkspaceID != nil || orgCapture.Event.ProjectID != nil || orgCapture.Event.MetadataJSON != nil {
		t.Fatalf("org-level capture optional fields = %+v", orgCapture.Event)
	}
	orgReplay, err := f.svc.RecordCapture(f.ctx, f.human, metaFor("org_capture_replay"), orgInput)
	if err != nil || !orgReplay.Deduplicated || orgReplay.Event.ID != orgCapture.Event.ID {
		t.Fatalf("org-level replay = (%+v, %v), want deduplicated existing", orgReplay, err)
	}

	base := RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "manual", Kind: "validation.event", Summary: "valid summary", Content: "valid content",
	}
	cases := []struct {
		name  string
		actor events.Actor
		meta  events.Meta
		in    RecordCaptureInput
		code  apperr.Code
	}{
		{name: "blank org", actor: f.human, meta: metaFor("v_org"), in: func() RecordCaptureInput { in := base; in.OrgID = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "wrong org actor", actor: f.otherActor, meta: metaFor("v_actor"), in: base, code: apperr.CodeForbidden},
		{name: "blank source", actor: f.human, meta: metaFor("v_source"), in: func() RecordCaptureInput { in := base; in.Source = " "; return in }(), code: apperr.CodeInvalidArgument},
		{name: "invalid source", actor: f.human, meta: metaFor("v_source2"), in: func() RecordCaptureInput { in := base; in.Source = "firehose"; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank kind", actor: f.human, meta: metaFor("v_kind"), in: func() RecordCaptureInput { in := base; in.Kind = ""; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank summary", actor: f.human, meta: metaFor("v_summary"), in: func() RecordCaptureInput { in := base; in.Summary = " "; return in }(), code: apperr.CodeInvalidArgument},
		{name: "blank content", actor: f.human, meta: metaFor("v_content"), in: func() RecordCaptureInput { in := base; in.Content = "\n\t"; return in }(), code: apperr.CodeInvalidArgument},
		{name: "long content", actor: f.human, meta: metaFor("v_long"), in: func() RecordCaptureInput {
			in := base
			in.Content = strings.Repeat("x", maxContentLength+1)
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "invalid metadata", actor: f.human, meta: metaFor("v_meta"), in: func() RecordCaptureInput {
			in := base
			in.Metadata = map[string]any{"bad": make(chan int)}
			return in
		}(), code: apperr.CodeInvalidArgument},
		{name: "cross-org project", actor: f.human, meta: metaFor("v_proj"), in: func() RecordCaptureInput { in := base; in.ProjectID = f.otherProj; return in }(), code: apperr.CodeNotFound},
		{name: "cross-org workspace", actor: f.human, meta: metaFor("v_ws"), in: func() RecordCaptureInput { in := base; in.WorkspaceID = f.otherWSID; return in }(), code: apperr.CodeNotFound},
		{name: "workspace project mismatch", actor: f.human, meta: metaFor("v_mismatch"), in: func() RecordCaptureInput {
			in := base
			in.WorkspaceID = f.ws2ID
			return in
		}(), code: apperr.CodeNotFound},
		{name: "rollback on audit validation failure", actor: f.human, meta: events.Meta{}, in: func() RecordCaptureInput {
			in := base
			in.Kind = "rollback.event"
			return in
		}(), code: apperr.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeCapture := countRows(t, f.s, "capture_event", "", nil)
			beforeAudit := countRows(t, f.s, "audit_event", "", nil)
			beforeOutbox := countRows(t, f.s, "outbox_event", "", nil)
			_, err := f.svc.RecordCapture(f.ctx, tc.actor, tc.meta, tc.in)
			requireAppCode(t, err, tc.code)
			if got := countRows(t, f.s, "capture_event", "", nil); got != beforeCapture {
				t.Fatalf("capture_event rows = %d, want unchanged %d", got, beforeCapture)
			}
			if got := countRows(t, f.s, "audit_event", "", nil); got != beforeAudit {
				t.Fatalf("audit_event rows = %d, want unchanged %d", got, beforeAudit)
			}
			if got := countRows(t, f.s, "outbox_event", "", nil); got != beforeOutbox {
				t.Fatalf("outbox_event rows = %d, want unchanged %d", got, beforeOutbox)
			}
		})
	}
	if n := countRows(t, f.s, "capture_event", "kind = 'rollback.event'", nil); n != 0 {
		t.Fatalf("failed transaction left capture row: %d", n)
	}
}

func TestCaptureConcurrentDedupeRace(t *testing.T) {
	f := newFixture(t)
	input := RecordCaptureInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID,
		Source: "automatic", Kind: "concurrent.event",
		Summary: "same summary", Content: "same content",
	}
	const callers = 8
	start := make(chan struct{})
	results := make([]RecordCaptureResult, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = f.svc.RecordCapture(
				f.ctx,
				f.agent,
				events.Meta{RequestID: fmt.Sprintf("req_conc_%d", idx), TraceID: "trace_conc"},
				input,
			)
		}(i)
	}
	close(start)
	wg.Wait()
	winners := 0
	winnerID := ""
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent RecordCapture[%d]: %v", i, err)
		}
		if results[i].Event.ID == "" {
			t.Fatalf("concurrent RecordCapture[%d] returned empty id", i)
		}
		if winnerID == "" {
			winnerID = results[i].Event.ID
		} else if results[i].Event.ID != winnerID {
			t.Fatalf("concurrent captures returned different ids: %s vs %s", winnerID, results[i].Event.ID)
		}
		if !results[i].Deduplicated {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("dedupe winners = %d, want 1", winners)
	}
	if n := countRows(t, f.s, "capture_event", "kind = 'concurrent.event'", nil); n != 1 {
		t.Fatalf("capture_event rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "audit_event", "action = 'capture.record'", nil); n != 1 {
		t.Fatalf("audit rows = %d, want 1", n)
	}
	if n := countRows(t, f.s, "outbox_event", "event_type = 'capture.recorded'", nil); n != 1 {
		t.Fatalf("outbox rows = %d, want 1", n)
	}
	if err := events.VerifyChain(f.ctx, f.s, "project:"+f.projectID); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestRecordCaptureRejectsMalformedKind(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	for _, kind := range []string{"Finding", "two words", "bad/slash", "-leading"} {
		_, err := f.svc.RecordCapture(ctx, f.human, metaFor("capkind"), RecordCaptureInput{
			OrgID: f.orgID, ProjectID: f.projectID, Source: "manual", Kind: kind,
			Summary: "s", Content: "c",
		})
		if !apperr.IsCode(err, apperr.CodeInvalidArgument) {
			t.Fatalf("kind %q error = %v, want invalid_argument", kind, err)
		}
	}
}
