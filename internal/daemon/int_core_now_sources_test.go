package daemon

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/contract"
)

// Three readings, each saying what it is worth (work-system-review §5.2, W4).
//
// They were written for the console's "now" page, which was retired on
// 2026-09-26 when the v2 Board replaced it. The words stay because they are the
// wire's, not the page's: a reader that could not read a source must never be
// handed `0`, and it can only print the word the daemon gave it. Before this,
// the daemon had three words and all three answered "did the reading happen" —
// so *read in full and possibly already wrong* had no spelling at all and came
// out as `current`.
//
// Each test here has the control that makes it red (DG-8): the neighbouring
// case that must keep the ordinary word.

// A task list says the retired Swift app's store was not read, and that its
// own list is whole: `disabled` beside `current`. The retired store is no
// longer read at all (docs/cutover.md §7), so neither word may depend on
// what is under ~/.config/clawdline. `missing` is the deliberate absence: this
// route refuses rather than answering with an empty list.
func TestTheTaskListNamesTheRetiredStoreDisabledAndItsOwnListCurrent(t *testing.T) {
	s := intSessNew(t)
	_, machine := intSessCredentials(t, s)
	rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, "/v1/orchestrator/tasks", "", "", machine, ""))
	var list contract.TaskList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("tasks: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if list.Store != contract.StoreReadingDisabled {
		t.Errorf("store %q, want disabled", list.Store)
	}
	if list.Source.Freshness != contract.SourceFreshnessCurrent {
		t.Errorf("freshness %q, want current", list.Source.Freshness)
	}
	if list.Source.ObservedAt != list.At || list.Source.Provenance != "broker" {
		t.Errorf("source %+v does not name itself at the list's time %d", list.Source, list.At)
	}
}

// A machine with no task at all answers an empty list, not a missing one:
// the schema's `tasks` is an array, and the first page is copied out of the
// shared cache on its way to the wire.
func TestAnEmptyTaskListIsAnArray(t *testing.T) {
	s := intSessNew(t)
	_, machine := intSessCredentials(t, s)
	for _, target := range []string{"/v1/orchestrator/tasks", "/v1/orchestrator/tasks?limit=10"} {
		rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, target, "", "", machine, ""))
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", target, rec.Code, rec.Body)
		}
		if string(body["tasks"]) != "[]" {
			t.Errorf("%s: tasks %s, want []", target, body["tasks"])
		}
	}
}

// The proposal and decision routes answer with that word on them.
//
// A field a reader is written against and the route does not send is found by
// something breaking on a phone, which is the worst place to find it.
func TestTheWaitingRoutesCarryTheirFreshness(t *testing.T) {
	s := intSessNew(t)
	local, _ := intSessCredentials(t, s)
	for _, path := range []string{"/v1/work/proposals", "/v1/work/decisions"} {
		rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, path, "", local, "", ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var body struct {
			Source *contract.BearingsSource `json:"source"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if body.Source == nil {
			t.Fatalf("%s says nothing about what its answer is worth: %s", path, rec.Body)
		}
		if body.Source.Freshness == "" {
			t.Fatalf("%s: an empty freshness is a fifth word: %s", path, rec.Body)
		}
		// An empty board with no sweep is not a board with nothing waiting.
		if !strings.Contains(rec.Body.String(), `"freshness":"unverified"`) {
			t.Fatalf("%s: a stopped clock reads as settled: %s", path, rec.Body)
		}
	}
}

// What the branch held reaches the ledger's own rows, not only a task's record.
//
// "Delivered, not recorded" is read from this route, and the difference
// between a row whose branch carries a delivery and one whose branch carried
// nothing is the difference between work waiting to be merged and work that was
// never committed. Those want opposite actions from the person reading them.
func TestTheLedgerRowSaysWhatItsBranchHeld(t *testing.T) {
	row := contract.BrokerPendingLanding{
		ID:         "t1",
		Settlement: contract.BrokerLandingSettlement(brokerstate.SettlementEmpty),
	}
	body, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"settlement":"branch_empty"`) {
		t.Fatalf("a ledger row that does not say what its branch held: %s", body)
	}
	// Nobody asked: a task with no branch of its own. Absent, never a value
	// that reads as an answer.
	bare, err := json.Marshal(contract.BrokerPendingLanding{ID: "t2"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bare), "settlement") {
		t.Fatalf("a row nobody asked about still carries a settlement: %s", bare)
	}
}
