package orchestratorhttp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
)

// What the delivery branch held when the task ended reaches the wire, under
// the name the contract gives it.
//
// It has to: the whole point of keeping it is that somebody other than the
// broker — a root reading `/inflight`, a person reading the console — can see
// that a row owes a landing nothing could ever prove. A fact only the store
// holds answers nobody's question.
func TestTheWireCarriesWhatTheBranchHeld(t *testing.T) {
	for _, settlement := range []brokerstate.LandingSettlement{
		brokerstate.SettlementEmpty,
		brokerstate.SettlementCarried,
		brokerstate.SettlementUnreadable,
	} {
		l := &brokerstate.Landing{State: model.LandingPending, Settlement: settlement}
		body, err := json.Marshal(brokerLanding(l, model.ObligationLive))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"settlement":"`+string(settlement)+`"`) {
			t.Errorf("the wire does not carry %q: %s", settlement, body)
		}
	}

	// A task with no branch of its own was asked nothing, and absent is how
	// "nobody asked" is spelled — never a value that reads as an answer.
	body, err := json.Marshal(brokerLanding(&brokerstate.Landing{State: model.LandingPending}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "settlement") {
		t.Errorf("a landing nobody asked about still carries a settlement: %s", body)
	}
}

func TestAnIncorporatedLandingNamesItsCarrierOnTheWire(t *testing.T) {
	l := &brokerstate.Landing{State: model.LandingIncorporated, Target: "main", Commit: "carrier-commit",
		CarrierTask: "carrier-task", DeliveryHead: "original-delivery"}
	body, err := json.Marshal(brokerLanding(l, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"state":"incorporated"`, `"carrier_task":"carrier-task"`,
		`"commit":"carrier-commit"`, `"delivery_head":"original-delivery"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("wire %s does not contain %s", body, want)
		}
	}
}

// The landing ledger answers for itself, and no longer borrows the task
// records' word.
//
// This is §1.3's correction made into code. The coordinator was accused of
// ignoring a `stale` that was sitting in front of it; what it was actually
// doing was reporting, honestly, a state it had no word for — `Sources.Landings`
// was literally `src(b.TasksFresh, …)`, the task reading's word under the
// landing ledger's name. The records were readable, so it said `current`, and
// nineteen rows nobody could check were drawn as nineteen rows that had not
// landed yet.
func TestTheLandingLedgerAnswersForItself(t *testing.T) {
	pending := func(target string, settlement brokerstate.LandingSettlement) beatsvc.PendingLanding {
		return beatsvc.PendingLanding{Record: brokerstate.Record{
			Landing: &brokerstate.Landing{State: model.LandingPending, Target: target, Settlement: settlement},
		}}
	}
	checkable := pending("master", brokerstate.SettlementCarried)
	nameless := pending("", brokerstate.SettlementCarried)
	unreadable := pending("master", brokerstate.SettlementUnreadable)

	cases := []struct {
		name string
		rows []beatsvc.PendingLanding
		want contract.SourceFreshness
	}{
		// The control, and the reason this is not simply "always unverified":
		// a ledger whose every row names a target is a ledger that can be
		// checked, and saying otherwise would make the word mean nothing.
		{"nothing owed", nil, contract.SourceFreshnessCurrent},
		{"every row names a target", []beatsvc.PendingLanding{checkable, checkable},
			contract.SourceFreshnessCurrent},
		{"one row names none", []beatsvc.PendingLanding{checkable, nameless},
			contract.SourceFreshnessUnverified},
		{"one row's branch could not be read", []beatsvc.PendingLanding{checkable, unreadable},
			contract.SourceFreshnessUnverified},
	}
	for _, c := range cases {
		if got := landingsFreshness(c.rows); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
