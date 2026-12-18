package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/api"
	"github.com/ivangsm/corvo/internal/identity"
)

type sseFrame struct {
	ID      string
	Event   string
	Data    string
	Comment string
}

type sseReadResult struct {
	frame sseFrame
	err   error
}

type sseStream struct {
	resp      *http.Response
	cancel    context.CancelFunc
	transport *http.Transport
	frames    chan sseReadResult
	done      chan struct{}
	closeOnce sync.Once
}

func openSSEStream(t *testing.T, srv *httptest.Server, target, token string, headers map[string]string) *sseStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+target, nil)
	if err != nil {
		cancel()
		t.Fatalf("build SSE request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	transport := &http.Transport{DisableKeepAlives: true}
	client := &http.Client{Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		transport.CloseIdleConnections()
		cancel()
		t.Fatalf("open SSE stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		transport.CloseIdleConnections()
		cancel()
		t.Fatalf("SSE stream status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	s := &sseStream{
		resp:      resp,
		cancel:    cancel,
		transport: transport,
		frames:    make(chan sseReadResult, 64),
		done:      make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		defer close(s.frames)
		br := bufio.NewReader(resp.Body)
		for {
			frame, err := readSSEFrame(br)
			if err != nil {
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					select {
					case s.frames <- sseReadResult{err: err}:
					case <-ctx.Done():
					}
				}
				return
			}
			select {
			case s.frames <- sseReadResult{frame: frame}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return s
}

func (s *sseStream) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.resp.Body.Close()
		s.transport.CloseIdleConnections()
	})
	<-s.done
}

func (s *sseStream) next(t *testing.T, timeout time.Duration) sseFrame {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res, ok := <-s.frames:
		if !ok {
			t.Fatalf("SSE stream closed while waiting for a frame")
		}
		if res.err != nil {
			t.Fatalf("read SSE frame: %v", res.err)
		}
		return res.frame
	case <-timer.C:
		t.Fatalf("timed out after %s waiting for SSE frame", timeout)
		return sseFrame{}
	}
}

func (s *sseStream) expectComment(t *testing.T, want string, timeout time.Duration) {
	t.Helper()
	frame := s.next(t, timeout)
	if frame.Event != "" {
		t.Fatalf("SSE frame = %+v, want comment %q", frame, want)
	}
	if frame.Comment != want {
		t.Fatalf("SSE comment = %q, want %q", frame.Comment, want)
	}
}

func (s *sseStream) expectOutboxEvent(t *testing.T, timeout time.Duration) (sseFrame, outboxEventResponse) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timed out after %s waiting for outbox event", timeout)
		}
		frame := s.next(t, remaining)
		if frame.Comment != "" && frame.Event == "" {
			continue
		}
		if frame.Event != "outbox" {
			t.Fatalf("SSE event = %q data=%s, want outbox", frame.Event, frame.Data)
		}
		if strings.ContainsAny(frame.Data, "\r\n") {
			t.Fatalf("SSE outbox event data is not compact single-line JSON: %q", frame.Data)
		}
		var ev outboxEventResponse
		if err := json.Unmarshal([]byte(frame.Data), &ev); err != nil {
			t.Fatalf("decode SSE outbox event data: %v; data=%q", err, frame.Data)
		}
		if frame.ID != strconv.Itoa(ev.Sequence) {
			t.Fatalf("SSE id = %q, want sequence %d", frame.ID, ev.Sequence)
		}
		if !json.Valid([]byte(ev.PayloadJSON)) {
			t.Fatalf("outbox event payload_json is not valid JSON: %q", ev.PayloadJSON)
		}
		return frame, ev
	}
}

func (s *sseStream) expectClosed(t *testing.T, timeout time.Duration) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res, ok := <-s.frames:
		if !ok {
			return
		}
		if res.err != nil {
			return
		}
		t.Fatalf("unexpected SSE frame %+v while waiting for stream close", res.frame)
	case <-timer.C:
		t.Fatalf("timed out after %s waiting for SSE stream to close", timeout)
	}
}

func readSSEFrame(br *bufio.Reader) (sseFrame, error) {
	var frame sseFrame
	sawField := false
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return sseFrame{}, err
		}
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			if sawField {
				return frame, nil
			}
			continue
		}
		sawField = true
		if strings.HasPrefix(line, ":") {
			comment := strings.TrimSpace(strings.TrimPrefix(line, ":"))
			if frame.Comment == "" {
				frame.Comment = comment
			} else {
				frame.Comment += "\n" + comment
			}
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if found {
			value = strings.TrimPrefix(value, " ")
		}
		switch field {
		case "id":
			frame.ID = value
		case "event":
			frame.Event = value
		case "data":
			if frame.Data == "" {
				frame.Data = value
			} else {
				frame.Data += "\n" + value
			}
		}
	}
}

func streamOptions(poll, heartbeat time.Duration) func(*api.Options) {
	return func(opts *api.Options) {
		opts.OutboxStreamPollInterval = poll
		opts.OutboxStreamHeartbeatInterval = heartbeat
		if poll > 0 {
			opts.OutboxStreamAuthRevalidateInterval = poll
		}
	}
}

func assertStreamEventEnvelope(t *testing.T, frame sseFrame, ev outboxEventResponse, wantOrgID string) {
	t.Helper()
	if ev.ID == "" || ev.OrgID != wantOrgID || ev.EventType == "" || ev.EntityType == "" || ev.EntityID == "" || ev.CreatedAt == "" {
		t.Fatalf("outbox event has missing/invalid fields: frame=%+v event=%+v", frame, ev)
	}
	if !json.Valid([]byte(ev.PayloadJSON)) {
		t.Fatalf("outbox event payload_json is not valid JSON: %q", ev.PayloadJSON)
	}
}

func TestOutboxStreamHappyPathAndHeartbeat(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Alpha")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=0", fx.Token, nil)
	t.Cleanup(stream.close)

	if got := stream.resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	if got := stream.resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if got := stream.resp.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", got)
	}
	if got := stream.resp.Header.Get("Connection"); got != "" && got != "keep-alive" {
		t.Fatalf("Connection = %q, want keep-alive", got)
	}

	stream.expectComment(t, "connected", 2*time.Second)

	seen := map[int]bool{}
	eventTypes := map[string]bool{}
	for i := 0; i < 3; i++ {
		frame, ev := stream.expectOutboxEvent(t, 2*time.Second)
		if ev.Sequence != i+1 {
			t.Fatalf("initial stream sequence = %d at position %d, want %d", ev.Sequence, i, i+1)
		}
		if seen[ev.Sequence] {
			t.Fatalf("duplicate sequence %d", ev.Sequence)
		}
		seen[ev.Sequence] = true
		assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
		if ev.ID == "" || ev.Sequence != i+1 {
			t.Fatalf("event %d = %+v", i, ev)
		}
		if strings.Contains(frame.Data, fx.Token) {
			t.Fatalf("streamed event leaked bearer token: %s", frame.Data)
		}
		eventTypes[ev.EventType] = true
	}
	for _, want := range []string{"organization.bootstrap", "workspace.created", "project.created"} {
		if !eventTypes[want] {
			t.Fatalf("initial event types = %v, missing %s", eventTypes, want)
		}
	}

	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/memories", fx.Token, map[string]any{
		"key":       "stream/key",
		"content":   "stream content",
		"rationale": "stream fixture",
	}), http.StatusCreated)

	frame, ev := stream.expectOutboxEvent(t, 2*time.Second)
	if ev.Sequence != 4 || ev.EventType != "memory.stored" || ev.EntityType != "memory" {
		t.Fatalf("live event = %+v, want sequence 4 memory.stored", ev)
	}
	if ev.OrgID != fx.Org.ID || ev.WorkspaceID != fx.Workspace.ID || ev.ProjectID != fx.Project.ID {
		t.Fatalf("live event scope = org %q workspace %q project %q", ev.OrgID, ev.WorkspaceID, ev.ProjectID)
	}
	assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
	if seen[ev.Sequence] {
		t.Fatalf("duplicate sequence %d", ev.Sequence)
	}
	seen[ev.Sequence] = true
	if strings.Contains(frame.Data, fx.Token) {
		t.Fatalf("live streamed event leaked bearer token: %s", frame.Data)
	}
	if !strings.Contains(ev.PayloadJSON, `"key":"stream/key"`) {
		t.Fatalf("memory event payload_json = %q, want key", ev.PayloadJSON)
	}

	stream.expectComment(t, "heartbeat", 2*time.Second)
}

func TestOutboxStreamLargeCursorHeartbeatsOnly(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 40*time.Millisecond))
	fx := env.newProjectFixture("Stream Idle")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)
	stream.expectComment(t, "heartbeat", 2*time.Second)
	stream.expectComment(t, "heartbeat", 2*time.Second)
}

func TestOutboxStreamDurableResume(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Resume")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)
	base := "/v1/projects/" + fx.Project.ID

	createMemory := func(key string) {
		t.Helper()
		assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
			"key":       key,
			"content":   "resume content " + key,
			"rationale": "resume fixture",
		}), http.StatusCreated)
	}

	createMemory("resume/a") // sequence 4

	var all []int
	record := func(ev outboxEventResponse) {
		t.Helper()
		if len(all) > 0 && ev.Sequence <= all[len(all)-1] {
			t.Fatalf("non-increasing sequence %d after %d", ev.Sequence, all[len(all)-1])
		}
		if len(all) > 0 && ev.Sequence != all[len(all)-1]+1 {
			t.Fatalf("sequence gap: %d after %d", ev.Sequence, all[len(all)-1])
		}
		if len(all) == 0 && ev.Sequence != 1 {
			t.Fatalf("first sequence = %d, want 1", ev.Sequence)
		}
		all = append(all, ev.Sequence)
	}

	stream1 := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=0", fx.Token, nil)
	stream1.expectComment(t, "connected", 2*time.Second)
	for i := 0; i < 4; i++ {
		frame, ev := stream1.expectOutboxEvent(t, 2*time.Second)
		assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
		record(ev)
	}
	stream1.close()

	createMemory("resume/b") // sequence 5
	createMemory("resume/c") // sequence 6

	stream2 := openSSEStream(t, srv, "/v1/outbox/stream", fx.Token, map[string]string{"Last-Event-ID": "4"})
	stream2.expectComment(t, "connected", 2*time.Second)
	for i := 0; i < 2; i++ {
		frame, ev := stream2.expectOutboxEvent(t, 2*time.Second)
		assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
		if ev.Sequence <= 4 {
			t.Fatalf("Last-Event-ID resume redelivered sequence %d", ev.Sequence)
		}
		record(ev)
	}
	if all[len(all)-1] != 6 {
		t.Fatalf("resume via Last-Event-ID ended at %d, want 6", all[len(all)-1])
	}
	stream2.close()

	createMemory("resume/d") // sequence 7

	stream3 := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=6", fx.Token, nil)
	stream3.expectComment(t, "connected", 2*time.Second)
	frame, ev := stream3.expectOutboxEvent(t, 2*time.Second)
	assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
	if ev.Sequence != 7 {
		t.Fatalf("after_sequence resume first sequence = %d, want 7", ev.Sequence)
	}
	record(ev)
	stream3.expectComment(t, "heartbeat", 2*time.Second)
	stream3.close()

	createMemory("resume/e") // sequence 8

	stream4 := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=2", fx.Token, map[string]string{"Last-Event-ID": "7"})
	stream4.expectComment(t, "connected", 2*time.Second)
	frame, ev = stream4.expectOutboxEvent(t, 2*time.Second)
	assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
	if ev.Sequence != 8 {
		t.Fatalf("max(after_sequence=2, Last-Event-ID=7) first sequence = %d, want 8", ev.Sequence)
	}
	record(ev)
	stream4.close()

	createMemory("resume/f") // sequence 9

	stream5 := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=8", fx.Token, map[string]string{"Last-Event-ID": "5"})
	stream5.expectComment(t, "connected", 2*time.Second)
	frame, ev = stream5.expectOutboxEvent(t, 2*time.Second)
	assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
	if ev.Sequence != 9 {
		t.Fatalf("max(after_sequence=8, Last-Event-ID=5) first sequence = %d, want 9", ev.Sequence)
	}
	record(ev)
	stream5.close()

	if len(all) != 9 {
		t.Fatalf("durable resume delivered sequences %v, want 1..9 exactly once", all)
	}
}

func TestOutboxStreamProjectFilterAndOrgIsolation(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Filter A")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	rec := env.doWithToken(http.MethodPost, "/v1/projects", fx.Token, map[string]any{
		"workspace_id": fx.Workspace.ID,
		"name":         "Stream Filter A Second",
	})
	second := decodeBodyAt[identity.Project](t, rec, http.StatusCreated)

	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/memories", fx.Token, map[string]any{
		"key":       "filter/a1",
		"content":   "filter project A1",
		"rationale": "filter fixture",
	}), http.StatusCreated)
	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+second.ID+"/memories", fx.Token, map[string]any{
		"key":       "filter/b1",
		"content":   "filter project A second",
		"rationale": "filter fixture",
	}), http.StatusCreated)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=0&project_id="+fx.Project.ID, fx.Token, nil)
	stream.expectComment(t, "connected", 2*time.Second)

	projectEvents := map[int]bool{}
	for i := 0; i < 2; i++ {
		frame, ev := stream.expectOutboxEvent(t, 2*time.Second)
		assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
		if ev.ProjectID != fx.Project.ID {
			t.Fatalf("project-filtered stream emitted event from project %q: %+v", ev.ProjectID, ev)
		}
		projectEvents[ev.Sequence] = true
	}
	if !projectEvents[3] || !projectEvents[5] {
		t.Fatalf("project-filtered sequences = %v, want project created (3) and memory stored (5)", projectEvents)
	}

	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+second.ID+"/memories", fx.Token, map[string]any{
		"key":       "filter/b2",
		"content":   "filter project A second again",
		"rationale": "filter fixture",
	}), http.StatusCreated)
	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/memories", fx.Token, map[string]any{
		"key":       "filter/a2",
		"content":   "filter project A2",
		"rationale": "filter fixture",
	}), http.StatusCreated)

	frame, ev := stream.expectOutboxEvent(t, 2*time.Second)
	assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
	if ev.ProjectID != fx.Project.ID || ev.EventType != "memory.stored" {
		t.Fatalf("project-filtered live event = %+v, want project memory.stored", ev)
	}
	if ev.Sequence != 8 {
		t.Fatalf("project-filtered live sequence = %d, want 8 (other project event 7 must be skipped)", ev.Sequence)
	}
	stream.close()

	fxB := env.newProjectFixture("Stream Filter B")

	crossRec := env.doWithToken(http.MethodGet, "/v1/outbox/stream?project_id="+fx.Project.ID, fxB.Token, nil)
	assertError(t, crossRec, http.StatusNotFound, "not_found", "")
	if strings.Contains(crossRec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("cross-org project validation set SSE Content-Type: %q", crossRec.Header().Get("Content-Type"))
	}

	unknownOrgRec := env.doWithToken(http.MethodGet, "/v1/outbox/stream?org_id="+fx.Org.ID, fxB.Token, nil)
	assertError(t, unknownOrgRec, http.StatusBadRequest, "invalid_argument", "")

	// Create another org A event before opening the org B stream so an org
	// filter regression would surface it after org B's own events.
	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+fx.Project.ID+"/memories", fx.Token, map[string]any{
		"key":       "filter/a3",
		"content":   "filter project A3",
		"rationale": "filter fixture",
	}), http.StatusCreated)

	orgBList := decodeBodyAt[outboxListResponse](t, env.doWithToken(http.MethodGet, "/v1/outbox?after_sequence=0&limit=200", fxB.Token, nil), http.StatusOK)
	orgAIDs := map[string]bool{}
	orgAList := decodeBodyAt[outboxListResponse](t, env.doWithToken(http.MethodGet, "/v1/outbox?after_sequence=0&limit=200", fx.Token, nil), http.StatusOK)
	for _, item := range orgAList.Events {
		orgAIDs[item.ID] = true
	}

	streamB := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=0", fxB.Token, nil)
	streamB.expectComment(t, "connected", 2*time.Second)
	if len(orgBList.Events) != 3 {
		t.Fatalf("org B outbox events = %d, want 3", len(orgBList.Events))
	}
	for i, want := range orgBList.Events {
		frame, ev := streamB.expectOutboxEvent(t, 2*time.Second)
		assertStreamEventEnvelope(t, frame, ev, fxB.Org.ID)
		if ev.ID != want.ID || ev.Sequence != want.Sequence || ev.OrgID != fxB.Org.ID {
			t.Fatalf("org B stream event %d = %+v, want %+v", i, ev, want)
		}
		if orgAIDs[ev.ID] {
			t.Fatalf("org B stream leaked org A event %+v", ev)
		}
	}
	streamB.expectComment(t, "heartbeat", 2*time.Second)

	assertStatus(t, env.doWithToken(http.MethodPost, "/v1/projects/"+fxB.Project.ID+"/memories", fxB.Token, map[string]any{
		"key":       "filter/b-live",
		"content":   "org B live event",
		"rationale": "filter fixture",
	}), http.StatusCreated)
	frame, ev = streamB.expectOutboxEvent(t, 2*time.Second)
	assertStreamEventEnvelope(t, frame, ev, fxB.Org.ID)
	if ev.OrgID != fxB.Org.ID || ev.ProjectID != fxB.Project.ID || ev.EventType != "memory.stored" || ev.Sequence != 4 {
		t.Fatalf("org B live event = %+v", ev)
	}
	streamB.expectComment(t, "heartbeat", 2*time.Second)
	streamB.close()
}

func TestOutboxStreamAuthValidationAndFailClosed(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Stream Validation")

	t.Run("auth required returns JSON 401 before SSE", func(t *testing.T) {
		rec := env.do(http.MethodGet, "/v1/outbox/stream", nil, nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
		if strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("missing auth returned SSE Content-Type")
		}
		rec = env.doWithToken(http.MethodGet, "/v1/outbox/stream", "not-a-real-token", nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
		rec = env.do(http.MethodGet, "/v1/outbox/stream", map[string]string{"Authorization": "Basic abc"}, nil)
		assertError(t, rec, http.StatusUnauthorized, "unauthenticated", "")
	})

	t.Run("invalid query params return JSON 400 before SSE", func(t *testing.T) {
		cases := []string{
			"after_sequence=-1",
			"after_sequence=abc",
			"after_sequence=1.5",
			"after_sequence=",
			"after_sequence=+1",
			"after_sequence=9999999999999999999999999",
			"after_sequence=1&after_sequence=2",
			"project_id=a&project_id=b",
			"org_id=" + fx.Org.ID,
			"unknown=1",
		}
		for _, query := range cases {
			rec := env.doWithToken(http.MethodGet, "/v1/outbox/stream?"+query, fx.Token, nil)
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
			if strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
				t.Fatalf("query %q returned SSE Content-Type", query)
			}
		}

		req := httptest.NewRequest(http.MethodGet, "/v1/outbox/stream", nil)
		req.Header.Set("Authorization", "Bearer "+fx.Token)
		req.URL.RawQuery = "after_sequence=%zz"
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("invalid Last-Event-ID returns JSON 400 before SSE", func(t *testing.T) {
		for _, value := range []string{"abc", "-1", "1.5", " 4", "+1"} {
			rec := env.do(http.MethodGet, "/v1/outbox/stream", map[string]string{
				"Authorization": "Bearer " + fx.Token,
				"Last-Event-ID": value,
			}, nil)
			assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
		}
		req := httptest.NewRequest(http.MethodGet, "/v1/outbox/stream", nil)
		req.Header.Set("Authorization", "Bearer "+fx.Token)
		req.Header.Add("Last-Event-ID", "1")
		req.Header.Add("Last-Event-ID", "2")
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		assertError(t, rec, http.StatusBadRequest, "invalid_argument", "")
	})

	t.Run("invalid project returns JSON 404 before SSE", func(t *testing.T) {
		rec := env.doWithToken(http.MethodGet, "/v1/outbox/stream?project_id=prj_00000000000000000000000000000000", fx.Token, nil)
		assertError(t, rec, http.StatusNotFound, "not_found", "")
		if strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("invalid project returned SSE Content-Type")
		}
	})

	t.Run("nil store fails closed with JSON 503", func(t *testing.T) {
		nilEnv := newTestEnv(t, func(opts *api.Options) { opts.Store = nil })
		nilFx := nilEnv.newProjectFixture("Stream Nil Store")
		rec := nilEnv.doWithToken(http.MethodGet, "/v1/outbox/stream", nilFx.Token, nil)
		assertError(t, rec, http.StatusServiceUnavailable, "unavailable", "")
		if strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("nil store returned SSE Content-Type")
		}
	})
}

func TestOutboxStreamNonPositiveIntervalsUseDefaults(t *testing.T) {
	env := newTestEnv(t, streamOptions(-1*time.Millisecond, -1*time.Millisecond))
	fx := env.newProjectFixture("Stream Defaults")
	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)
}

func TestOutboxStreamCancellationExitsPromptlyWithoutLeak(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 40*time.Millisecond))
	fx := env.newProjectFixture("Stream Cancel")

	var exited atomic.Int32
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer exited.Add(1)
		env.handler.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(wrapped)
	t.Cleanup(srv.Close)
	baseline := runtime.NumGoroutine()

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", fx.Token, nil)
	stream.expectComment(t, "connected", 2*time.Second)
	stream.expectComment(t, "heartbeat", 2*time.Second)

	start := time.Now()
	stream.close()
	deadline := time.Now().Add(2 * time.Second)
	for exited.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if exited.Load() != 1 {
		t.Fatalf("handler exit count = %d after client cancel, want 1", exited.Load())
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("handler took %s to exit after cancel", elapsed)
	}

	deadline = time.Now().Add(2 * time.Second)
	var after int
	for {
		after = runtime.NumGoroutine()
		if after <= baseline+4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leak after stream cancel: baseline=%d after=%d", baseline, after)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOutboxStreamSurvivesServerWriteTimeout(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, time.Second))
	fx := env.newProjectFixture("Stream Timeout")
	base := "/v1/projects/" + fx.Project.ID

	srv := httptest.NewUnstartedServer(env.handler)
	srv.Config.WriteTimeout = 50 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=3", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)

	// Wait longer than the server's WriteTimeout before the next write.
	time.Sleep(150 * time.Millisecond)

	assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
		"key":       "timeout/key",
		"content":   "stream survives write timeout",
		"rationale": "timeout fixture",
	}), http.StatusCreated)

	frame, ev := stream.expectOutboxEvent(t, 2*time.Second)
	if ev.Sequence != 4 || ev.EventType != "memory.stored" || ev.ProjectID != fx.Project.ID {
		t.Fatalf("event after server WriteTimeout = %+v, want sequence 4 memory.stored", ev)
	}
	assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
}

func TestOutboxStreamQueryErrorEmitsErrorFrameAndStops(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Query Error")

	var exited atomic.Int32
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer exited.Add(1)
		env.handler.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(wrapped)
	t.Cleanup(srv.Close)

	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=999999", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)

	if err := env.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	var errorFrame sseFrame
	deadline := time.Now().Add(2 * time.Second)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timed out waiting for SSE error frame")
		}
		frame := stream.next(t, remaining)
		if frame.Comment != "" && frame.Event == "" {
			continue
		}
		errorFrame = frame
		break
	}
	const wantData = `{"error":{"code":"unavailable","message":"outbox stream interrupted","retryable":true}}`
	if errorFrame.Event != "error" || errorFrame.ID != "" || errorFrame.Data != wantData {
		t.Fatalf("SSE error frame = %+v, want event=error data=%s", errorFrame, wantData)
	}
	if strings.Contains(strings.ToLower(errorFrame.Data), "closed") || strings.Contains(strings.ToLower(errorFrame.Data), "select") {
		t.Fatalf("SSE error frame leaked store error: %s", errorFrame.Data)
	}
	stream.expectClosed(t, 2*time.Second)

	deadline = time.Now().Add(2 * time.Second)
	for exited.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if exited.Load() != 1 {
		t.Fatalf("handler exit count = %d after query error, want 1", exited.Load())
	}
}

func TestOutboxStreamBatchPaginationNoDuplicatesAcrossPolls(t *testing.T) {
	env := newTestEnv(t, streamOptions(10*time.Millisecond, 50*time.Millisecond))
	fx := env.newProjectFixture("Stream Batch")
	base := "/v1/projects/" + fx.Project.ID

	// Create more than one batch (100) of durable outbox events before opening
	// the stream so the initial poll must loop over multiple batches.
	const mutations = 105
	for i := 0; i < mutations; i++ {
		assertStatus(t, env.doWithToken(http.MethodPost, base+"/memories", fx.Token, map[string]any{
			"key":       fmt.Sprintf("batch/key-%03d", i),
			"content":   fmt.Sprintf("batch content %d", i),
			"rationale": "batch fixture",
		}), http.StatusCreated)
	}

	srv := httptest.NewServer(env.handler)
	t.Cleanup(srv.Close)
	stream := openSSEStream(t, srv, "/v1/outbox/stream?after_sequence=0", fx.Token, nil)
	t.Cleanup(stream.close)
	stream.expectComment(t, "connected", 2*time.Second)

	expectedSeq := 0
	total := 3 + mutations
	for i := 0; i < total; i++ {
		frame, ev := stream.expectOutboxEvent(t, 5*time.Second)
		expectedSeq++
		if ev.Sequence != expectedSeq {
			t.Fatalf("batched stream sequence = %d at position %d, want %d", ev.Sequence, i, expectedSeq)
		}
		assertStreamEventEnvelope(t, frame, ev, fx.Org.ID)
	}
	stream.expectComment(t, "heartbeat", 2*time.Second)
}
