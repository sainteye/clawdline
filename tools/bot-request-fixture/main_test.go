package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	paStore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	br "github.com/sainteye/clawdline/internal/domain/botrequest"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func testFixture(t *testing.T) (string, *store.Store, fixtureTarget) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clawdline-next-fixture")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	db := st.ProjectAssistantDatabase()
	if err := (paStore.Installer{}).Install(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	target := fixtureTarget{machine: "test-source", holder: "qa-primary", other: "qa-other", project: "test-project"}
	bots := paStore.New(db)
	for id, name := range map[string]string{target.holder: holderName, target.other: otherName, "normal": "正常的 Bot"} {
		bot := pa.Bot{
			Key: pa.BotKey{MachineID: target.machine, BotID: id}, Name: name, ConversationID: id + "-chat",
			Project:    pa.ProjectScope{MachineID: target.machine, ProjectID: target.project, CanonicalID: "test-scope", Kind: pa.PlaceProject},
			Appearance: pa.Appearance{Shape: pa.Blob, Color: pa.EntryColor}, Agent: pa.Codex, PermissionPolicy: pa.Ask,
			Instructions: pa.InstructionSnapshot{Revision: 1}, Version: 1, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		mutation := app.Mutation{
			Command: pa.Command{Key: bot.Key, Operation: pa.CreateOperation, IdempotencyKey: "test-create", ContentHash: fmt.Sprintf("%x", sha256.Sum256([]byte(id)))},
			Bot:     &bot, Conversation: &pa.Conversation{Key: bot.Key, ID: bot.ConversationID, Version: 1, MemoryRevision: 1},
			Receipt: pa.Receipt{ID: "test-create-" + id, State: pa.EffectDelivered, ResourceID: id},
		}
		if _, err := bots.Commit(t.Context(), mutation); err != nil {
			t.Fatal(err)
		}
	}
	return dir, st, target
}

func TestFixtureRefusesUnmarkedStateDirectory(t *testing.T) {
	parent := t.TempDir()
	stateDir := filepath.Join(parent, "clawdline-next")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := fixtureTarget{machine: "test-source", holder: "qa-primary", other: "qa-other"}
	assertRefusal := func(t *testing.T, path string) {
		t.Helper()
		for _, seed := range []bool{true, false} {
			err := runFixture(t.Context(), path, f, seed, false)
			if err == nil || !strings.Contains(err.Error(), "state directory must resolve to") {
				t.Fatalf("seed=%t, expected a state directory refusal before opening SQLite, got %v", seed, err)
			}
		}
	}
	t.Run("stable directory", func(t *testing.T) {
		assertRefusal(t, stateDir)
	})
	t.Run("fixture name pointing to stable directory", func(t *testing.T) {
		link := filepath.Join(parent, "clawdline-next-fixture")
		if err := os.Symlink(stateDir, link); err != nil {
			t.Skipf("cannot create a directory symlink: %v", err)
		}
		assertRefusal(t, link)
	})
}

func TestSeedAndClearOnlyTheExactFixture(t *testing.T) {
	dir, st, f := testFixture(t)
	ctx := t.Context()
	db := st.ProjectAssistantDatabase()

	// Same Bot, same Project, and even the fixture prefix cannot make a
	// different card an eligible deletion target.
	unrelatedID := f.prefix() + "unrelated"
	bystander, err := br.NewCard(unrelatedID, f.project, "", f.holder, br.Authority{MessageID: "real-origin"},
		br.CreateInput{Title: "應保留的交辦卡", Checklist: []string{"確認資料保留"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateBotRequest(ctx, bystander); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateBotRequest(ctx, store.BotRequestWrite{
		CardID: unrelatedID, Expected: 1, Actor: br.Actor{Person: true}, Key: "preserved-write", Now: time.Now(),
		Apply: func(c *br.Card) ([]br.Event, error) {
			return c.CheckEvents(br.Actor{Person: true}, []br.Mark{{Label: "確認資料保留", State: br.EntryDone}}, time.Now())
		},
	}); err != nil {
		t.Fatal(err)
	}
	before := readCardAndEvents(t, st, unrelatedID)
	if _, err := db.Exec(`INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data)
		VALUES(?,?,'Turns','unrelated-turn',1,?)`, f.machine, f.holder, []byte(`{"state":"succeeded"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO project_assistant_receipts(machine,bot,operation,command_key,receipt_id,data)
		VALUES(?,?,'send','unrelated-key','unrelated-receipt',?)`, f.machine, f.holder, []byte(`{"state":"accepted"}`)); err != nil {
		t.Fatal(err)
	}

	for _, phase := range []struct {
		name    string
		running bool
		want    map[string]string
	}{
		{"initial", false, map[string]string{"work-failed": "work_failed", "turn-unsettled": "turn_unsettled", "turn-and-work": "turn_and_work"}},
		{"running", true, map[string]string{}},
		{"reseed", false, map[string]string{"work-failed": "work_failed", "turn-unsettled": "turn_unsettled", "turn-and-work": "turn_and_work"}},
	} {
		t.Run(phase.name, func(t *testing.T) {
			if err := runFixture(t.Context(), dir, f, true, phase.running); err != nil {
				t.Fatal(err)
			}
			assertStalls(t, st, f, phase.want)
			assertChatSnapshot(t, st, f, phase.running)
		})
	}
	_, err = st.UpdateBotRequest(ctx, store.BotRequestWrite{
		CardID: f.prefix() + "work-failed", Expected: 1, Actor: br.Actor{Person: true}, Key: "fixture-write", Now: time.Now(),
		Apply: func(c *br.Card) ([]br.Event, error) {
			if err := c.Handoff(br.Actor{Person: true}, f.other, br.RoleReviewer, "驗收交棒"); err != nil {
				return nil, err
			}
			return []br.Event{{Kind: br.EventHanded}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := runFixture(ctx, dir, f, false, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, sample := range samples {
		if _, err := st.BotRequestCard(ctx, f.prefix()+sample.slug); !errors.Is(err, store.ErrNoBotRequest) {
			t.Fatalf("%s was not cleared: %v", sample.slug, err)
		}
	}
	if got := readCardAndEvents(t, st, unrelatedID); got != before {
		t.Fatalf("unrelated card changed:\nbefore %s\n after %s", before, got)
	}
	for _, check := range []struct {
		query string
		want  int
	}{
		{`SELECT count(*) FROM bot_request_checklist`, 1},
		{`SELECT count(*) FROM bot_request_receipts WHERE key='preserved-write'`, 1},
		{`SELECT count(*) FROM bot_request_receipts WHERE key='fixture-write'`, 0},
		{`SELECT count(*) FROM outbox WHERE kind='bot_request.handoff'`, 0},
		{`SELECT count(*) FROM project_assistant_bots`, 3},
		{`SELECT count(*) FROM project_assistant_bot_facts`, 1},
		{`SELECT count(*) FROM project_assistant_receipts WHERE operation='send'`, 1},
	} {
		var got int
		if err := db.QueryRowContext(ctx, check.query).Scan(&got); err != nil || got != check.want {
			t.Errorf("%s: got %d, %v; want %d", check.query, got, err, check.want)
		}
	}
}

func assertChatSnapshot(t *testing.T, st *store.Store, f fixtureTarget, running bool) {
	t.Helper()
	views, err := paStore.NewReadViews(st.ProjectAssistantReader())
	if err != nil {
		t.Fatal(err)
	}
	view, err := views.Read(t.Context(), app.ReadViewQuery{
		Request: pa.ReadViewRequest{Key: pa.BotKey{MachineID: f.machine, BotID: f.holder},
			ConversationID: f.holder + "-chat", Mode: pa.ReadViewSnapshot, PageSize: 20},
		AuthorizationBinding: "synthetic/account/project", ByteLimit: cloudops.ReadPlaintextBytesLimit, CursorByteLimit: pa.MaxReadViewCursorBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := 1
	if running {
		want++
	}
	if view.Snapshot == nil || len(view.Snapshot.PendingTurns) != want || len(view.Snapshot.QueuedMessages) != want {
		t.Fatalf("snapshot = %+v; want %d pending turns with notices", view.Snapshot, want)
	}
}

func TestFixtureRefusesNonTestBotAndRollsBackOnCardCollision(t *testing.T) {
	dir, st, f := testFixture(t)
	ctx := t.Context()
	if err := runFixture(ctx, dir, f, true, false); err != nil {
		t.Fatal(err)
	}
	db := st.ProjectAssistantDatabase()
	id := f.prefix() + "other-holder"
	if _, err := db.Exec("UPDATE bot_request_cards SET authorities='[]' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	before := readCardAndEvents(t, st, id)
	for _, seed := range []bool{false, true} {
		err := runFixture(ctx, dir, f, seed, false)
		if err == nil || !strings.Contains(err.Error(), "fixture ownership marker") {
			t.Fatalf("seed=%v accepted a foreign card: %v", seed, err)
		}
		if got := readCardAndEvents(t, st, id); got != before {
			t.Fatalf("seed=%v changed colliding card: %s", seed, got)
		}
		for _, sample := range samples {
			readCardAndEvents(t, st, f.prefix()+sample.slug)
		}
	}
	f.holder = "normal"
	if err := runFixture(ctx, dir, f, true, false); err == nil || !strings.Contains(err.Error(), "dedicated test Bot named") {
		t.Fatalf("non-test Bot accepted: %v", err)
	}
}

func assertStalls(t *testing.T, st *store.Store, f fixtureTarget, want map[string]string) {
	t.Helper()
	ctx := t.Context()
	var holds []paStore.BotRequestHold
	var count, waiting, other int
	for _, sample := range samples {
		card, err := st.BotRequestCard(ctx, f.prefix()+sample.slug)
		if err != nil {
			t.Fatal(err)
		}
		if card.Baton.Bot == f.holder {
			count++
		} else if card.Baton.Bot == f.other {
			other++
		}
		done, total := card.Progress()
		if total != 3 || (sample.slug == "work-failed" && done != 1) {
			t.Errorf("%s progress %d/%d", sample.slug, done, total)
		}
		if card.ProgressState() == br.ProgressWaiting {
			waiting++
		} else {
			holds = append(holds, paStore.BotRequestHold{CardID: card.ID, Bot: card.Baton.Bot})
		}
	}
	stalls, err := paStore.New(st.ProjectAssistantReader()).BotRequestStalls(ctx, f.machine, holds)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string)
	for id, reason := range stalls {
		got[strings.TrimPrefix(id, f.prefix())] = reason
	}
	if count != 7 || waiting != 1 || other != 1 || !maps.Equal(got, want) {
		t.Fatalf("held=%d waiting=%d other=%d stalled=%v; want 7/1/1/%v", count, waiting, other, got, want)
	}
}

func readCardAndEvents(t *testing.T, st *store.Store, id string) string {
	t.Helper()
	card, err := st.BotRequestCard(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	events, err := st.BotRequestEvents(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]any{card, events})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
