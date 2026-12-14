package sessions

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestProviderCapacityBlockOverridesReceiptsWithoutInventingAMenu(t *testing.T) {
	s := &sessionCore{}
	item := session.Session{ID: "%3", Assistant: session.AssistantCodex,
		State: session.StateIdle, Evidence: session.EvidenceScreen,
		Activity: session.Activity{ProviderBlock: session.ProviderBlockModelCapacity}}
	for _, err := range []error{nil, errors.New("records unavailable")} {
		row := rowJSON(t, s.sessionRow(rowInput{item: item, ownErr: err}))
		if row["provider_block"] != "model_capacity" || row["work_state"] != "waiting_you" || row["work_person_needed"] != true || row["state"] != "idle" {
			t.Fatalf("capacity row = %+v", row)
		}
		for _, field := range []string{"menu", "disposition", "screen_reading"} {
			if _, ok := row[field]; ok {
				t.Fatalf("capacity invented %s", field)
			}
		}
	}
	item.Activity.ProviderBlock = ""
	row := rowJSON(t, s.sessionRow(rowInput{item: item}))
	if _, ok := row["provider_block"]; ok || row["work_person_needed"] == true || row["work_state"] == "waiting_you" {
		t.Fatalf("recovered row retained a capacity block: %+v", row)
	}
}

func TestSignInBlockAsksForThePerson(t *testing.T) {
	s := &sessionCore{}
	item := session.Session{ID: "%4", Assistant: session.AssistantClaude, State: session.StateIdle,
		Evidence: session.EvidenceScreen, Activity: session.Activity{ProviderBlock: session.ProviderBlockSignInRequired}}
	row := rowJSON(t, s.sessionRow(rowInput{item: item}))
	if row["provider_block"] != "sign_in_required" || row["work_state"] != "waiting_you" || row["work_person_needed"] != true {
		t.Fatalf("sign-in row = %+v", row)
	}
}

// rowJSON is a whole row as it is sent, the shadowed menu included.
func rowJSON(t *testing.T, row daemonports.SessionRowWire) map[string]any {
	t.Helper()
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A waiting row says whether this reading had its screen, so the card can tell
// a terminal that is not answering from a dialog nothing recognised; and a
// menu put together from the transcript says so, without a caret.
func TestAWaitingRowSaysWhetherItsScreenWasRead(t *testing.T) {
	s := &sessionCore{}
	item := session.Session{ID: "w0t0p0", Backend: session.BackendITerm, Assistant: session.AssistantClaude,
		State: session.StateWaiting, Evidence: session.EvidenceRegistry, Screen: session.ScreenUnavailable}
	row := rowJSON(t, s.sessionRow(rowInput{item: item}))
	if row["screen_reading"] != "unavailable" {
		t.Fatalf("screen_reading = %v", row["screen_reading"])
	}
	if _, ok := row["menu"]; ok {
		t.Fatalf("menu = %v on a row without one", row["menu"])
	}

	asked := []session.AskedQuestion{{Text: "q", Options: []session.AskedOption{{Label: "a"}, {Label: "b"}}}}
	menu, _ := session.MenuFromTranscript(asked)
	item.Menu = &menu
	row = rowJSON(t, s.sessionRow(rowInput{item: item}))
	m, _ := row["menu"].(map[string]any)
	if m == nil || m["source"] != "transcript" || m["selected"] != nil || len(m["options"].([]any)) != 4 {
		t.Fatalf("menu = %v", row["menu"])
	}

	item.Menu, item.Screen = nil, session.ScreenRead
	if got := rowJSON(t, s.sessionRow(rowInput{item: item}))["screen_reading"]; got != "read" {
		t.Fatalf("screen_reading = %v, want read", got)
	}

	// Only a waiting row carries it: a working or idle row's screen comes and
	// goes with the terminal's health, and nothing on the card reads it there.
	item.State = session.StateWorking
	if got, ok := rowJSON(t, s.sessionRow(rowInput{item: item}))["screen_reading"]; ok {
		t.Fatalf("screen_reading = %v on a working row", got)
	}
}
