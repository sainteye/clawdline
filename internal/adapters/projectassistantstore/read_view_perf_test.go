package projectassistantstore

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestReadNativeContextFactsLoadsOnlyTargetTurnAndBinding(t *testing.T) {
	db, s, _ := testDB(t)
	e, _, current := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	// Corrupt an unrelated message row to prove ReadNativeContextFacts never
	// deserializes the Bot's full message/fact history.
	if _, err := db.Exec(`UPDATE project_assistant_bot_facts SET data=? WHERE machine=? AND bot=? AND collection=? AND member=?`,
		[]byte("not-json"), e.Bot.Key.MachineID, e.Bot.Key.BotID, factMessages, "m001"); err != nil {
		t.Fatal(err)
	}
	facts, err := s.ReadNativeContextFacts(testContext, e.Bot.Key, "t18")
	if err != nil {
		t.Fatalf("ReadNativeContextFacts failed: %v", err)
	}
	if facts.Bot.Key != e.Bot.Key || facts.Conversation.ID != e.Conversation.ID || facts.Memory.Revision != e.Memory.Revision {
		t.Fatalf("unexpected header facts: %+v", facts)
	}
	if facts.Turn == nil || facts.Turn.ID != "t18" || facts.Turn.State != pa.TurnRunning {
		t.Fatalf("expected running turn t18, got %+v", facts.Turn)
	}
	if facts.Binding == nil || facts.Binding.Fence != current {
		t.Fatalf("expected current binding %+v, got %+v", current, facts.Binding)
	}

	missingTurn, err := s.ReadNativeContextFacts(testContext, e.Bot.Key, "missing-turn")
	if err != nil {
		t.Fatalf("ReadNativeContextFacts with missing turn failed: %v", err)
	}
	if missingTurn.Turn != nil {
		t.Fatalf("expected nil turn for missing ID, got %+v", missingTurn.Turn)
	}
	if missingTurn.Binding == nil || missingTurn.Binding.Fence != current {
		t.Fatalf("expected current binding alongside nil turn, got %+v", missingTurn.Binding)
	}

	if _, err := s.ReadNativeContextFacts(testContext, pa.BotKey{MachineID: e.Bot.Key.MachineID, BotID: "missing-bot"}, "t18"); pa.Code(err) != pa.NotFound {
		t.Fatalf("expected pa_not_found for missing bot, got %v", err)
	}
}

func explainPlanDetails(t *testing.T, db *sql.DB, stmt string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(testContext, "EXPLAIN QUERY PLAN "+stmt, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN failed: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

func TestTraceQueriesUseTraceEventPartialIndex(t *testing.T) {
	db, s, _ := testDB(t)
	e, _, _ := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	stmt := viewTraceCTE() + ` SELECT total,bad FROM summary`
	plan := explainPlanDetails(t, db, stmt, e.Bot.Key.MachineID, e.Bot.Key.BotID, e.Bot.Key.MachineID, e.Bot.Key.BotID)
	for _, want := range []string{
		"project_assistant_event_bot_traces",
		"project_assistant_bot_fact_room_turns",
	} {
		if !strings.Contains(plan, want) {
			t.Fatalf("expected traces query to use %s, got:\n%s", want, plan)
		}
	}

	timelinePlan := explainPlanDetails(t, db, viewTimelineSQL(),
		e.Bot.Key.MachineID, e.Bot.Key.BotID, true, false, 0, 0, "", 21,
		e.Bot.Key.MachineID, e.Bot.Key.BotID, e.Bot.Key.BotID, 1<<20, 1<<20, 1<<20, 1<<20)
	for _, want := range []string{
		"project_assistant_bot_fact_room_turns (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_withdrawn_turns (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_turn_message (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_work_turn (machine=? AND bot=? AND collection=? AND <expr>=?)",
		"project_assistant_bot_fact_team_perms (machine=? AND bot=? AND collection=? AND <expr>=?)",
	} {
		if !strings.Contains(timelinePlan, want) {
			t.Fatalf("expected timeline query to use %s, got:\n%s", want, timelinePlan)
		}
	}

	loadPlan := explainPlanDetails(t, db, `SELECT collection,member,ord,data FROM project_assistant_bot_facts WHERE machine=? AND bot=?`,
		e.Bot.Key.MachineID, e.Bot.Key.BotID)
	if strings.Contains(loadPlan, "TEMP B-TREE") {
		t.Fatalf("expected loadFacts query to avoid TEMP B-TREE, got:\n%s", loadPlan)
	}
}

func TestMarkReadSkipsLoadingFacts(t *testing.T) {
	db, s, _ := testDB(t)
	e, _, _ := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	// Corrupt an unrelated message fact row to prove MarkRead never loads the
	// Bot's fact collections.
	if _, err := db.Exec(`UPDATE project_assistant_bot_facts SET data=? WHERE machine=? AND bot=? AND collection=? AND member=?`,
		[]byte("not-json"), e.Bot.Key.MachineID, e.Bot.Key.BotID, factMessages, "m001"); err != nil {
		t.Fatal(err)
	}
	cmd := command(e.Bot.Key, pa.ReadOperation, "mark-read-fast")
	in := pa.ReadCursor{
		Key:            e.Bot.Key,
		ConversationID: e.Conversation.ID,
		ReaderID:       "reader-fast",
		MessageSeq:     12,
	}
	got, err := s.MarkRead(testContext, cmd, in)
	if err != nil {
		t.Fatalf("MarkRead failed: %v", err)
	}
	if got.MessageSeq != 12 || got.ReaderID != "reader-fast" {
		t.Fatalf("unexpected read cursor: %+v", got)
	}
	replay, err := s.MarkRead(testContext, cmd, in)
	if err != nil {
		t.Fatalf("MarkRead replay failed: %v", err)
	}
	if replay != got {
		t.Fatalf("expected idempotent replay %+v, got %+v", got, replay)
	}
}

func TestCommitEventOnlySkipsLoadingFullHistory(t *testing.T) {
	db, s, _ := testDB(t)
	e, _, current := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	// Corrupt an unrelated message fact row to prove streaming trace commits
	// never deserialize full history.
	if _, err := db.Exec(`UPDATE project_assistant_bot_facts SET data=? WHERE machine=? AND bot=? AND collection=? AND member=?`,
		[]byte("not-json"), e.Bot.Key.MachineID, e.Bot.Key.BotID, factMessages, "m001"); err != nil {
		t.Fatal(err)
	}
	cmd := command(e.Bot.Key, pa.SendOperation, "trace-fast-1")
	ev := pa.Event{
		Version: pa.ContractVersion,
		ID:      "ev-trace-fast-1",
		Kind:    pa.TraceUpdated,
		At:      e.Bot.UpdatedAt.Add(time.Minute),
		Fence:   current,
		Trace:   &pa.Trace{ID: "tr-fast-1", TurnID: "t18", Category: "tool_call", Text: "Running tests"},
	}
	mut := app.Mutation{
		Command:         cmd,
		ExpectedVersion: e.Bot.Version,
		Events:          []pa.Event{ev},
		Receipt:         pa.Receipt{ID: "rcpt-trace-fast-1", Command: cmd, State: pa.EffectObserved, ResourceID: "t18"},
	}
	got, err := s.Commit(testContext, mut)
	if err != nil {
		t.Fatalf("event-only Commit failed: %v", err)
	}
	if got.EventSeq <= 0 || got.ID != "rcpt-trace-fast-1" {
		t.Fatalf("unexpected receipt: %+v", got)
	}
	// Replay must return the exact same receipt without incrementing version.
	replay, err := s.Commit(testContext, mut)
	if err != nil || replay != got {
		t.Fatalf("expected idempotent replay %+v, got %+v err=%v", got, replay, err)
	}
	// Stale version must still fail.
	stale := mut
	stale.Command.IdempotencyKey = "trace-fast-stale"
	stale.Receipt.ID = "rcpt-trace-fast-stale"
	stale.Receipt.Command = stale.Command
	stale.Events = []pa.Event{{Version: pa.ContractVersion, ID: "ev-trace-fast-stale", Kind: pa.TraceUpdated, At: ev.At, Fence: current, Trace: ev.Trace}}
	if _, err := s.Commit(testContext, stale); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("expected stale version, got %v", err)
	}
	// Wrong turn ID must still fail validation.
	badTurn := stale
	badTurn.ExpectedVersion = e.Bot.Version + 1
	badTurn.Command.IdempotencyKey = "trace-fast-bad-turn"
	badTurn.Receipt.ID = "rcpt-trace-fast-bad-turn"
	badTurn.Receipt.Command = badTurn.Command
	badTurn.Events = []pa.Event{{Version: pa.ContractVersion, ID: "ev-trace-fast-bad", Kind: pa.TraceUpdated, At: ev.At, Fence: current, Trace: &pa.Trace{ID: "tr-bad", TurnID: "no-such-turn", Category: "tool_call", Text: "bad"}}}
	if _, err := s.Commit(testContext, badTurn); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("expected scope denied for unknown turn, got %v", err)
	}
	// Head must reflect updated version and RosterTrace.
	tx, err := db.BeginTx(testContext, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	head, err := loadHead(testContext, tx, e.Bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	if head.Bot.Version != e.Bot.Version+1 {
		t.Fatalf("expected version %d, got %d", e.Bot.Version+1, head.Bot.Version)
	}
	if head.RosterTrace == nil || head.RosterTrace.Trace == nil || head.RosterTrace.Trace.Text != "Running tests" {
		t.Fatalf("expected RosterTrace to be updated, got %+v", head.RosterTrace)
	}
}

func TestCommitIncrementalFactsPreservesAddressedReplyAndFullState(t *testing.T) {
	_, s, _ := testDB(t)
	e, _, current := viewFixture(t, 25, 0, true)
	e.Context = snapshot(aggregate{Bot: e.Bot, Conversation: e.Conversation, Memory: e.Memory})
	if err := s.Restore(testContext, e); err != nil {
		t.Fatal(err)
	}
	before, err := s.Export(testContext, e.Bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	var running pa.Turn
	for _, turn := range before.Turns {
		if turn.ID == "t18" {
			running = turn
			break
		}
	}
	now := e.Bot.UpdatedAt.Add(time.Minute)

	// Commit 1: append assistant reply while turn t18 is still running (ForPerson=false).
	replyMsg := pa.Message{
		ID:     "m-reply-t18",
		Seq:    int64(len(before.Messages) + 1),
		Kind:   pa.AssistantMessage,
		Text:   "final answer written before completion",
		At:     now,
		TurnID: "t18",
		Fence:  current,
	}
	cmd1 := command(e.Bot.Key, pa.SendOperation, "inc-reply-1")
	if _, err := s.Commit(testContext, app.Mutation{
		Command:         cmd1,
		ExpectedVersion: before.Bot.Version,
		Messages:        []pa.Message{replyMsg},
		Events: []pa.Event{{
			Version: pa.ContractVersion,
			ID:      "ev-inc-reply-1",
			Kind:    pa.MessageCreated,
			At:      now,
			Fence:   current,
			Message: &replyMsg,
		}},
		Receipt: pa.Receipt{ID: "rcpt-inc-reply-1", Command: cmd1, State: pa.EffectDelivered, ResourceID: replyMsg.ID},
	}); err != nil {
		t.Fatalf("commit reply failed: %v", err)
	}

	// Commit 2: finish turn t18 with no new messages. stampForPerson marks the
	// earlier assistant message ForPerson=true; persistDirtyFacts must persist it.
	doneTurn := running
	doneTurn.State = pa.TurnSucceeded
	finishedAt := now.Add(time.Second)
	nextConv := before.Conversation
	nextConv.LastMessageSeq = int64(len(before.Messages) + 1)
	nextConv.ActiveTurnID = ""
	cmd2 := command(e.Bot.Key, pa.SendOperation, "inc-finish-1")
	if _, err := s.Commit(testContext, app.Mutation{
		Command:         cmd2,
		ExpectedVersion: before.Bot.Version + 1,
		Conversation:    &nextConv,
		Turn:            &doneTurn,
		Events: []pa.Event{{
			Version: pa.ContractVersion,
			ID:      "ev-inc-finish-1",
			Kind:    pa.TurnUpdated,
			At:      finishedAt,
			Fence:   current,
			Turn:    &doneTurn,
		}},
		Receipt: pa.Receipt{ID: "rcpt-inc-finish-1", Command: cmd2, State: pa.EffectObserved, ResourceID: doneTurn.ID},
	}); err != nil {
		t.Fatalf("commit finish failed: %v", err)
	}

	after, err := s.Export(testContext, e.Bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Messages) != len(before.Messages)+1 || len(after.Turns) != len(before.Turns) {
		t.Fatalf("unexpected counts after incremental commit: msgs=%d turns=%d", len(after.Messages), len(after.Turns))
	}
	last := after.Messages[len(after.Messages)-1]
	if last.ID != replyMsg.ID || last.ForPerson == nil || !*last.ForPerson {
		t.Fatalf("expected earlier reply %s to be persisted with ForPerson=true, got %+v", replyMsg.ID, last)
	}
	if after.Messages[0].ID != before.Messages[0].ID || after.Messages[0].Text != before.Messages[0].Text {
		t.Fatalf("untouched historical message drifted: before=%+v after=%+v", before.Messages[0], after.Messages[0])
	}
}
