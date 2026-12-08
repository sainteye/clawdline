package daemon

import ()

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// sourceHost is one terminal source answering a fixed reading. Only
// Inventory is called on it: the inventory reads it, nothing acts through it.
type intSessSourceHost struct {
	ports.TerminalHost
	inv session.Inventory
}

func (h intSessSourceHost) Inventory(context.Context) (session.Inventory, error) { return h.inv, nil }

// withITermOff adds a complete, empty tmux listing and an iTerm2 the person
// turned off (`iterm_scan=false`, D71) to the server's inventory.
func intSessWithITermOff(s *Server) {
	s.Inventory().Terminals = append(s.Inventory().Terminals,
		intSessSourceHost{inv: session.Inventory{Provenance: "tmux", Complete: true}},
		intSessSourceHost{inv: session.Inventory{Provenance: "iterm", Disabled: "setting",
			Notes: []string{"iTerm2 scanning is turned off"}}})
}

// A tmux pane tmux listed completely is gone whatever iTerm2's setting is;
// an iTerm2 session is not provably gone while iTerm2 is not read.
func TestIntSessACloseOfAGoneTmuxPaneSaysSoWhileITermIsOff(t *testing.T) {
	s, _ := intSessOwnTodoServer(t)
	intSessWithITermOff(s)
	status, code, _ := intSessAgentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/%2599/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004"}`)
	if status != http.StatusNotFound || code != "session_not_found" {
		t.Fatalf("gone tmux pane with iTerm2 off: %d %s", status, code)
	}
	status, code, _ = intSessAgentCloseCode(t, s, http.MethodPost,
		"/v1/work/v2/agent/sessions/AAAAAAAA-0000-4000-8000-000000000001/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004"}`)
	if status != http.StatusConflict || code != "close_inventory_unavailable" {
		t.Fatalf("unseen iTerm2 session with iTerm2 off: %d %s", status, code)
	}
}

// The landings list's Sessions source is current when every source that was
// asked answered, and a source nobody asked does not make it stale.
func TestIntSessLandingSessionsAreCurrentWhileITermIsOff(t *testing.T) {
	s, _ := intSessOwnTodoServer(t)
	intSessWithITermOff(s)
	rec := httptest.NewRecorder()
	s.intSessBrokerRoute(rec, httptest.NewRequest(http.MethodGet, "/v1/orchestrator/landings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("landings: %d %s", rec.Code, rec.Body)
	}
	var out contract.BrokerLandingList
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Sources.Sessions.Freshness != contract.SourceFreshnessCurrent {
		t.Fatalf("sessions freshness with iTerm2 off: %s", out.Sources.Sessions.Freshness)
	}
}

func TestIntSessCloudListIsCompleteForEnabledSourcesWhileITermIsOff(t *testing.T) {
	s, _ := intSessOwnTodoServer(t)
	intSessWithITermOff(s)
	rec := httptest.NewRecorder()
	serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, "/v1/sessions?parts=list", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("machine list: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Complete bool `json:"complete"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.Complete {
		t.Fatalf("the machine list should cover every enabled source: %v %s", err, rec.Body)
	}
}

func TestIntSessCloudListStaysPartialWhenAnEnabledSourceFails(t *testing.T) {
	s, _ := intSessOwnTodoServer(t)
	s.Inventory().Terminals = append(s.Inventory().Terminals,
		intSessSourceHost{inv: session.Inventory{Provenance: "tmux", Complete: false}})
	rec := httptest.NewRecorder()
	serveSessionList(s, rec, httptest.NewRequest(http.MethodGet, "/v1/sessions?parts=list", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("machine list: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Complete bool `json:"complete"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Complete {
		t.Fatalf("a failed enabled source must leave the list partial: %v %s", err, rec.Body)
	}
}
