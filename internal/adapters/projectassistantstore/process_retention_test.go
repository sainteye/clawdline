package projectassistantstore

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A finished turn keeps its messages and loses its process: streamed chunks,
// tool steps and the receipts of the events it published. The roster journal
// keeps one row per Bot. Before this, every chunk left an event, a receipt
// and a roster row behind for good (store.db passed 1 GiB on 2026-11-26).
func TestAFinishedTurnKeepsItsMessagesAndDropsItsProcess(t *testing.T) {
	db, s, _ := testDB(t)
	b := seed(t, s, "process")
	fence := populate(t, s, b, pa.EffectDelivered)
	commit := func(id string, m app.Mutation) {
		t.Helper()
		bot, err := s.Bot(testContext, b.Key)
		if err != nil {
			t.Fatal(err)
		}
		m.Command, m.ExpectedVersion = command(b.Key, pa.SendOperation, id), bot.Version
		m.Receipt = pa.Receipt{ID: id, State: pa.EffectDelivered}
		if _, err := s.Commit(testContext, m); err != nil {
			t.Fatal(id, err)
		}
	}
	event := func(id string, trace pa.Trace) pa.Event {
		trace.TurnID = "turn"
		return pa.Event{Version: pa.ContractVersion, ID: id, Fence: fence, Kind: pa.TraceUpdated, Trace: &trace}
	}
	const chunks = 40
	for i := 0; i < chunks; i++ {
		id := fmt.Sprintf("chunk-%d", i)
		commit(pa.RuntimeEventCommandPrefix+"turn-"+id, app.Mutation{Events: []pa.Event{event(id, pa.Trace{ID: "segment-1", Category: "agent_message_chunk", Text: fmt.Sprintf("part %d ", i)})}})
	}
	commit(pa.RuntimeEventCommandPrefix+"turn-tool", app.Mutation{Events: []pa.Event{event("tool", pa.Trace{Category: "tool_call", Text: "Read notes.md"})}})
	commit(pa.RuntimeEventCommandPrefix+"turn-delegated", app.Mutation{Events: []pa.Event{event("delegated", pa.Trace{Category: "bot_request", Text: "The other Bot's answer", Complete: true})}})
	commit(pa.RuntimeEventCommandPrefix+"turn-silent", app.Mutation{Events: []pa.Event{event("silent", pa.Trace{Category: "no_visible_reply", Complete: true})}})

	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	traces := func() int {
		return count(`SELECT count(*) FROM project_assistant_events WHERE machine=? AND bot=? AND json_extract(CAST(data AS TEXT),'$.kind')='trace_updated'`, b.Key.MachineID, b.Key.BotID)
	}
	runtimeReceipts := func() int {
		return count(`SELECT count(*) FROM project_assistant_receipts WHERE machine=? AND bot=? AND command_key LIKE 'runtime-event-%'`, b.Key.MachineID, b.Key.BotID)
	}
	rosterRows := func() int {
		return count(`SELECT count(*) FROM project_assistant_roster_changes WHERE machine=? AND bot=?`, b.Key.MachineID, b.Key.BotID)
	}
	// While the turn runs, its process is all there for the live view.
	if got := traces(); got != chunks+3 {
		t.Fatalf("traces while running = %d, want %d", got, chunks+3)
	}
	if got := runtimeReceipts(); got != chunks+3 {
		t.Fatalf("runtime receipts while running = %d, want %d", got, chunks+3)
	}
	if got := rosterRows(); got != 1 {
		t.Fatalf("roster rows for one Bot after %d commits = %d, want 1", chunks+4, got)
	}

	x, err := s.Export(testContext, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	p := x.Permissions[0]
	p.State, p.SelectedOptionID = pa.PermissionResolved, "reject"
	turn, conversation := x.Turns[0], x.Conversation
	turn.State, conversation.ActiveTurnID = pa.TurnSucceeded, ""
	message := pa.Message{ID: "reply", Fence: fence, TurnID: turn.ID, Kind: pa.AssistantMessage, Text: "All done", At: time.Now()}
	commit("complete", app.Mutation{Turn: &turn, Conversation: &conversation, Permissions: []pa.PermissionOffer{p}, Messages: []pa.Message{message}})

	if got := traces(); got != 1 {
		t.Fatalf("traces after the turn ended = %d, want only no_visible_reply", got)
	}
	if got := runtimeReceipts(); got != 0 {
		t.Fatalf("runtime receipts after the turn ended = %d, want 0", got)
	}
	if got := rosterRows(); got != 1 {
		t.Fatalf("roster rows after the turn ended = %d, want 1", got)
	}
	x, err = s.Export(testContext, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Messages) != 2 || x.Messages[0].Text != "Hello" || x.Messages[1].Text != "All done" {
		t.Fatalf("messages after the turn ended: %+v", x.Messages)
	}
	// The person's own send keeps its receipt: a retry still deduplicates.
	if r, err := s.Receipt(testContext, command(b.Key, pa.SendOperation, "send")); err != nil || r == nil || r.ID != "sent" {
		t.Fatalf("the person's send receipt: %+v %v", r, err)
	}
	// The newest event is kept, so a reader's frontier is still valid.
	var frontier int64
	if err := db.QueryRow(eventFrontierSQL, b.Key.MachineID).Scan(&frontier); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read(testContext, pa.EventQuery{Key: b.Key, AfterSeq: frontier, PageSize: 10}); err != nil {
		t.Fatalf("a reader at the frontier: %v", err)
	}
	// An old cursor reads the turn's lasting events, without its process.
	page, err := s.Read(testContext, pa.EventQuery{Key: b.Key, AfterSeq: 0, PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Items {
		if e.Kind == pa.TraceUpdated && e.Trace.Category != "no_visible_reply" {
			t.Fatalf("an old cursor read process after the turn ended: %+v", e.Trace)
		}
	}
}

func TestRetentionCleanerPrunesExpiredEventsAndPreservesInvariants(t *testing.T) {
	db, s, _ := testDB(t)
	b := seed(t, s, "retention-events")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldAt := now.Add(-10 * 24 * time.Hour)
	recentAt := now.Add(-2 * 24 * time.Hour)
	fence := populate(t, s, b, pa.EffectDelivered)

	// Mark turn "turn" as active on the bot so events referencing it are protected.
	botRow, err := s.Bot(testContext, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE project_assistant_bots SET data=CAST(json_set(CAST(data AS TEXT),'$.Conversation.active_turn_id','active-turn') AS BLOB) WHERE machine=? AND bot=?`,
		b.Key.MachineID, b.Key.BotID); err != nil {
		t.Fatal(err)
	}

	insertEvent := func(machine, botID, id string, ev pa.Event) int64 {
		t.Helper()
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		res, err := db.Exec(`INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES(?,?,?,?)`, machine, botID, id, raw)
		if err != nil {
			t.Fatal(err)
		}
		seq, _ := res.LastInsertId()
		return seq
	}

	// Old non-trace event on finished turn -> should be pruned.
	oldPrunable := insertEvent(b.Key.MachineID, b.Key.BotID, "ev-old-msg", pa.Event{
		Version: pa.ContractVersion, ID: "ev-old-msg", Fence: fence, Kind: pa.MessageCreated, At: oldAt,
		Message: &pa.Message{ID: "m-old", TurnID: "finished-turn", Kind: pa.AssistantMessage, Text: "old"},
	})
	// Old non-trace event with non-UTC offset -> unixepoch handles +08:00 properly, should be pruned.
	oldOffsetAt := oldAt.In(time.FixedZone("CST", 8*3600))
	oldOffsetPrunable := insertEvent(b.Key.MachineID, b.Key.BotID, "ev-old-offset", pa.Event{
		Version: pa.ContractVersion, ID: "ev-old-offset", Fence: fence, Kind: pa.TurnUpdated, At: oldOffsetAt,
		Turn: &pa.Turn{ID: "finished-turn-2", State: pa.TurnSucceeded},
	})
	// Old trace_updated event -> must be skipped (handled by process backlog).
	oldTrace := insertEvent(b.Key.MachineID, b.Key.BotID, "ev-old-trace", pa.Event{
		Version: pa.ContractVersion, ID: "ev-old-trace", Fence: fence, Kind: pa.TraceUpdated, At: oldAt,
		Trace: &pa.Trace{ID: "t1", TurnID: "finished-turn", Category: "no_visible_reply"},
	})
	// Old event referencing active_turn_id -> must be protected.
	oldActive := insertEvent(b.Key.MachineID, b.Key.BotID, "ev-old-active", pa.Event{
		Version: pa.ContractVersion, ID: "ev-old-active", Fence: fence, Kind: pa.MessageCreated, At: oldAt,
		Message: &pa.Message{ID: "m-active", TurnID: "active-turn", Kind: pa.UserMessage, Text: "still running"},
	})
	// Recent event -> must be kept.
	recentEv := insertEvent(b.Key.MachineID, b.Key.BotID, "ev-recent", pa.Event{
		Version: pa.ContractVersion, ID: "ev-recent", Fence: fence, Kind: pa.MessageCreated, At: recentAt,
		Message: &pa.Message{ID: "m-recent", TurnID: "recent-turn", Kind: pa.AssistantMessage, Text: "recent"},
	})
	// Machine with ONLY old events -> its newest event (max seq) must be preserved.
	otherOld1 := insertEvent("machine-2", "bot-x", "ev-m2-1", pa.Event{
		Version: pa.ContractVersion, ID: "ev-m2-1", Kind: pa.MessageCreated, At: oldAt.Add(-time.Hour),
	})
	otherMax := insertEvent("machine-2", "bot-x", "ev-m2-max", pa.Event{
		Version: pa.ContractVersion, ID: "ev-m2-max", Kind: pa.MessageCreated, At: oldAt,
	})

	cleaner := NewRetentionCleaner(db, db)
	pruned, err := cleaner.PruneExpiredEvents(testContext, now, 7*24*time.Hour, 500)
	if err != nil {
		t.Fatalf("PruneExpiredEvents: %v", err)
	}
	if pruned < 3 {
		t.Fatalf("pruned = %d, want at least 3", pruned)
	}
	existsSeq := func(seq int64) bool {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM project_assistant_events WHERE seq=?`, seq).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	if existsSeq(oldPrunable) || existsSeq(oldOffsetPrunable) || existsSeq(otherOld1) {
		t.Fatalf("expected expired events (%d, %d, %d) to be pruned", oldPrunable, oldOffsetPrunable, otherOld1)
	}
	if !existsSeq(oldTrace) {
		t.Fatalf("old trace_updated event %d should be skipped by event retention", oldTrace)
	}
	if !existsSeq(oldActive) {
		t.Fatalf("active turn event %d should be protected", oldActive)
	}
	if !existsSeq(recentEv) {
		t.Fatalf("recent event %d should be kept", recentEv)
	}
	if !existsSeq(otherMax) {
		t.Fatalf("machine max seq event %d must never be pruned", otherMax)
	}
	// Durable facts in project_assistant_bot_facts remain intact.
	x, err := s.Export(testContext, botRow.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Messages) == 0 || len(x.Turns) == 0 {
		t.Fatalf("durable bot facts must remain untouched: messages=%d turns=%d", len(x.Messages), len(x.Turns))
	}
	// A reader resuming with a cursor strictly before pruned_through must receive CursorExpired.
	if _, err := s.Read(testContext, pa.EventQuery{Key: b.Key, AfterSeq: oldPrunable, PageSize: 10}); pa.Code(err) != pa.CursorExpired {
		t.Fatalf("Read with pruned AfterSeq=%d: got %v, want pa.CursorExpired", oldPrunable, err)
	}
	// AfterSeq=0 (full read) and AfterSeq>=pruned_through remain valid.
	if _, err := s.Read(testContext, pa.EventQuery{Key: b.Key, AfterSeq: 0, PageSize: 10}); err != nil {
		t.Fatalf("Read with AfterSeq=0: %v", err)
	}
	if _, err := s.Read(testContext, pa.EventQuery{Key: b.Key, AfterSeq: recentEv, PageSize: 10}); err != nil {
		t.Fatalf("Read with recent AfterSeq=%d: %v", recentEv, err)
	}
}

func TestRetentionCleanerPrunesExpiredReceiptsAndProtectsOpenAndUnknown(t *testing.T) {
	db, s, _ := testDB(t)
	b := seed(t, s, "retention-receipts")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldAt := now.Add(-10 * 24 * time.Hour)
	recentAt := now.Add(-2 * 24 * time.Hour)
	fence := populate(t, s, b, pa.EffectDelivered)

	insertEv := func(id string, at time.Time) int64 {
		raw, _ := json.Marshal(pa.Event{Version: pa.ContractVersion, ID: id, Fence: fence, Kind: pa.MessageCreated, At: at})
		res, err := db.Exec(`INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES(?,?,?,?)`, b.Key.MachineID, b.Key.BotID, id, raw)
		if err != nil {
			t.Fatal(err)
		}
		seq, _ := res.LastInsertId()
		return seq
	}
	oldSeq := insertEv("ev-old-r", oldAt)
	recentSeq := insertEv("ev-recent-r", recentAt)

	insertReceipt := func(op, key, id string, r pa.Receipt) {
		raw, _ := json.Marshal(r)
		if _, err := db.Exec(`INSERT INTO project_assistant_receipts(machine,bot,operation,command_key,receipt_id,data) VALUES(?,?,?,?,?,?)`,
			b.Key.MachineID, b.Key.BotID, op, key, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	// Old delivered receipt on finished resource -> should be pruned.
	insertReceipt("send", "cmd-old-done", "rcpt-old-done", pa.Receipt{ID: "rcpt-old-done", State: pa.EffectDelivered, EventSeq: oldSeq, ResourceID: "finished-turn"})
	// Old create receipt -> must be kept.
	insertReceipt("create", "cmd-old-create", "rcpt-old-create", pa.Receipt{ID: "rcpt-old-create", State: pa.EffectDelivered, EventSeq: oldSeq, ResourceID: b.Key.BotID})
	// Old unknown receipt -> must be kept.
	insertReceipt("send", "cmd-old-unknown", "rcpt-old-unknown", pa.Receipt{ID: "rcpt-old-unknown", State: pa.EffectUnknown, EventSeq: oldSeq, ResourceID: "some-turn"})
	// Old receipt pointing at open turn ("turn" from populate is running) -> must be kept.
	insertReceipt("send", "cmd-old-open-turn", "rcpt-old-open-turn", pa.Receipt{ID: "rcpt-old-open-turn", State: pa.EffectDelivered, EventSeq: oldSeq, ResourceID: "turn"})
	// Old receipts pointing at accepted and waiting_permission open turns -> must also be kept.
	for _, st := range []struct {
		id    string
		state pa.TurnState
	}{
		{"turn-accepted", pa.TurnAccepted},
		{"turn-waiting-perm", pa.TurnWaitingPermission},
	} {
		tRaw, _ := json.Marshal(pa.Turn{ID: st.id, State: st.state})
		if _, err := db.Exec(`INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES(?,?,'Turns',?,99,?)`,
			b.Key.MachineID, b.Key.BotID, st.id, tRaw); err != nil {
			t.Fatal(err)
		}
		insertReceipt("send", "cmd-"+st.id, "rcpt-"+st.id, pa.Receipt{ID: "rcpt-" + st.id, State: pa.EffectDelivered, EventSeq: oldSeq, ResourceID: st.id})
	}
	// Recent receipt -> must be kept.
	insertReceipt("send", "cmd-recent", "rcpt-recent", pa.Receipt{ID: "rcpt-recent", State: pa.EffectDelivered, EventSeq: recentSeq, ResourceID: "recent-turn"})
	// Orphan receipt whose event was never recorded as pruned_through -> must be kept conservatively.
	insertReceipt("send", "cmd-gap-unpruned", "rcpt-gap-unpruned", pa.Receipt{ID: "rcpt-gap-unpruned", State: pa.EffectDelivered, EventSeq: recentSeq + 999, ResourceID: "unknown-gap"})

	cleaner := NewRetentionCleaner(db, db)
	pruned, err := cleaner.PruneExpiredReceipts(testContext, now, 7*24*time.Hour, 500)
	if err != nil {
		t.Fatalf("PruneExpiredReceipts: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned receipts = %d, want 1", pruned)
	}
	hasReceipt := func(id string) bool {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM project_assistant_receipts WHERE receipt_id=?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	if hasReceipt("rcpt-old-done") {
		t.Fatalf("expected rcpt-old-done to be pruned")
	}
	for _, keep := range []string{"rcpt-old-create", "rcpt-old-unknown", "rcpt-old-open-turn", "rcpt-turn-accepted", "rcpt-turn-waiting-perm", "rcpt-recent", "rcpt-gap-unpruned"} {
		if !hasReceipt(keep) {
			t.Fatalf("expected receipt %s to be preserved", keep)
		}
	}
	// Once PruneExpiredEvents deletes oldSeq and records pruned_through, a new expired receipt pointing at oldSeq is still pruned.
	if _, err := cleaner.PruneExpiredEvents(testContext, now, 7*24*time.Hour, 500); err != nil {
		t.Fatalf("PruneExpiredEvents: %v", err)
	}
	insertReceipt("send", "cmd-after-event-pruned", "rcpt-after-event-pruned", pa.Receipt{ID: "rcpt-after-event-pruned", State: pa.EffectDelivered, EventSeq: oldSeq, ResourceID: "finished-turn-2"})
	pruned2, err := cleaner.PruneExpiredReceipts(testContext, now, 7*24*time.Hour, 500)
	if err != nil || pruned2 != 1 {
		t.Fatalf("PruneExpiredReceipts after event prune = (%d, %v), want (1, nil)", pruned2, err)
	}
	if hasReceipt("rcpt-after-event-pruned") {
		t.Fatalf("expected rcpt-after-event-pruned to be pruned via pruned_through watermark")
	}
}

func TestRetentionCleanerPrunesFinishedBackgroundWorkersAndProtectsActiveAndDiscovery(t *testing.T) {
	db, s, _ := testDB(t)
	parent := seed(t, s, "retention-workers")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	oldGoTime := now.Add(-10*24*time.Hour).Format("2006-01-02 15:04:05.999999 -0700 MST") + " m=+123.456789"
	oldSQLiteTime := now.Add(-9 * 24 * time.Hour).Format("2006-01-02 15:04:05")
	recentTime := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339)

	// Install a minimal discovery_rounds table to verify discovery task protection.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS discovery_rounds (machine TEXT NOT NULL, bot TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY(machine,bot,id))`); err != nil {
		t.Fatal(err)
	}

	insertWorkerBot := func(workerID, activeTurn string) {
		t.Helper()
		a := aggregate{
			Bot:             pa.Bot{Key: pa.BotKey{MachineID: parent.Key.MachineID, BotID: workerID}, Project: parent.Project, Name: workerID, Hidden: true},
			Conversation:    pa.Conversation{ID: "conv-" + workerID, ActiveTurnID: activeTurn},
			BackgroundOwner: &parent.Key,
		}
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO project_assistant_bots(machine,bot,version,data) VALUES(?,?,1,?)`, parent.Key.MachineID, workerID, raw); err != nil {
			t.Fatal(err)
		}
		msgRaw, _ := json.Marshal(pa.Message{ID: "m-" + workerID, Kind: pa.AssistantMessage, Text: "worker output"})
		if _, err := db.Exec(`INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES(?,?,'Messages','m1',1,?)`,
			parent.Key.MachineID, workerID, msgRaw); err != nil {
			t.Fatal(err)
		}
	}
	insertTask := func(taskID, workerID, state, endedAt, dataJSON string) {
		t.Helper()
		if dataJSON == "" {
			dataJSON = `{}`
		}
		if _, err := db.Exec(`INSERT INTO project_assistant_background_tasks(machine,bot,task,worker,state,ended_at,data) VALUES(?,?,?,?,?,?,?)`,
			parent.Key.MachineID, parent.Key.BotID, taskID, workerID, state, endedAt, []byte(dataJSON)); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Old succeeded worker with Go monotonic time.String() format -> must be pruned (both worker and task).
	insertWorkerBot("thread-old-done", "")
	insertTask("task-old-done", "thread-old-done", "succeeded", oldGoTime, `{}`)

	// 2. Old cancelled task with SQLite CURRENT_TIMESTAMP format and no worker row -> task row pruned.
	insertTask("task-old-cancelled", "", "cancelled", oldSQLiteTime, `{}`)

	// 3. Recent succeeded worker (<7d) -> must be kept.
	insertWorkerBot("thread-recent", "")
	insertTask("task-recent", "thread-recent", "succeeded", recentTime, `{}`)

	// 4. Old worker still having active_turn_id -> must be kept.
	insertWorkerBot("thread-active", "turn-live")
	insertTask("task-active", "thread-active", "succeeded", oldGoTime, `{}`)

	// 5. Old worker with pending permission -> must be kept.
	insertWorkerBot("thread-perm", "")
	permRaw, _ := json.Marshal(pa.PermissionOffer{ID: "perm-1", State: pa.PermissionPending})
	if _, err := db.Exec(`INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES(?,?,'Permissions','perm-1',1,?)`,
		parent.Key.MachineID, "thread-perm", permRaw); err != nil {
		t.Fatal(err)
	}
	insertTask("task-perm", "thread-perm", "succeeded", oldGoTime, `{}`)

	// 6. Old worker referenced by a realistic needs_person exchange (source/target are main Bots, worker is in request_worker_id) -> must be kept.
	insertWorkerBot("thread-exch", "")
	if _, err := db.Exec(`INSERT INTO project_assistant_exchanges(machine,id,source,target,outstanding,revision,data) VALUES(?,'ex-1',?,?,0,1,?)`,
		parent.Key.MachineID, parent.Key.BotID, "peer-main-bot", []byte(`{"request_worker_id":"thread-exch","outcome":"needs_person"}`)); err != nil {
		t.Fatal(err)
	}
	insertTask("task-exch", "thread-exch", "succeeded", oldGoTime, `{}`)

	// 6b. Old task referenced by follow_up_work_id on a working exchange -> must be kept.
	insertWorkerBot("thread-followup", "")
	if _, err := db.Exec(`INSERT INTO project_assistant_exchanges(machine,id,source,target,outstanding,revision,working,follow_up_work_id,data) VALUES(?,'ex-2',?,?,0,1,1,'task-followup',?)`,
		parent.Key.MachineID, parent.Key.BotID, "peer-main-bot", []byte(`{"outcome":"working"}`)); err != nil {
		t.Fatal(err)
	}
	insertTask("task-followup", "thread-followup", "succeeded", oldGoTime, `{}`)

	// 6c. Unparseable non-empty ended_at with old started_at must NOT fall back to started_at and expire early.
	insertWorkerBot("thread-bad-ts", "")
	if _, err := db.Exec(`INSERT INTO project_assistant_background_tasks(machine,bot,task,worker,state,started_at,ended_at,data) VALUES(?,?,?,'thread-bad-ts','succeeded',?,'not-a-timestamp','{}')`,
		parent.Key.MachineID, parent.Key.BotID, "task-bad-ts", oldSQLiteTime); err != nil {
		t.Fatal(err)
	}

	// 7. Old discovery worker referenced by discovery_rounds -> worker pruned, task row kept with worker=''.
	insertWorkerBot("thread-disc", "")
	insertTask("task-disc", "thread-disc", "succeeded", oldGoTime, `{}`)
	if _, err := db.Exec(`INSERT INTO discovery_rounds(machine,bot,id) VALUES(?,?,'task-disc')`, parent.Key.MachineID, parent.Key.BotID); err != nil {
		t.Fatal(err)
	}

	// 8. Old worker holding machine max(seq) event -> must be protected so frontier never moves backwards.
	insertWorkerBot("thread-frontier", "")
	insertTask("task-frontier", "thread-frontier", "succeeded", oldGoTime, `{}`)
	evRaw, _ := json.Marshal(pa.Event{Version: pa.ContractVersion, ID: "ev-frontier", Kind: pa.MessageCreated, At: now.Add(-10 * 24 * time.Hour)})
	if _, err := db.Exec(`INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES(?,?,'ev-frontier',?)`,
		parent.Key.MachineID, "thread-frontier", evRaw); err != nil {
		t.Fatal(err)
	}

	// 9. Eligible task positioned AFTER multiple protected tasks -> keyset scan with small batch=2 must still reach and prune it without starvation.
	insertWorkerBot("thread-after-protected", "")
	insertTask("task-after-protected", "thread-after-protected", "succeeded", oldGoTime, `{}`)

	cleaner := NewRetentionCleaner(db, db)
	workersDel, tasksDel, err := cleaner.PruneFinishedBackgroundWorkers(testContext, now, 7*24*time.Hour, 2)
	if err != nil {
		t.Fatalf("PruneFinishedBackgroundWorkers pass 1: %v", err)
	}
	// Pass 1 (batch=2) progresses 2 items (task-old-done + task-old-cancelled).
	// Pass 2 (batch=2) must advance past all 7 protected tasks in between and prune task-disc + task-after-protected.
	w2, t2, err := cleaner.PruneFinishedBackgroundWorkers(testContext, now, 7*24*time.Hour, 2)
	if err != nil {
		t.Fatalf("PruneFinishedBackgroundWorkers pass 2: %v", err)
	}
	workersDel += w2
	tasksDel += t2
	if workersDel != 3 {
		t.Fatalf("workersDel = %d, want 3 (thread-old-done + thread-disc + thread-after-protected)", workersDel)
	}
	if tasksDel != 3 {
		t.Fatalf("tasksDel = %d, want 3 (task-old-done + task-old-cancelled + task-after-protected)", tasksDel)
	}

	hasBot := func(botID string) bool {
		var n int
		_ = db.QueryRow(`SELECT count(*) FROM project_assistant_bots WHERE machine=? AND bot=?`, parent.Key.MachineID, botID).Scan(&n)
		return n > 0
	}
	hasTask := func(taskID string) (bool, string) {
		var worker string
		err := db.QueryRow(`SELECT worker FROM project_assistant_background_tasks WHERE machine=? AND bot=? AND task=?`, parent.Key.MachineID, parent.Key.BotID, taskID).Scan(&worker)
		return err == nil, worker
	}

	if hasBot("thread-old-done") || hasBot("thread-disc") || hasBot("thread-after-protected") {
		t.Fatalf("expected thread-old-done, thread-disc, and thread-after-protected worker rows to be deleted")
	}
	if ok, _ := hasTask("task-old-done"); ok {
		t.Fatalf("expected task-old-done to be deleted")
	}
	if ok, _ := hasTask("task-old-cancelled"); ok {
		t.Fatalf("expected task-old-cancelled to be deleted")
	}
	if ok, _ := hasTask("task-after-protected"); ok {
		t.Fatalf("expected task-after-protected to be deleted")
	}
	if ok, worker := hasTask("task-disc"); !ok || worker != "" {
		t.Fatalf("discovery task should remain with empty worker, got exists=%v worker=%q", ok, worker)
	}
	for _, keep := range []string{"thread-recent", "thread-active", "thread-perm", "thread-exch", "thread-followup", "thread-bad-ts", "thread-frontier"} {
		if !hasBot(keep) {
			t.Fatalf("expected protected worker %s to remain", keep)
		}
	}
	// Idempotent third pass: discovery task with worker='' is not re-selected or mutated.
	w3, t3, err := cleaner.PruneFinishedBackgroundWorkers(testContext, now, 7*24*time.Hour, 500)
	if err != nil || w3 != 0 || t3 != 0 {
		t.Fatalf("third pass = (%d, %d, %v), want (0, 0, nil)", w3, t3, err)
	}
}
