package projectassistants

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanttest"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

// Append synthetic durable source events through the real host-owned writer.
// These fixtures never start a runtime or contact a provider.
func paViewServerEvents(t *testing.T, f *paServerFixture, key pa.BotKey, fence pa.Fence, count int) int64 {
	t.Helper()
	started := time.Now()
	defer func() { t.Logf("fixture durable events count=%d elapsed=%s", count, time.Since(started)) }()
	db := f.s.Store.ProjectAssistantDatabase()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var seq int64
	var start int64
	if err = tx.QueryRow(`SELECT coalesce(max(seq),0) FROM project_assistant_events`).Scan(&start); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("source-%s-%d-%d", key.BotID, start, i)
		r, err := tx.Exec(`INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES(?,?,?,?)`, key.MachineID, key.BotID, id, []byte("null"))
		if err != nil {
			t.Fatal(err)
		}
		seq, err = r.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		e := pa.Event{Version: pa.ContractVersion, ID: id, Seq: seq, Fence: fence, Kind: pa.SourceUpdated, At: time.Now().UTC(), Source: &pa.SourceStatus{MachineID: key.MachineID, State: pa.SourceOnline, Fresh: true, Readable: true, Writable: true, Access: pa.Interactive}}
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(`UPDATE project_assistant_events SET data=? WHERE seq=?`, raw, seq); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return seq
}

func paViewServerRead(t *testing.T, f *paServerFixture, mode pa.ReadViewMode, epoch, cursor string, after int64, size int, token string) contract.ProjectAssistantReadViewResponse {
	t.Helper()
	g := f.get(t, f.local)
	started := time.Now()
	w := f.request(t, "GET", paViewURL(f.key, g.Conversation.ID, mode, epoch, cursor, after, size), token, nil)
	t.Logf("source request mode=%s page_size=%d after_seq=%d status=%d elapsed=%s", mode, size, after, w.Code, time.Since(started))
	paAssertHTTPContract(t, w, 200, "ProjectAssistantReadViewResponse")
	var out contract.ProjectAssistantReadViewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProjectAssistantViewServerRealReaderFrontierAndLifecycle(t *testing.T) {
	started := time.Now()
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	g := f.get(t, f.local)
	t.Logf("fixture server/enable/create/get elapsed=%s", time.Since(started))
	fence := pa.Fence{Key: f.key, Project: pa.ProjectScope{MachineID: g.Bot.Project.MachineID, ProjectID: g.Bot.Project.ProjectID, CanonicalID: g.Bot.Project.CanonicalID, Kind: pa.ProjectKind(g.Bot.Project.Kind)}, ConversationID: g.Conversation.ID}
	last := paViewServerEvents(t, f, f.key, fence, 600)
	other := f.create()
	other.Command.Key.BotID = "other-bot"
	other.Command.IdempotencyKey = "create-other"
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, other))
	// Durable message sequence belongs to the conversation, not the source log.
	started = time.Now()
	messages := make([]pa.Message, 650)
	for i := range messages {
		messages[i] = pa.Message{ID: fmt.Sprintf("message-%d", i+1), Fence: fence, Seq: int64(i + 1), Kind: pa.AssistantMessage, Text: "synthetic visible fact", At: time.Now().UTC()}
	}
	raw, _ := json.Marshal(messages)
	t.Logf("fixture message build/marshal rows=%d bytes=%d elapsed=%s", len(messages), len(raw), time.Since(started))
	started = time.Now()
	if _, err := f.s.Store.ProjectAssistantDatabase().Exec(`UPDATE project_assistant_bots SET data=json_set(data,'$.Messages',json(?),'$.Conversation.last_message_seq',?) WHERE machine=? AND bot=?`, string(raw), len(messages), f.key.MachineID, f.key.BotID); err != nil {
		t.Fatal(err)
	}
	if err := projectassistanttest.MoveInlineCollections(context.Background(), f.s.Store.ProjectAssistantDatabase(), f.key.MachineID, f.key.BotID); err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture message write elapsed=%s", time.Since(started))
	snapshot := paViewServerRead(t, f, pa.ReadViewSnapshot, "", "", 0, 100, f.readonly)
	if snapshot.Head.EventFrontier != last+1 || snapshot.Snapshot == nil || len(snapshot.Items) != 100 || snapshot.Items[0].Message.Seq != 650 || !snapshot.HasMore {
		t.Fatalf("source frontier/message confused: %+v", snapshot)
	}
	historyPage := paViewServerRead(t, f, pa.ReadViewHistory, snapshot.SourceEpoch, snapshot.NextCursor, 0, 100, f.readonly)
	if len(historyPage.Items) != 100 || historyPage.Items[0].Message.Seq != int64(len(messages)-100) || historyPage.NextSeq != 0 {
		t.Fatal("older history lost its position or advanced event cursor")
	}
	events := paViewServerRead(t, f, pa.ReadViewEvents, snapshot.SourceEpoch, "", snapshot.Head.EventFrontier, 256, f.readonly)
	if len(events.Items) != 0 || events.NextSeq != snapshot.Head.EventFrontier {
		t.Fatal("snapshot replayed initial 600 events")
	}
	newSeq := paViewServerEvents(t, f, f.key, fence, 1)
	events = paViewServerRead(t, f, pa.ReadViewEvents, snapshot.SourceEpoch, "", snapshot.Head.EventFrontier, 256, f.readonly)
	if len(events.Items) != 1 || events.NextSeq != newSeq || events.Items[0].Event.Seq != newSeq {
		t.Fatal("new source event lost after snapshot frontier")
	}
	for _, test := range []struct {
		epoch string
		after int64
	}{{"old-incarnation", 0}, {snapshot.SourceEpoch, newSeq + 1}} {
		w := f.request(t, "GET", paViewURL(f.key, g.Conversation.ID, pa.ReadViewEvents, test.epoch, "", test.after, 256), f.readonly, nil)
		paAssertHTTPFailure(t, w, 410, pa.CursorExpired)
	}
	paServerOK(t, f.request(t, "POST", "/v1/settings/project-assistants", f.local, `{"enabled":false}`))
	history := paViewServerRead(t, f, pa.ReadViewSnapshot, "", "", 0, 100, f.readonly)
	if history.Source.Access != contract.ProjectAssistantAccessHistoryOnly || history.Source.Writable || f.providerCalls.Load() != 0 {
		t.Fatal("disabled history started provider or gained write access")
	}
	if err := f.s.StopProjectAssistants(context.Background()); err != nil {
		t.Fatal(err)
	}
	paAssertHTTPFailure(t, f.request(t, "GET", paViewURL(f.key, g.Conversation.ID, pa.ReadViewSnapshot, "", "", 0, 100), f.readonly, nil), 403, pa.Disabled)
}

func paViewServerBridge(t *testing.T, f *paServerFixture, sender string, fields contract.ProjectAssistantReadViewRequest) cloudops.Answer {
	return paViewServerBridgeContext(context.Background(), t, f, sender, fields)
}

func paViewServerBridgeContext(ctx context.Context, t *testing.T, f *paServerFixture, sender string, fields contract.ProjectAssistantReadViewRequest) cloudops.Answer {
	t.Helper()
	b, _ := json.Marshal(fields)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	body["type"] = "project-assistants.view"
	body["session"] = cloudops.MachineReplySession
	body["request"] = strings.Repeat("<", 128)
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	bridge := cloudops.Bridge{MachineID: f.identity.MachineID, Router: f.cloudRouter(), AllowCommands: func() bool { return false }}
	started := time.Now()
	answer := bridge.Handle(ctx, cloudops.Command{Channel: "ctl/" + f.identity.MachineID, Class: cloudops.ClassCtl, Sender: sender, Sequence: 1, Plaintext: raw})
	t.Logf("Cloud Bridge request mode=%s page_size=%d after_seq=%d status=%d elapsed=%s", fields.Mode, fields.PageSize, fields.AfterSeq, answer.Status, time.Since(started))
	return answer
}

func TestProjectAssistantViewServerLongHistoryFitsExistingCloudReadDeadline(t *testing.T) {
	paViewServerHistory(t, 9001, 600, "synthetic visible fact", false)
}

func TestProjectAssistantViewServerRichHistory(t *testing.T) {
	paViewServerHistory(t, 200, 1, strings.Repeat("Bot <code> & 台灣\n", 400), false)
}

func TestProjectAssistantViewServerBoundEventReplay(t *testing.T) {
	paViewServerHistory(t, 9001, 100, "synthetic visible fact", true)
}

func paViewServerHistory(t *testing.T, messageCount, eventCount int, messageText string, replayBoundEvents bool) {
	t.Helper()
	started := time.Now()
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	g := f.get(t, f.local)
	fence := pa.Fence{Key: f.key, Project: paDomainProjectScope(g.Bot.Project), ConversationID: g.Conversation.ID}
	t.Logf("fixture server/enable/create/get elapsed=%s", time.Since(started))
	eventFence := fence
	if replayBoundEvents {
		eventFence.BindingID, eventFence.Generation = "fixture-binding", 1
		binding, err := json.Marshal(pa.ExecutionBinding{Fence: eventFence})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.Store.ProjectAssistantDatabase().Exec(`UPDATE project_assistant_bots
 SET data=json_set(data,'$.Bindings',json_object(?,json(?)),'$.Conversation.binding_id',?,'$.Conversation.generation',?) WHERE machine=? AND bot=?`,
			eventFence.BindingID, string(binding), eventFence.BindingID, eventFence.Generation, f.key.MachineID, f.key.BotID); err != nil {
			t.Fatal(err)
		}
		if err := projectassistanttest.MoveInlineCollections(context.Background(), f.s.Store.ProjectAssistantDatabase(), f.key.MachineID, f.key.BotID); err != nil {
			t.Fatal(err)
		}
	}
	paViewServerEvents(t, f, f.key, eventFence, eventCount)
	other := f.create()
	other.Command.Key.BotID, other.Command.IdempotencyKey = "other-bot", "create-other"
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, other))
	started = time.Now()
	messages := make([]pa.Message, messageCount)
	messageAt := time.Unix(1700000000, 0).UTC()
	for i := range messages {
		messages[i] = pa.Message{ID: fmt.Sprintf("message-%d", i+1), Fence: fence, Seq: int64(i + 1), Kind: pa.AssistantMessage, Text: messageText, At: messageAt}
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture message build/marshal rows=%d bytes=%d elapsed=%s", len(messages), len(raw), time.Since(started))
	started = time.Now()
	if _, err = f.s.Store.ProjectAssistantDatabase().Exec(`UPDATE project_assistant_bots SET data=json_set(data,'$.Messages',json(?),'$.Conversation.last_message_seq',?) WHERE machine=? AND bot=?`, string(raw), len(messages), f.key.MachineID, f.key.BotID); err != nil {
		t.Fatal(err)
	}
	if err := projectassistanttest.MoveInlineCollections(context.Background(), f.s.Store.ProjectAssistantDatabase(), f.key.MachineID, f.key.BotID); err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture message write elapsed=%s", time.Since(started))
	f.pin(t, "reader", domaincloud.ScopeReadOnly, false)
	// This is the existing Cloud reader wait budget (READ_TIMEOUT_MS=60000),
	// not a raised timeout or a latency target invented for this feature.
	read := func(q contract.ProjectAssistantReadViewRequest) cloudops.Answer {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return paViewServerBridgeContext(ctx, t, f, "reader", q)
	}
	q := contract.ProjectAssistantReadViewRequest{Key: pahttp.WireBotKey(f.key), ConversationID: g.Conversation.ID, Mode: contract.ProjectAssistantReadViewModeSnapshot, PageSize: 100}
	a := read(q)
	if !a.OK() {
		t.Fatalf("%d-message source did not answer within the existing Cloud read wait: status=%d %s", messageCount, a.Status, a.Payload)
	}
	var envelope struct {
		Body contract.ProjectAssistantReadViewResponse `json:"body"`
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Body.Head.EventFrontier != int64(eventCount+2) || !envelope.Body.HasMore || len(a.Payload) > cloudops.ReadPlaintextBytesLimit {
		t.Fatal("long history lost bounded latest facts or the machine frontier")
	}
	snapshot := envelope.Body
	assertPage := func(page contract.ProjectAssistantReadViewResponse, firstSeq int64) {
		t.Helper()
		if len(page.Items) != int(q.PageSize) {
			t.Fatalf("got %d items, want %d", len(page.Items), q.PageSize)
		}
		for i, row := range page.Items {
			if row.Message == nil || row.Message.Seq != firstSeq-int64(i) || row.Message.Text != messageText {
				t.Fatalf("message %d lost content or position", i)
			}
		}
	}
	assertPage(snapshot, int64(messageCount))
	q.Mode, q.SourceEpoch, q.Cursor = contract.ProjectAssistantReadViewModeHistory, snapshot.SourceEpoch, snapshot.NextCursor
	a = read(q)
	if !a.OK() {
		t.Fatalf("%d-message history exceeded the existing per-request Cloud wait: %d %s", messageCount, a.Status, a.Payload)
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	assertPage(envelope.Body, int64(messageCount)-q.PageSize)
	if envelope.Body.HasMore != (int64(messageCount) > 2*q.PageSize) || envelope.Body.NextSeq != 0 {
		t.Fatal("long older page lost its position or advanced the event cursor")
	}
	q.Mode, q.Cursor, q.AfterSeq, q.PageSize = contract.ProjectAssistantReadViewModeEvents, "", snapshot.Head.EventFrontier, 256
	a = read(q)
	if !a.OK() {
		t.Fatalf("long-history event resume exceeded the existing Cloud wait: %d %s", a.Status, a.Payload)
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Body.Items) != 0 || envelope.Body.NextSeq != snapshot.Head.EventFrontier {
		t.Fatal("long history replayed initial source events")
	}
	if replayBoundEvents {
		q.AfterSeq = 1
		a = read(q)
		if !a.OK() || json.Unmarshal(a.Payload, &envelope) != nil || len(envelope.Body.Items) != eventCount || envelope.Body.NextSeq != snapshot.Head.EventFrontier-1 || envelope.Body.HasMore {
			t.Fatalf("bound event replay: status=%d items=%d cursor=%d", a.Status, len(envelope.Body.Items), envelope.Body.NextSeq)
		}
		for i, row := range envelope.Body.Items {
			e := row.Event
			if e == nil || e.Seq != int64(i+2) || e.Fence.BindingID != eventFence.BindingID || e.Fence.Generation != eventFence.Generation {
				t.Fatalf("event changed at position %d", i)
			}
		}
	}
}

func TestProjectAssistantViewCloudBridgeRouterServerRealStore(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	g := f.get(t, f.local)
	f.pin(t, "reader", domaincloud.ScopeReadOnly, false)
	q := contract.ProjectAssistantReadViewRequest{Key: pahttp.WireBotKey(f.key), ConversationID: g.Conversation.ID, Mode: contract.ProjectAssistantReadViewModeSnapshot, PageSize: 100}
	a := paViewServerBridge(t, f, "reader", q)
	if !a.OK() || a.Mutating || a.Session != cloudops.MachineReplySession || len(a.Payload) > cloudops.ReadPlaintextBytesLimit {
		t.Fatalf("real Cloud read failed: %+v %s", a, a.Payload)
	}
	var envelope struct {
		Body contract.ProjectAssistantReadViewResponse `json:"body"`
	}
	if err := json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Body.Head.Key != q.Key || envelope.Body.SourceEpoch == "" || envelope.Body.Snapshot == nil {
		t.Fatal("real store response lost through Cloud")
	}
	q.Mode = contract.ProjectAssistantReadViewModeEvents
	q.SourceEpoch = envelope.Body.SourceEpoch
	q.PageSize = 256
	q.AfterSeq = envelope.Body.Head.EventFrontier + 1
	a = paViewServerBridge(t, f, "reader", q)
	if a.OK() || !strings.Contains(string(a.Payload), `"code":"`+string(pa.CursorExpired)+`"`) {
		t.Fatalf("typed source cursor failure lost: %s", a.Payload)
	}
	q.Mode = contract.ProjectAssistantReadViewModeSnapshot
	q.SourceEpoch = ""
	q.AfterSeq = 0
	q.PageSize = 100
	a = paViewServerBridge(t, f, "missing-reader", q)
	if a.OK() || strings.Contains(string(a.Payload), `"snapshot"`) {
		t.Fatal("unpaired Cloud reader received content")
	}
	if f.providerCalls.Load() != 0 || f.s.projectAssistants.host.Usage().Processes != 0 {
		t.Fatal("read allocated provider/runtime")
	}
}

func TestProjectAssistantCloudReadRecordsReachedStages(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	got := f.get(t, f.local)
	f.pin(t, "reader", domaincloud.ScopeReadOnly, false)
	const traceID = "bot-view-b0700001-0000-4000-8000-000000000001"
	fields, err := json.Marshal(map[string]any{
		"type": "project-assistants.view", "session": cloudops.MachineReplySession, "request": traceID,
		"key": pahttp.WireBotKey(f.key), "conversation_id": got.Conversation.ID, "mode": "snapshot", "page_size": 20,
		"source_epoch": "", "cursor": "", "after_seq": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	bridge := cloudops.Bridge{MachineID: f.identity.MachineID,
		Router:        f.cloudRouter(),
		AllowCommands: func() bool { return false }}
	var row struct {
		TraceID     string           `json:"trace_id"`
		Sequence    uint64           `json:"sequence"`
		Status      int              `json:"status"`
		Publication string           `json:"publication"`
		Stages      map[string]int64 `json:"stages_ms"`
	}
	fake := cloudtransport.NewFake(4)
	service := cloudtransport.Service{MachineID: f.identity.MachineID, Bridge: bridge, Transport: fake,
		Log: func(format string, args ...any) {
			line, found := strings.CutPrefix(fmt.Sprintf(format, args...), "cloud: bot_view ")
			if found {
				if strings.Contains(line, got.Conversation.ID) || strings.Contains(line, f.key.BotID) {
					t.Fatal("read record contains request content")
				}
				if err := json.Unmarshal([]byte(line), &row); err != nil {
					t.Fatal(err)
				}
			}
		}}
	now := time.Now()
	request := cloudtransport.Inbound{Channel: "ctl/" + f.identity.MachineID, Class: "ctl", Sender: "reader",
		Plaintext: fields, Sequence: 104, FrameStarted: now.Add(-time.Millisecond), ReceivedAt: now}
	answer := service.Answer(context.Background(), request)
	if !answer.OK() || !strings.Contains(string(answer.Payload), "read:"+traceID) ||
		row.TraceID != traceID || row.Sequence != request.Sequence || row.Status != 200 || row.Publication != "publish_accepted" {
		t.Fatalf("request and observed answer disagree: %d, %+v", answer.Status, row)
	}
	for _, stage := range []string{"source_open", "source_queue", "bridge", "view", "view_authority",
		"sqlite_acquire", "sqlite_read", "sqlite_metadata",
		"sqlite_chat_head", "sqlite_background_tasks", "sqlite_turn_counts", "sqlite_trace_count",
		"sqlite_pending_turns", "sqlite_last_turn", "sqlite_timeline", "sqlite_reactions", "sqlite_commit",
		"view_revalidate", "response_encode", "publication_authority", "response_publish"} {
		if elapsed, ok := row.Stages[stage]; !ok || elapsed < 0 {
			t.Errorf("missing stage %q: %+v", stage, row.Stages)
		}
	}
	if _, ok := row.Stages["native_context"]; ok {
		t.Error("recorded an optional lookup without an active turn")
	}
	row.Stages = nil
	request.Sequence++
	if reason := service.Busy(context.Background(), request, 1); reason != "" {
		t.Fatal(reason)
	}
	if row.TraceID != traceID || row.Sequence != request.Sequence || row.Status != 429 || row.Publication != "busy_reply_accepted" {
		t.Fatalf("busy reply lost its correlation: %+v", row)
	}
	if _, ok := row.Stages["sqlite_read"]; ok {
		t.Error("read the store to return a busy refusal")
	}
}

func TestActiveProjectAssistantViewAnswersWhileTheWriterIsHeld(t *testing.T) {
	f := newPAServerFixture(t, true)
	provider := &observationProvider{finish: make(chan struct{}), start: make(chan struct{}), started: make(chan struct{})}
	close(provider.start)
	defer close(provider.finish)
	f.s.projectAssistants.provider = func() (app.Provider, error) { return provider, nil }
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	paServerOK(t, f.send(t, f.local, "read the conversation while this turn runs"))
	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("synthetic provider did not reach its running turn")
	}

	snapshot := paViewServerRead(t, f, pa.ReadViewSnapshot, "", "", 0, 20, f.local)
	if snapshot.Head.Conversation.ActiveTurnID == "" || len(snapshot.Items) == 0 {
		t.Fatal("fixture must contain a visible message and a running turn")
	}
	db := f.s.Store.ProjectAssistantDatabase()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE project_assistant_schema SET version=version WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	waitCount := db.Stats().WaitCount

	for _, mode := range []pa.ReadViewMode{pa.ReadViewSnapshot, pa.ReadViewEvents} {
		t.Run(string(mode), func(t *testing.T) {
			epoch, after := snapshot.SourceEpoch, snapshot.Head.EventFrontier
			if mode == pa.ReadViewSnapshot {
				epoch, after = "", 0
			}
			path := paViewURL(f.key, snapshot.Head.Conversation.ID, mode, epoch, "", after, 20) + "&defer_trace_count=true"
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
			r.Host = "127.0.0.1"
			r.Header.Set("Authorization", "Bearer "+f.local)
			w := httptest.NewRecorder()
			started := time.Now()
			f.h.ServeHTTP(w, r)
			t.Logf("running chat while writer is held: %v (HTTP %d)", time.Since(started), w.Code)
			paAssertHTTPContract(t, w, http.StatusOK, "ProjectAssistantReadViewResponse")
			var got contract.ProjectAssistantReadViewResponse
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Head.Conversation.ActiveTurnID != snapshot.Head.Conversation.ActiveTurnID ||
				(mode == pa.ReadViewSnapshot && len(got.Items) != len(snapshot.Items)) {
				t.Fatal("running chat lost its message or active turn")
			}
		})
	}
	if got := db.Stats().WaitCount; got != waitCount {
		t.Errorf("running chat queued for the writer: %d wait(s)", got-waitCount)
	}
}

func TestProjectAssistantViewServerRecoversFromInterruptedReads(t *testing.T) {
	for _, stage := range []string{"source query deadline", "publication cancelled"} {
		t.Run(stage, func(t *testing.T) {
			f := newPAServerFixture(t, true)
			f.enable(t)
			paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
			g := f.get(t, f.local)
			path := paViewURL(f.key, g.Conversation.ID, pa.ReadViewSnapshot, "", "", 0, 100)
			pool := f.s.Store.ProjectAssistantReader()
			var ctx context.Context
			var cancel context.CancelFunc
			var loans []*sql.Conn
			wasWaiting := pool.Stats().WaitCount
			t.Cleanup(func() {
				for _, c := range loans {
					_ = c.Close()
				}
			})
			var field string
			if stage == "source query deadline" {
				for range pool.Stats().MaxOpenConnections {
					c, err := pool.Conn(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					loans = append(loans, c)
				}
				ctx, cancel = context.WithTimeout(t.Context(), 500*time.Millisecond)
				field = "view_source_deadline"
			} else {
				ctx, cancel = context.WithCancel(t.Context())
				f.s.projectAssistants.beforeViewPublish = cancel
				field = "view_publication_cancelled"
			}
			defer cancel()

			r := httptest.NewRequestWithContext(ctx, "GET", path, nil)
			r.Host = "127.0.0.1"
			r.Header.Set("Authorization", "Bearer "+f.readonly)
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, r)
			if stage == "source query deadline" && pool.Stats().WaitCount <= wasWaiting {
				t.Fatal("the read did not reach the occupied query pool")
			}
			if got := paAssertHTTPFailure(t, w, http.StatusServiceUnavailable, pa.Offline).Field; got != field {
				t.Fatalf("read failure field = %q, want %q", got, field)
			}
			for _, c := range loans {
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
			}
			loans = nil
			f.s.projectAssistants.beforeViewPublish = nil
			paServerOK(t, f.request(t, "GET", path, f.readonly, nil))
			if f.providerCalls.Load() != 0 {
				t.Fatal("read recovery initialized provider")
			}
		})
	}
}

// assertViewReaderIdle verifies that the readView handler has already released
// its SQL read transaction before beforeViewPublish runs. Because the shared
// query-only pool is also used by Host startup background scans on busy CI
// runners, a transient non-zero InUse from another goroutine clears quickly,
// whereas a transaction held on the handler's own goroutine can never clear
// before beforeViewPublish returns.
func assertViewReaderIdle(t *testing.T, pool *sql.DB, msg string) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for pool.Stats().InUse != 0 {
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestProjectAssistantViewServerDiscardsPackedBytesAfterAuthorityChanges(t *testing.T) {
	for _, change := range []string{"revoked", "downgraded", "expired", "reader", "account", "machine", "disabled", "shutdown"} {
		t.Run(change, func(t *testing.T) {
			f := newPAServerFixture(t, true)
			f.enable(t)
			paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
			g := f.get(t, f.local)
			pin := f.pin(t, "viewer", domaincloud.ScopeOperate, false)
			called := 0
			f.s.projectAssistants.beforeViewPublish = func() {
				called++
				assertViewReaderIdle(t, f.s.Store.ProjectAssistantReader(), "SQL read transaction survived into response publication")
				pinned := adaptercloud.NewPinnedStore(filepath.Join(f.s.cfg.Dir, cloudkeys.DirName))
				switch change {
				case "revoked":
					if _, err := pinned.Revoke("viewer", time.Now()); err != nil {
						t.Fatal(err)
					}
				case "downgraded", "expired", "reader":
					if change == "downgraded" {
						pin.Scope = domaincloud.ScopeReadOnly
					}
					if change == "expired" {
						pin.ExpiresAt = time.Now().Unix() - 1
					}
					if change == "reader" {
						pin.Invited = true
					}
					if err := pinned.Pin(f.identity.AccountID, pin); err != nil {
						t.Fatal(err)
					}
				case "account", "machine":
					i := f.identity
					if change == "account" {
						i.AccountID = "changed-account"
					} else {
						i.MachineID = "changed-machine"
					}
					if err := adaptercloud.NewIdentityStore(filepath.Join(f.s.cfg.Dir, cloudkeys.DirName)).Save(i); err != nil {
						t.Fatal(err)
					}
				case "disabled":
					if err := f.s.projectAssistants.host.Disable(context.Background()); err != nil {
						t.Fatal(err)
					}
				case "shutdown":
					if err := f.s.StopProjectAssistants(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
			}
			q := contract.ProjectAssistantReadViewRequest{Key: pahttp.WireBotKey(f.key), ConversationID: g.Conversation.ID, Mode: contract.ProjectAssistantReadViewModeSnapshot, PageSize: 100}
			a := paViewServerBridge(t, f, "viewer", q)
			if called != 1 || a.OK() || strings.Contains(string(a.Payload), `"snapshot"`) || strings.Contains(string(a.Payload), "Synthetic fixture") {
				t.Fatalf("packed result escaped %s barrier: %s", change, a.Payload)
			}
			if f.providerCalls.Load() != 0 {
				t.Fatal("authority barrier initialized provider")
			}
		})
	}
}

func TestProjectAssistantViewServerCloudOversizedStoredItemKeepsHonestPrefix(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	g := f.get(t, f.local)
	fence := pa.Fence{Key: f.key, Project: paDomainProjectScope(g.Bot.Project), ConversationID: g.Conversation.ID}
	now := time.Now().UTC()
	messages := []pa.Message{
		{ID: "user", Fence: fence, Seq: 1, TurnID: "turn", Kind: pa.UserMessage, Text: "synthetic input", At: now},
		{ID: "latest", Fence: fence, Seq: 2, TurnID: "turn", Kind: pa.AssistantMessage, Text: "complete newest fact", At: now},
	}
	turns := map[string]pa.Turn{"turn": {ID: "turn", Fence: fence, MessageID: "user", State: pa.TurnSucceeded,
		Instructions: pa.InstructionSnapshot{Revision: 1, Text: "synthetic"}, MemoryRevision: 1, IdempotencyKey: "synthetic-turn"}}
	// The durable WorkLink TaskID has no string byte bound. The source must
	// refuse this complete oversized fact instead of skipping or slicing it.
	work := map[string]pa.WorkLink{"work": {ID: "work", Fence: fence, TurnID: "turn", TaskID: strings.Repeat("x", cloudops.ReadPlaintextBytesLimit), State: pa.WorkCompleted}}
	rawMessages, _ := json.Marshal(messages)
	rawTurns, _ := json.Marshal(turns)
	rawWork, _ := json.Marshal(work)
	_, err := f.s.Store.ProjectAssistantDatabase().Exec(`UPDATE project_assistant_bots SET data=json_set(data,'$.Messages',json(?),'$.Conversation.last_message_seq',2,'$.Turns',json(?),'$.WorkLinks',json(?)) WHERE machine=? AND bot=?`, string(rawMessages), string(rawTurns), string(rawWork), f.key.MachineID, f.key.BotID)
	if err != nil {
		t.Fatal(err)
	}
	if err := projectassistanttest.MoveInlineCollections(context.Background(), f.s.Store.ProjectAssistantDatabase(), f.key.MachineID, f.key.BotID); err != nil {
		t.Fatal(err)
	}
	f.pin(t, "reader", domaincloud.ScopeReadOnly, false)
	q := contract.ProjectAssistantReadViewRequest{Key: pahttp.WireBotKey(f.key), ConversationID: g.Conversation.ID, Mode: contract.ProjectAssistantReadViewModeSnapshot, PageSize: 100}
	a := paViewServerBridge(t, f, "reader", q)
	if !a.OK() || len(a.Payload) > cloudops.ReadPlaintextBytesLimit {
		t.Fatalf("legal prefix did not cross real Cloud path: %d %s", a.Status, a.Payload)
	}
	var envelope struct {
		Body contract.ProjectAssistantReadViewResponse `json:"body"`
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	page := envelope.Body
	if len(page.Items) != 1 || page.Items[0].ID != "latest" || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("lost honest prefix before oversized stored row: %+v", page)
	}
	q.Mode = contract.ProjectAssistantReadViewModeHistory
	q.SourceEpoch, q.Cursor = page.SourceEpoch, page.NextCursor
	a = paViewServerBridge(t, f, "reader", q)
	if a.OK() || a.Status != 429 || !strings.Contains(string(a.Payload), `"code":"`+string(pa.CapacityFull)+`"`) || strings.Contains(string(a.Payload), `"items"`) {
		t.Fatalf("oversized first item was skipped/truncated or typed failure lost: %s", a.Payload)
	}
	if f.providerCalls.Load() != 0 {
		t.Fatal("bounded history initialized provider")
	}
}

func TestProjectAssistantViewServerRetainsOldGenerationFactsAndUnknownBarrier(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	g := f.get(t, f.local)
	old := pa.Fence{Key: f.key, Project: paDomainProjectScope(g.Bot.Project), ConversationID: g.Conversation.ID, BindingID: "old-binding", Generation: 1}
	current := old
	current.BindingID, current.Generation = "current-binding", 2
	now := time.Now().UTC()
	messages := []pa.Message{
		{ID: "old-user", Fence: old, Seq: 1, TurnID: "old-turn", Kind: pa.UserMessage, Text: "old input", At: now},
		{ID: "current-user", Fence: current, Seq: 2, TurnID: "current-turn", Kind: pa.UserMessage, Text: "current input", At: now},
	}
	turns := map[string]pa.Turn{
		"old-turn":     {ID: "old-turn", Fence: old, MessageID: "old-user", State: pa.TurnUnknown, Instructions: pa.InstructionSnapshot{Revision: 1}, MemoryRevision: 1, IdempotencyKey: "old"},
		"current-turn": {ID: "current-turn", Fence: current, MessageID: "current-user", State: pa.TurnSucceeded, Instructions: pa.InstructionSnapshot{Revision: 1}, MemoryRevision: 1, IdempotencyKey: "current"},
	}
	bindings := map[string]pa.ExecutionBinding{
		old.BindingID:     {Fence: old, Agent: pa.Codex, NativeSessionID: "synthetic-native-old", MemoryRevision: 1, InstructionRevision: 1, Revoked: true},
		current.BindingID: {Fence: current, Agent: pa.Codex, NativeSessionID: "synthetic-native-current", MemoryRevision: 1, InstructionRevision: 1},
	}
	work := pa.WorkLink{ID: "old-work", Fence: old, TurnID: "old-turn", TaskID: "synthetic-task", State: pa.WorkCompleted}
	rawMessages, _ := json.Marshal(messages)
	rawTurns, _ := json.Marshal(turns)
	rawBindings, _ := json.Marshal(bindings)
	rawWork, _ := json.Marshal(map[string]pa.WorkLink{work.ID: work})
	db := f.s.Store.ProjectAssistantDatabase()
	_, err := db.Exec(`UPDATE project_assistant_bots SET data=json_set(data,'$.Messages',json(?),'$.Conversation.last_message_seq',2,'$.Conversation.binding_id',?,'$.Conversation.generation',2,'$.Turns',json(?),'$.Bindings',json(?),'$.WorkLinks',json(?)) WHERE machine=? AND bot=?`, string(rawMessages), current.BindingID, string(rawTurns), string(rawBindings), string(rawWork), f.key.MachineID, f.key.BotID)
	if err != nil {
		t.Fatal(err)
	}
	if err := projectassistanttest.MoveInlineCollections(context.Background(), db, f.key.MachineID, f.key.BotID); err != nil {
		t.Fatal(err)
	}
	f.pin(t, "reader", domaincloud.ScopeReadOnly, false)
	q := contract.ProjectAssistantReadViewRequest{Key: pahttp.WireBotKey(f.key), ConversationID: g.Conversation.ID, Mode: contract.ProjectAssistantReadViewModeSnapshot, PageSize: 1}
	a := paViewServerBridge(t, f, "reader", q)
	if !a.OK() || strings.Contains(string(a.Payload), "synthetic-native") {
		t.Fatalf("read lost history or exposed native session: %s", a.Payload)
	}
	var envelope struct {
		Body contract.ProjectAssistantReadViewResponse `json:"body"`
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	snapshot := envelope.Body
	if snapshot.Head.UnknownTurnCount != 1 || snapshot.Head.CurrentFence.Generation != 2 || snapshot.Snapshot == nil || len(snapshot.Snapshot.PendingTurns) != 0 || !snapshot.HasMore {
		t.Fatal("old unknown barrier disappeared or became current execution")
	}
	q.Mode, q.SourceEpoch, q.Cursor, q.PageSize = contract.ProjectAssistantReadViewModeHistory, snapshot.SourceEpoch, snapshot.NextCursor, 100
	a = paViewServerBridge(t, f, "reader", q)
	if !a.OK() {
		t.Fatalf("old-generation history refused: %s", a.Payload)
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	history := envelope.Body
	if history.NextSeq != 0 || len(history.Items) != 2 || history.Items[0].Work == nil || history.Items[0].Work.Fence.Generation != 1 || history.Head.CurrentFence.Generation != 2 {
		t.Fatal("older generation fact was lost or promoted to current execution")
	}
	// A late durable event for the old generation still follows the machine
	// snapshot frontier; generation filtering must not silently discard it.
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES(?,?,?,?)`, f.key.MachineID, f.key.BotID, "late-old-work", []byte("null"))
	if err != nil {
		t.Fatal(err)
	}
	seq, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	event := pa.Event{Version: pa.ContractVersion, ID: "late-old-work", Seq: seq, Fence: old, Kind: pa.WorkUpdated, Work: &work, At: now}
	rawEvent, _ := json.Marshal(event)
	if _, err = tx.Exec(`UPDATE project_assistant_events SET data=? WHERE seq=?`, rawEvent, seq); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	q.Mode, q.Cursor, q.AfterSeq, q.PageSize = contract.ProjectAssistantReadViewModeEvents, "", snapshot.Head.EventFrontier, 256
	a = paViewServerBridge(t, f, "reader", q)
	if !a.OK() {
		t.Fatalf("late old-generation event refused: %s", a.Payload)
	}
	if err = json.Unmarshal(a.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Body.Items) != 1 || envelope.Body.NextSeq != seq || envelope.Body.Items[0].Event.Work == nil || envelope.Body.Items[0].Event.Work.Fence.Generation != 1 {
		t.Fatal("late old-generation work event was skipped")
	}
	if f.providerCalls.Load() != 0 {
		t.Fatal("history initialized provider")
	}
}
