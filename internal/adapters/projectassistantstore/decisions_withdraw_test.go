package projectassistantstore

import (
	"encoding/json"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestHasExpiredWaitingDecisionFiltersOrphanAndNonExpiredOffers(t *testing.T) {
	e, _, current := viewFixture(t, 2, 0, false)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	futureOffer := rosterDecision(current, "decision-future", "Still open?", 2, now.Add(time.Hour))
	futureOffer.Decision.ExchangeID = "ex-future"
	expiredOffer := rosterDecision(current, "decision-expired", "Already expired?", 2, now.Add(-time.Minute))
	expiredOffer.Decision.ExchangeID = "ex-expired"
	noExpiryOffer := rosterDecision(current, "decision-no-expiry", "No expiry?", 2, time.Time{})
	noExpiryOffer.Decision.ExchangeID = "ex-no-expiry"
	e.Permissions = append(e.Permissions, futureOffer, expiredOffer, noExpiryOffer)

	_, s, _, _ := restoreViews(t, e)
	machine := e.Bot.Key.MachineID
	botID := e.Bot.Key.BotID

	cases := []struct {
		name       string
		exchangeID string
		want       bool
	}{
		{"orphan exchange without pending offer", "ex-orphan", false},
		{"future expiry", "ex-future", false},
		{"zero expiry", "ex-no-expiry", false},
		{"expired offer", "ex-expired", true},
	}
	for _, tc := range cases {
		got, err := hasExpiredWaitingDecision(testContext, s.db, machine, botID, tc.exchangeID, now)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRosterFrontierAdvancesOnCommit(t *testing.T) {
	db, s, _ := testDB(t)
	before, err := RosterFrontier(testContext, db, "machine")
	if err != nil {
		t.Fatal(err)
	}
	_ = ledgerBot(t, s)
	after, err := RosterFrontier(testContext, db, "machine")
	if err != nil {
		t.Fatal(err)
	}
	if after <= before {
		t.Fatalf("RosterFrontier did not advance after bot creation: before=%d after=%d", before, after)
	}
}

func TestLoadCurrentStateReadsHeadCurrentBindingAndActiveTurn(t *testing.T) {
	e, _, _ := viewFixture(t, 2, 0, false)
	if len(e.Bindings) == 0 || len(e.Turns) == 0 {
		t.Fatalf("viewFixture did not create bindings/turns: bindings=%d turns=%d", len(e.Bindings), len(e.Turns))
	}
	wantBinding := e.Bindings[len(e.Bindings)-1].Fence.BindingID
	wantTurn := e.Turns[len(e.Turns)-1].ID
	e.Conversation.BindingID = wantBinding
	e.Conversation.ActiveTurnID = wantTurn

	_, s, _, _ := restoreViews(t, e)
	got, err := LoadCurrentState(testContext, s.reader, e.Bot.Key)
	if err != nil {
		t.Fatalf("LoadCurrentState returned error: %v", err)
	}
	if got.Bot.Key != e.Bot.Key || got.Conversation.ID != e.Conversation.ID {
		t.Fatalf("unexpected head: bot=%+v conv=%+v", got.Bot.Key, got.Conversation.ID)
	}
	if got.Binding == nil || got.Binding.Fence.BindingID != wantBinding {
		t.Fatalf("unexpected binding: got=%+v want=%q", got.Binding, wantBinding)
	}
	if got.ActiveTurn == nil || got.ActiveTurn.ID != wantTurn {
		t.Fatalf("unexpected active turn: got=%+v want=%q", got.ActiveTurn, wantTurn)
	}

	if _, err := LoadCurrentState(testContext, s.reader, pa.BotKey{MachineID: e.Bot.Key.MachineID, BotID: "missing"}); pa.Code(err) != pa.NotFound {
		t.Fatalf("missing bot error = %v, want NotFound", err)
	}
	if _, err := LoadCurrentState(testContext, nil, e.Bot.Key); pa.Code(err) != pa.Disabled {
		t.Fatalf("nil db error = %v, want Disabled", err)
	}
}

func TestListBotHeadsExcludesBackgroundWorkersAndFiltersMachine(t *testing.T) {
	e, _, _ := viewFixture(t, 1, 0, false)
	db, s, _, _ := restoreViews(t, e)

	insertRaw := func(machine, botID string, owner *pa.BotKey) {
		t.Helper()
		b := e.Bot
		b.Key = pa.BotKey{MachineID: machine, BotID: botID}
		b.Name = "Bot " + botID
		c := e.Conversation
		c.ID = "conv-" + botID
		raw, err := json.Marshal(aggregate{
			Bot:             b,
			Conversation:    c,
			BackgroundOwner: owner,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(testContext, `INSERT INTO project_assistant_bots(machine,bot,version,data) VALUES(?,?,1,?)`, machine, botID, raw); err != nil {
			t.Fatalf("insert bot %s/%s: %v", machine, botID, err)
		}
	}

	owner := e.Bot.Key
	insertRaw(e.Bot.Key.MachineID, "bg-worker-1", &owner)
	insertRaw(e.Bot.Key.MachineID, "z-bot-2", nil)
	insertRaw("other-machine", "a-other-1", nil)

	// Paginated read for one machine excludes background workers and preserves order.
	page1, hasMore, err := ListBotHeads(testContext, s.reader, e.Bot.Key.MachineID, "", "", 1)
	if err != nil {
		t.Fatalf("ListBotHeads page 1: %v", err)
	}
	if len(page1) != 1 || !hasMore || page1[0].Key != e.Bot.Key {
		t.Fatalf("page 1 = (%+v, hasMore=%v), want (%+v, true)", page1, hasMore, e.Bot.Key)
	}
	page2, hasMore, err := ListBotHeads(testContext, s.reader, e.Bot.Key.MachineID, page1[0].Key.MachineID, page1[0].Key.BotID, 1)
	if err != nil {
		t.Fatalf("ListBotHeads page 2: %v", err)
	}
	if len(page2) != 1 || hasMore || page2[0].Key.BotID != "z-bot-2" {
		t.Fatalf("page 2 = (%+v, hasMore=%v), want (z-bot-2, false)", page2, hasMore)
	}

	// Empty machineID returns all non-background bots sorted by (machine, bot).
	all, hasMore, err := ListBotHeads(testContext, s.reader, "", "", "", 10)
	if err != nil {
		t.Fatalf("ListBotHeads all machines: %v", err)
	}
	if hasMore || len(all) != 3 {
		t.Fatalf("all = (%d bots, hasMore=%v), want (3, false)", len(all), hasMore)
	}
	if all[0].Key != e.Bot.Key || all[1].Key.BotID != "z-bot-2" || all[2].Key.MachineID != "other-machine" {
		t.Fatalf("unexpected ordering across machines: %+v, %+v, %+v", all[0].Key, all[1].Key, all[2].Key)
	}

	if _, _, err := ListBotHeads(testContext, nil, e.Bot.Key.MachineID, "", "", 10); pa.Code(err) != pa.Disabled {
		t.Fatalf("nil db error = %v, want Disabled", err)
	}
}
