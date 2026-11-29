package http

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// botRootFor stores a Bot-opened Root Assignment whose executor is the
// pane's current process, as the broker records one it briefed.
func botRootFor(t *testing.T, s *Server, p *pane, terminal, id string) orchestrator.RootAssignment {
	t.Helper()
	start := ownrecords.ProcessStart(p.s.PID)
	if start.IsZero() {
		t.Fatal("the test process has no readable start time")
	}
	a := orchestrator.RootAssignment{ID: id, RequestID: "request-" + id, Assistant: string(p.s.Assistant), Label: "Integrate",
		State: orchestrator.AssignmentBriefed, Ownership: "independent_root", CreatedAt: start.Unix() - 5,
		BriefedAt: start.Unix() + 1,
		BotOwner: &orchestrator.RootBotOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "machine", BotID: "atlas"},
			ConversationID: "bot-chat"}, BotName: "Atlas"}}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	// The executor carries unexported launch fields, so it is written as
	// the stored JSON shape.
	var record map[string]any
	_ = json.Unmarshal(raw, &record)
	record["executor"] = map[string]any{"terminal_id": terminal, "backend": string(p.s.Backend), "opened_at": start.Unix() - 5}
	raw, _ = json.Marshal(record)
	now := time.Now()
	if err := s.broker.Store.CreateOpened(t.Context(), store.TableRootAssignments,
		store.Opened{ID: id, State: a.State, Record: raw, CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.broker.RootAssignmentByID(t.Context(), id)
	if err != nil || got.Executor == nil {
		t.Fatalf("stored Root = %+v %v", got, err)
	}
	return got
}

func botRootRefusal(err error) string {
	var r *orchestrator.BotRootCloseRefusal
	if errors.As(err, &r) {
		return r.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// A Bot closes the Session of a Root it opened through the ordinary agent
// close: never while it works, never a terminal that now runs another Root,
// and the close leaves the Root Assignment's closure receipt.
func TestABotClosesItsRootOnlyWhenTheAuditSaysSafe(t *testing.T) {
	s, target, _ := sessionItemServer(t)
	target.s.PID = os.Getpid()
	s.broker.Live = func(context.Context) []session.Session { return []session.Session{target.s} }
	a := botRootFor(t, s, target, target.s.ID, "40000000-0000-4000-8000-000000000001")
	other := botRootFor(t, s, target, "pane-9", "40000000-0000-4000-8000-000000000002")

	if code := botRootRefusal(s.closeBotRoot(t.Context(), other)); code != "session_not_found" && code != "close_inventory_unavailable" {
		t.Fatalf("a Root whose Session is gone = %q", code)
	}
	wrong := a
	wrong.ID = other.ID
	if code := botRootRefusal(s.closeBotRoot(t.Context(), wrong)); code != "session_not_found" {
		t.Fatalf("another Root's id on this pane = %q, want session_not_found", code)
	}
	target.s.State, target.screen = session.StateWorking, "✻ Working…"
	if code := botRootRefusal(s.closeBotRoot(t.Context(), a)); code != "close_blocked" {
		t.Fatalf("a working Root = %q, want close_blocked", code)
	}
	if target.closeCalls != 0 {
		t.Fatal("a refused Bot close closed the Session")
	}
	target.s.State, target.screen = session.StateIdle, ""
	if err := s.closeBotRoot(t.Context(), a); err != nil {
		t.Fatalf("safe Bot close = %v", err)
	}
	if target.closeCalls != 1 {
		t.Fatalf("close calls = %d, want 1", target.closeCalls)
	}
	stored, err := s.broker.RootAssignmentByID(t.Context(), a.ID)
	if err != nil || stored.Closure == nil || stored.Closure.Forced || stored.Closure.TerminalID != target.s.ID {
		t.Fatalf("closure receipt = %+v %v", stored.Closure, err)
	}
}
