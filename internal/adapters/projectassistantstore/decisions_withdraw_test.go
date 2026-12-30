package projectassistantstore

import (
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
