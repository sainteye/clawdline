package projectassistantstore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var dreamNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// dreamChat appends person turns (one typed message and the Bot's reply
// each) and one routine turn to the Bot's chat, all an hour before dreamNow.
func dreamChat(t *testing.T, s *Store, b pa.Bot, said []string, routine string) {
	t.Helper()
	tx, err := s.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	a, err := load(testContext, tx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	f := pa.Fence{Key: b.Key, Project: b.Project, ConversationID: b.ConversationID, BindingID: "bind", Generation: 1}
	a.Conversation.BindingID, a.Conversation.Generation = f.BindingID, f.Generation
	a.Bindings[f.BindingID] = pa.ExecutionBinding{Fence: f, Agent: b.Agent, MemoryRevision: a.Memory.Revision, InstructionRevision: 1}
	seq := a.Conversation.LastMessageSeq
	add := func(turn pa.Turn, kind pa.MessageKind, text string) {
		seq++
		id := fmt.Sprintf("msg-%d", seq)
		if kind == pa.UserMessage {
			turn.MessageID = id
			a.Turns[turn.ID] = turn
		}
		a.Messages = append(a.Messages, pa.Message{ID: id, Fence: f, Seq: seq, TurnID: turn.ID, Kind: kind, Text: text, At: dreamNow.Add(-time.Hour)})
	}
	for _, text := range said {
		turn := pa.Turn{ID: fmt.Sprintf("turn-%d", seq+1), Fence: f, Origin: pa.UserOrigin, State: pa.TurnSucceeded, IdempotencyKey: fmt.Sprintf("t%d", seq+1), MemoryRevision: 1, Instructions: b.Instructions}
		add(turn, pa.UserMessage, text)
		add(turn, pa.AssistantMessage, "Noted.")
	}
	if routine != "" {
		turn := pa.Turn{ID: fmt.Sprintf("turn-%d", seq+1), Fence: f, Origin: pa.UserOrigin, RoutineRunID: "run", State: pa.TurnSucceeded, IdempotencyKey: "routine", MemoryRevision: 1, Instructions: b.Instructions}
		add(turn, pa.UserMessage, routine)
	}
	a.Conversation.LastMessageSeq = seq
	a.Conversation.Version++
	a.Bot.Version++
	if err = persist(testContext, tx, a, a.Bot.Version-1); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

type scriptedDream struct {
	calls     int
	materials []string
	answer    string
}

func (d *scriptedDream) propose(_ context.Context, agent pa.Agent, system, material, schema string) ([]byte, error) {
	d.calls++
	d.materials = append(d.materials, material)
	if agent != pa.ClaudeCode || schema != pa.DreamSchema || !strings.Contains(system, "2026-11-28") {
		return nil, fmt.Errorf("unexpected call %s", agent)
	}
	return []byte(d.answer), nil
}

var sayings = []string{
	"My daughter Mia starts primary school next month.",
	"I moved to Taichung last week, not Taipei any more.",
	"Please keep replies short, conclusion first.",
	"I am allergic to peanuts, so watch recipes.",
	"My partner's name is Jordan and they cook on Fridays.",
}

func TestDreamWaitsForEnoughOfThePersonsOwnWordsAndRunsOnceADay(t *testing.T) {
	_, s, _ := testDB(t)
	b := seedBenchBot(t, s, "dreamer")
	d := &scriptedDream{answer: `{"add":[{"text":"Allergic to peanuts","quote":"I am allergic to peanuts","message":"m7"}],"update":[],"review":[],"append":[],"move_out":[]}`}
	opts := func(id string) app.DreamOptions {
		return app.DreamOptions{Now: dreamNow, Location: time.UTC, ID: id}
	}
	dreamChat(t, s, b, sayings[:4], "Routine: remember that the user wants a weekly report.")
	if out, _, err := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, opts("early")); err != nil || out != app.DreamTooFew || d.calls != 0 {
		t.Fatalf("four messages and a routine are not enough: %s %v calls=%d", out, err, d.calls)
	}
	if state, _ := NewDreamStore(s).DreamState(testContext, b.Key); state != (pa.DreamState{}) {
		t.Fatal("a skipped run moved the bookmark", state)
	}
	dreamChat(t, s, b, sayings[4:], "")
	quota := opts("quota")
	quota.QuotaNear = func(pa.Bot, time.Time) bool { return true }
	if out, _, _ := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, quota); out != app.DreamQuotaNear || d.calls != 0 {
		t.Fatal("near the plan limit nothing runs", out)
	}
	early := opts("quiet")
	early.Now = dreamNow.Add(-time.Hour + time.Minute)
	if out, _, _ := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, early); out != app.DreamBusy {
		t.Fatal("a chat still moving is not dreamed", out)
	}
	out, run, err := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, opts("first"))
	if err != nil || out != app.DreamApplied || d.calls != 1 {
		t.Fatalf("five messages dream: %s %v", out, err)
	}
	if strings.Contains(d.materials[0], "weekly report") || !strings.Contains(d.materials[0], "User: I am allergic") || !strings.Contains(d.materials[0], "Bot: Noted.") {
		t.Fatal("material must hold the person's own turns, never a routine's", d.materials[0])
	}
	_, live, _, _ := NewDreamStore(s).DreamMemory(testContext, b.Key)
	if len(live) != 1 || live[0].Text != "Allergic to peanuts" || live[0].Sources[len(live[0].Sources)-1].Kind != pa.DreamSource || live[0].Sources[0].ID != "msg-7" {
		t.Fatalf("dream entry provenance %+v", live)
	}
	state, _ := NewDreamStore(s).DreamState(testContext, b.Key)
	if state.Day != "2026-11-28" || state.ThroughSeq != 11 || run.ThroughSeq != 11 {
		t.Fatal("bookmark", state, run.ThroughSeq)
	}
	if out, _, _ := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, opts("again")); out != app.DreamAlreadyToday || d.calls != 1 {
		t.Fatal("one dream a day", out)
	}
	tomorrow := opts("tomorrow")
	tomorrow.Now = dreamNow.Add(24 * time.Hour)
	if out, _, _ := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, tomorrow); out != app.DreamTooFew {
		t.Fatal("what was read is not read again", out)
	}
}

func TestDreamUndoRestoresTheRunAndForgettingPurgesIt(t *testing.T) {
	_, s, _ := testDB(t)
	b := seedBenchBot(t, s, "undoer")
	w := memoryWrite(b, 1, "old", "src", "Lives in Taipei")
	w.Entry.Sources[0].Kind = "bot"
	if _, err := s.Save(testContext, w); err != nil {
		t.Fatal(err)
	}
	dreamChat(t, s, b, sayings, "")
	d := &scriptedDream{answer: `{"add":[{"text":"Partner Jordan cooks on Fridays","quote":"My partner's name is Jordan","message":"m9"}],` +
		`"update":[{"entry":"old","text":"Lives in Taichung","quote":"I moved to Taichung last week","message":"m3"}],"review":[],` +
		`"append":[{"note":"","title":"Health","summary":"Allergies and diet","text":"Allergic to peanuts","quote":"I am allergic to peanuts","message":"m7"}],"move_out":[]}`}
	out, run, err := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, app.DreamOptions{Now: dreamNow, Location: time.UTC, ID: "r1"})
	if err != nil || out != app.DreamApplied || len(run.Created) != 2 || len(run.Before) != 1 {
		t.Fatalf("%s %v %+v", out, err, run)
	}
	before, _ := s.Current(testContext, b.Key)
	if _, err = app.UndoDream(testContext, app.CombineDreamStore(s, NewDreamStore(s)), command(b.Key, pa.MemorySaveOperation, "undo-r1"), "r1"); err != nil {
		t.Fatal(err)
	}
	after, live, _, _ := NewDreamStore(s).DreamMemory(testContext, b.Key)
	if len(live) != 1 || live[0].Text != "Lives in Taipei" || after.ForgottenThrough != before.ForgottenThrough {
		t.Fatalf("undo must put back the old entry, without forgetting: %+v %+v", live, after)
	}
	if _, err = app.UndoDream(testContext, app.CombineDreamStore(s, NewDreamStore(s)), command(b.Key, pa.MemorySaveOperation, "undo-r1"), "r1"); pa.Code(err) != pa.StaleVersion {
		t.Fatal("a run is undone once", err)
	}
	runs, _ := NewDreamStore(s).DreamRuns(testContext, b.Key)
	if len(runs) != 1 || !runs[0].Undone {
		t.Fatal(runs)
	}
	// A second dream, then the person forgets what it wrote: its run, which
	// still holds that text, leaves the Dreams view.
	if err = NewDreamStore(s).SaveDreamState(testContext, b.Key, pa.DreamState{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), d.propose, b.Key, app.DreamOptions{Now: dreamNow, Location: time.UTC, ID: "r2", Force: true}); err != nil {
		t.Fatal(err)
	}
	current, _ := s.Current(testContext, b.Key)
	if _, err = s.Forget(testContext, app.ForgetRequest{Command: command(b.Key, pa.ForgetOperation, "forget-dream"), Project: b.Project, ExpectedRevision: current.Revision, SourceIDs: []string{"dream-r2-1"}}); err != nil {
		t.Fatal(err)
	}
	runs, _ = NewDreamStore(s).DreamRuns(testContext, b.Key)
	if len(runs) != 1 || runs[0].ID != "r1" {
		t.Fatal("a run holding forgotten text must go", runs)
	}
}

func TestDreamRefusesARunWhenMemoryChangedMeanwhile(t *testing.T) {
	_, s, _ := testDB(t)
	b := seedBenchBot(t, s, "racer")
	dreamChat(t, s, b, sayings, "")
	d := &scriptedDream{answer: `{"add":[{"text":"Allergic to peanuts","quote":"I am allergic to peanuts","message":"m7"}],"update":[],"review":[],"append":[],"move_out":[]}`}
	propose := func(ctx context.Context, agent pa.Agent, system, material, schema string) ([]byte, error) {
		// The person saves a memory while the model is thinking.
		if _, err := s.Save(ctx, memoryWrite(b, 1, "meanwhile", "src", "Prefers tea")); err != nil {
			t.Fatal(err)
		}
		return d.propose(ctx, agent, system, material, schema)
	}
	out, _, err := app.DreamBot(testContext, app.CombineDreamStore(s, NewDreamStore(s)), propose, b.Key, app.DreamOptions{Now: dreamNow, Location: time.UTC, ID: "race"})
	if err != nil || out != app.DreamStale {
		t.Fatal(out, err)
	}
	if _, live, _, _ := NewDreamStore(s).DreamMemory(testContext, b.Key); len(live) != 1 || live[0].ID != "meanwhile" {
		t.Fatal("the person's write wins", live)
	}
}

func TestSaveDreamStateAfterDeleteBotDoesNotLeaveOrphanRow(t *testing.T) {
	db, s, _ := testDB(t)
	b := seedBenchBot(t, s, "deleted-dreamer")
	dreams := NewDreamStore(s)
	if err := dreams.SaveDreamState(testContext, b.Key, pa.DreamState{Day: "2026-07-02", ThroughSeq: 3}); err != nil {
		t.Fatalf("SaveDreamState before delete: %v", err)
	}
	if err := s.DeleteBot(testContext, b.Key); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	err := dreams.SaveDreamState(testContext, b.Key, pa.DreamState{Day: "2026-07-03", ThroughSeq: 5})
	if pa.Code(err) != pa.NotFound {
		t.Fatalf("SaveDreamState after DeleteBot = %v, want pa.NotFound", err)
	}
	var count int
	if err := db.QueryRowContext(testContext, `SELECT count(*) FROM project_assistant_bot_dream_state WHERE machine=? AND bot=?`, b.Key.MachineID, b.Key.BotID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 dream-state rows after DeleteBot, got %d", count)
	}
}
