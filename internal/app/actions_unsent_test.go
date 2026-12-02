package app

import (
	"context"
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// failingHost is one tmux pane whose every send fails the way it is told to.
type failingHost struct {
	*overlapHost
	fail error
}

func (h *failingHost) Send(context.Context, session.Session, string) error { return h.fail }

type stateHost struct {
	*overlapHost
	state session.State
}

type reboundWorkHost struct {
	*overlapHost
	first session.Session
	reads int
}

func (h *reboundWorkHost) Inventory(context.Context) (session.Inventory, error) {
	r := h.first
	if h.reads > 0 {
		r.ConversationID = "replacement"
	}
	h.reads++
	return session.Inventory{Complete: true, Provenance: "tmux", Sessions: []session.Session{r}}, nil
}

func TestBoundWorkRefusesATerminalReboundBeforeTheWrite(t *testing.T) {
	target := session.Session{ID: "%1", TTY: "tty1", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "original", State: session.StateIdle}
	host := &reboundWorkHost{overlapHost: newOverlapHost("%1"), first: target}
	a := Actions{Inventory: Inventory{Terminals: []ports.TerminalHost{host}}, Terminals: []ports.TerminalHost{host}}
	var unsent terminal.Unsent
	if err := a.SendBoundWork(t.Context(), target, "Correction", func(context.Context, session.Session) error { return nil }); !errors.As(err, &unsent) {
		t.Fatalf("send returned %v", err)
	}
	if host.reads < 2 || host.total.Load() != 0 {
		t.Fatalf("reads=%d sends=%d", host.reads, host.total.Load())
	}
}

type beforeWriteErr struct {
	code string
	busy bool
}

func (e beforeWriteErr) Error() string         { return e.code }
func (e beforeWriteErr) BeforeWrite() bool     { return true }
func (e beforeWriteErr) BusyBeforeWrite() bool { return e.busy }

type ownedBoundWorkHost struct {
	*overlapHost
	row  session.Session
	fail error
}

func (h *ownedBoundWorkHost) Name() string { return string(session.BackendOwned) }

func (h *ownedBoundWorkHost) Inventory(context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Provenance: "owned", Sessions: []session.Session{h.row}}, nil
}

func (h *ownedBoundWorkHost) SendBoundProtocol(_ context.Context, _ session.Session, _ string, before func() error) error {
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	return h.fail
}

func TestBoundOwnedWorkBeforeWriteErrorsReportUnsent(t *testing.T) {
	row := session.Session{
		ID: "owned:acp:test-1", Backend: session.BackendOwned, Binding: session.BindingProtocol,
		Assistant: session.AssistantAntigravity, ConversationID: "conv-1", State: session.StateIdle,
	}
	for _, tc := range []struct {
		name string
		err  error
		busy bool
	}{
		{name: "closed before write", err: beforeWriteErr{code: "closed"}},
		{name: "busy before write", err: beforeWriteErr{code: "busy", busy: true}, busy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &ownedBoundWorkHost{overlapHost: newOverlapHost(row.ID), row: row, fail: tc.err}
			a := Actions{Inventory: Inventory{Terminals: []ports.TerminalHost{host}}, Terminals: []ports.TerminalHost{host}}
			err := a.SendBoundWork(t.Context(), row, "round 2", func(context.Context, session.Session) error { return nil })
			var unsent terminal.Unsent
			if !errors.As(err, &unsent) {
				t.Fatalf("BeforeWrite error %v was not marked terminal.Unsent", err)
			}
			var busy interface{ BusyBeforeWrite() bool }
			if tc.busy && (!errors.As(err, &busy) || !busy.BusyBeforeWrite()) {
				t.Fatalf("BusyBeforeWrite was lost from %v", err)
			}
		})
	}
}

func (h *stateHost) Inventory(context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Provenance: "tmux", Sessions: []session.Session{{
		ID: "%1", TTY: "tty1", Backend: session.BackendTmux, Assistant: session.AssistantClaude, State: h.state,
	}}}, nil
}

// A caller that types — the broker's briefing — decides whether to type the
// same line again on one question: did anything reach the terminal? Send knows
// which of its refusals came before the first byte, and says so as
// terminal.Unsent; a failure inside the terminal's own write keeps the
// terminal's typed error, so a write that failed part way is never mistaken
// for one that sent nothing (the review of e54e338, F2).
func TestSendSaysWhichOfItsRefusalsSentNothing(t *testing.T) {
	ctx := context.Background()
	send := func(fail error, id, text string) error {
		host := &failingHost{overlapHost: newOverlapHost("%1"), fail: fail}
		a := Actions{
			Inventory: Inventory{Terminals: []ports.TerminalHost{host}},
			Terminals: []ports.TerminalHost{host},
		}
		_, err := a.Send(ctx, id, text)
		return err
	}
	var unsent terminal.Unsent
	for name, err := range map[string]error{
		"not found":     send(nil, "%9", "line"),
		"empty":         send(nil, "%1", ""),
		"terminal said": send(terminal.Unsent{Why: "That session is gone"}, "%1", "line"),
	} {
		if !errors.As(err, &unsent) {
			t.Errorf("%s: %v does not say that nothing was sent", name, err)
		}
	}
	err := send(terminal.Failure{Message: "iTerm2 did not answer in time."}, "%1", "line")
	if errors.As(err, &unsent) {
		t.Fatalf("a write that failed inside the terminal was called unsent: %v", err)
	}
	var failure terminal.Failure
	if !errors.As(err, &failure) {
		t.Fatalf("the terminal's own failure was dropped from %v", err)
	}
}

func TestAssignmentCourtesySendRequiresAFreshIdleReading(t *testing.T) {
	for _, state := range []session.State{session.StateWorking, session.StateWaiting, session.StateUnknown} {
		t.Run(string(state), func(t *testing.T) {
			host := &stateHost{overlapHost: newOverlapHost("%1"), state: state}
			a := Actions{Inventory: Inventory{Terminals: []ports.TerminalHost{host}},
				Terminals: []ports.TerminalHost{host}}
			_, err := a.SendIfIdle(context.Background(), "%1", "next Board item")
			var unsent terminal.Unsent
			if !errors.As(err, &unsent) {
				t.Fatalf("%s: %v does not say that nothing was sent", state, err)
			}
			if host.total.Load() != 0 {
				t.Fatalf("%s: typed %d times", state, host.total.Load())
			}
		})
	}

	host := &stateHost{overlapHost: newOverlapHost("%1"), state: session.StateIdle}
	a := Actions{Inventory: Inventory{Terminals: []ports.TerminalHost{host}},
		Terminals: []ports.TerminalHost{host}}
	if _, err := a.SendIfIdle(context.Background(), "%1", "next Board item"); err != nil {
		t.Fatal(err)
	}
	if host.total.Load() != 1 {
		t.Fatalf("idle: typed %d times", host.total.Load())
	}
}

// A line that was typed and never submitted is its own refusal. It is sitting
// in the session's input line, so a person told only "send failed" types it
// again and the program gets it twice in one line; told send_unsubmitted, the
// person presses Enter on the machine or clears it there.
func TestALineTypedAndNotSubmittedIsRefusedAsSuch(t *testing.T) {
	host := &failingHost{overlapHost: newOverlapHost("%1"),
		fail: terminal.Unsubmitted{Why: "the text was typed, but Enter was not pressed"}}
	a := Actions{Inventory: Inventory{Terminals: []ports.TerminalHost{host}}, Terminals: []ports.TerminalHost{host}}
	_, err := a.Send(context.Background(), "%1", "! git status")
	var ref Refusal
	if !errors.As(err, &ref) || ref.Code != "send_unsubmitted" {
		t.Fatalf("err %v, want the send_unsubmitted refusal", err)
	}
	var unsubmitted terminal.Unsubmitted
	if !errors.As(err, &unsubmitted) {
		t.Fatalf("the terminal's own Unsubmitted was dropped from %v", err)
	}
}

func TestAnEffectThatNeverEnteredTheAppleEventLaneIsRetryable(t *testing.T) {
	ref := sendRefusal(session.Session{}, terminal.EffectBusy{Why: "iTerm2 was busy before this action began"})
	if ref.Code != "busy" {
		t.Fatalf("an effect that typed nothing was filed as %s", ref.Code)
	}
	var unsent terminal.Unsent
	if !errors.As(ref, &unsent) {
		t.Fatalf("the broker cannot prove that a retry is safe: %v", ref)
	}
}
