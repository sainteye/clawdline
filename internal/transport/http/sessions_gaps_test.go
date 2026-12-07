package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// oneBlindWindow is this Mac on 2026-09-20: iTerm2 listed eleven sessions and
// would not describe a twelfth window, tmux listed every pane it has, and the
// process table read cleanly.
func oneBlindWindow() session.Inventory {
	return session.Inventory{
		Provenance: "merged",
		ObservedAt: time.Now(),
		Complete:   false,
		Sources:    map[string]bool{"ps": true, "tmux": true, "iterm": false},
		Notes:      []string{"iTerm2 apple event failed: exit status 1"},
		Gaps: []session.Gap{{Source: "iterm", Scope: "window", ID: "27898",
			Detail: "iTerm2 window 27898 would not list its tabs (tabs() answered null)"}},
		Sessions: []session.Session{
			{ID: "%8", TTY: "ttys008", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
				State: session.StateIdle, PID: 4242, ConversationID: "conv-tmux"},
			{ID: "7A5C0000-0000-4000-8000-000000000009", TTY: "ttys015", Backend: session.BackendITerm,
				Assistant: session.AssistantClaude, State: session.StateIdle, PID: 4243, ConversationID: "conv-iterm"},
		},
	}
}

func gapServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Server{store: st, broker: &orchestrator.Broker{Store: st, Dir: dir},
		inventory: app.Inventory{}}
	bindFixtureProjects(s, &icon.Registry{})
	return s
}

// One window iTerm2 will not describe must not put every row on the machine
// beyond anybody's reach.
//
// What the person saw before this: thirteen rows, every one `unknown` with
// `session_inventory_stale`, ten of them tmux panes that iTerm2 has never
// listed. The reason it was drawn on all of them is that closeability was
// handed the AND over every source; it is now handed the completeness of the
// source that lists the row (D05 ③).
func TestAWindowITermCannotReadDoesNotMakeEveryRowUnknown(t *testing.T) {
	s := gapServer(t)
	snap := s.sessionsPayloadFrom(context.Background(), oneBlindWindow())
	if len(snap.Sessions) != 2 {
		t.Fatalf("the payload carried %d rows", len(snap.Sessions))
	}
	stale := func(id string) bool {
		for _, row := range snap.Sessions {
			if row.ID != id {
				continue
			}
			for _, reason := range row.Closeability.Reasons {
				if reason.Code == "session_inventory_stale" {
					return true
				}
			}
		}
		return false
	}
	if stale("%8") {
		t.Error("a tmux pane tmux listed completely reads as a stale inventory because of an iTerm2 window")
	}
	if !stale("7A5C0000-0000-4000-8000-000000000009") {
		t.Error("an iTerm2 row does not say its own source could not be read")
	}
}

func TestAProcessOnlyRowStaysCurrentWhenITermFails(t *testing.T) {
	s := gapServer(t)
	inv := oneBlindWindow()
	inv.Sessions = []session.Session{{ID: "ttys011", TTY: "ttys011", Backend: session.BackendITerm,
		Assistant: session.AssistantClaude, PID: 4244, State: session.StateUnknown}}
	snap := s.sessionsPayloadFrom(context.Background(), inv)
	if len(snap.Sessions) != 1 {
		t.Fatalf("rows = %d", len(snap.Sessions))
	}
	row := snap.Sessions[0]
	if row.Source == nil || row.Source.Provenance != "ps" || row.Source.Freshness != "current" {
		t.Fatalf("process source = %+v", row.Source)
	}
	for _, reason := range row.Closeability.Reasons {
		if reason.Code == "session_inventory_stale" {
			t.Fatalf("iTerm failure contaminated process closeability: %+v", row.Closeability)
		}
	}
}

func TestSessionDirectTodoAppearsAndClearsInCloseEvidence(t *testing.T) {
	s := gapServer(t)
	ctx := context.Background()
	rows, err := s.workV2().CreateSessionTodos(ctx, app.NewSessionTodosV2{
		SessionID: "conv-tmux", Texts: []string{"finish the work"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hasTodo := func() bool {
		for _, row := range s.sessionsPayloadFrom(ctx, oneBlindWindow()).Sessions {
			if row.ID != "%8" {
				continue
			}
			for _, reason := range row.Closeability.Reasons {
				if reason.Code == "session_todo_open" && reason.SubjectID == rows[0].ID {
					return true
				}
			}
		}
		return false
	}
	if !hasTodo() {
		t.Fatal("an open Session to-do did not reach closeability")
	}
	if _, err := s.workV2().CompleteDirectTodo(ctx, rows[0].ID, "conv-tmux", "conv-tmux", false, nil); err != nil {
		t.Fatal(err)
	}
	if hasTodo() {
		t.Fatal("the completed to-do still blocks closing")
	}
}

// And the window is on the wire, so the person can see what is in the way
// instead of asking iTerm2 by hand.
func TestTheSnapshotSaysWhichWindowWouldNotOpen(t *testing.T) {
	s := gapServer(t)
	snap := s.sessionsPayloadFrom(context.Background(), oneBlindWindow())
	var seen bool
	for _, src := range snap.Scan.Sources {
		if src.Source != "iterm" {
			if len(src.Gaps) != 0 {
				t.Errorf("%s carries another source's gaps: %+v", src.Source, src.Gaps)
			}
			continue
		}
		seen = true
		if len(src.Gaps) != 1 || src.Gaps[0].ID != "27898" || src.Gaps[0].Sealed {
			t.Fatalf("iterm's gaps: %+v", src.Gaps)
		}
		if !strings.Contains(src.Gaps[0].Detail, "tabs()") {
			t.Errorf("the gap does not say what was asked: %q", src.Gaps[0].Detail)
		}
	}
	if !seen {
		t.Fatal("no iterm source on the snapshot")
	}
}

func TestTheSnapshotCarriesAWholeSourceFailureReason(t *testing.T) {
	s := gapServer(t)
	snap := s.sessionsPayloadFrom(context.Background(), oneBlindWindow())
	if len(snap.Scan.Notes) != 1 || !strings.Contains(snap.Scan.Notes[0], "apple event failed") {
		t.Fatalf("scan notes = %v", snap.Scan.Notes)
	}
}

func TestSnapshotCarriesBatchAndRowReadingAge(t *testing.T) {
	s := gapServer(t)
	inv := oneBlindWindow()
	observed := time.Unix(1_000_000, 0)
	inv.Observation = session.Observation{
		ObservedAt: observed, Provenance: "merged", Freshness: session.FreshnessUnverified,
	}
	inv.Sessions[0].Observation = session.Observation{
		ObservedAt: observed.Add(time.Minute), Provenance: "tmux", Freshness: session.FreshnessCurrent,
	}
	inv.Sessions[1].Observation = session.Observation{
		ObservedAt: observed, Provenance: "iterm", Freshness: session.FreshnessUnverified,
	}

	snap := s.sessionsPayloadFrom(context.Background(), inv)
	if snap.Scan.Source == nil || snap.Scan.Source.Freshness != "unverified" || snap.Scan.Source.ObservedAt != observed.Unix() {
		t.Fatalf("batch source = %+v", snap.Scan.Source)
	}
	byID := map[string]sessionRowWire{}
	for _, row := range snap.Sessions {
		byID[row.ID] = row
	}
	if got := byID["%8"].Source; got == nil || got.Freshness != "current" || got.Provenance != "tmux" {
		t.Fatalf("tmux source = %+v", got)
	}
	if got := byID["7A5C0000-0000-4000-8000-000000000009"].Source; got == nil ||
		got.Freshness != "unverified" || got.ObservedAt != observed.Unix() {
		t.Fatalf("iTerm source = %+v", got)
	}
}
