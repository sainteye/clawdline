package terminal

import (
	domainterminal "github.com/sainteye/clawdline/internal/domain/terminal"
)

import "fmt"

// Unsupported is what a backend answers when it has no way to do something.
// It is a typed refusal: silence would let a caller believe the effect landed.
type Unsupported struct{ Op string }

func (e Unsupported) Error() string {
	return fmt.Sprintf("this terminal backend cannot %s yet", e.Op)
}

func errUnsupported(op string) error { return Unsupported{Op: op} }

type Unsent = domainterminal.Unsent

// EffectBusy means an iTerm2 effect never acquired the process-wide Apple
// Event lane. No script was started and no bytes were typed. It unwraps to
// Unsent so callers deciding whether a retry can duplicate a line have the
// same evidence as for any other before-the-first-byte refusal.
type EffectBusy struct{ Why string }

func (e EffectBusy) Error() string { return e.Why }
func (e EffectBusy) Unwrap() error { return Unsent{Why: e.Why} }

type Unsubmitted = domainterminal.Unsubmitted

type Unconfirmed = domainterminal.Unconfirmed

// The four ways a close can stop before it closes (farewell.go). They are
// apart from one another because a person reading "it did not close" learns
// nothing they can act on, and each of these says something different about
// what to do next: wait, look at the terminal, or answer the question on the
// screen.

// Unreadable is a terminal whose contents could not be read. Nothing was
// typed, nothing was signalled and nothing was closed: what is in a terminal
// is the whole basis of a close, and an unreadable terminal is not an empty
// one.
type Unreadable struct{ Why string }

func (u Unreadable) Error() string { return u.Why }

// Occupied is a terminal holding something this close was not asked about — a
// command somebody started, a different assistant, a process newer than the
// reading the close is acting on. Nothing was signalled and the terminal was
// left as it was.
type Occupied struct{ Why string }

func (o Occupied) Error() string { return o.Why }

// QuitRefused is an assistant that would not take its own quit word, on a
// machine with no way to ask the process itself. The session is still running
// and the terminal is still open.
type QuitRefused struct{ Why string }

func (q QuitRefused) Error() string { return q.Why }

// StillRunning is an assistant that was asked to leave — by its own word, and
// then by a signal where this machine could send one — and did not. The
// terminal is left open on purpose: closing it would hang up the tty under a
// process that is demonstrably still writing.
type StillRunning struct{ Why string }

func (s StillRunning) Error() string { return s.Why }

// Unwatched is a selection nobody can see: the pane was selected inside tmux
// and no client is attached to the tmux session holding it, so the pane is on
// no screen on this machine. It is not a failure of the selection — that
// landed, and the next client to attach arrives on it — and it is not a
// terminal that misbehaved, so it is neither `Unsupported` nor an I/O error.
// It is the one thing a caller must not be told `ok` about: a page that says a
// window is now in front of somebody sends them to look for it.
type Unwatched struct{ Session string }

func (u Unwatched) Error() string {
	return fmt.Sprintf("nobody can see this session: no terminal is attached to tmux session %q", u.Session)
}
