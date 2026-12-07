package terminal

import (
	"fmt"
)

// Unsent is a write that put nothing on the terminal: it was refused before
// its first byte — the session was not found, the terminal was not running,
// the lane never came free. Every other failure of a write may have landed
// part or all of what it carried, and a caller deciding whether to type the
// same line again needs the two apart: typing after an Unsent cannot deliver
// a line twice, and typing after anything else can.
type Unsent struct{ Why string }

func (u Unsent) Error() string { return u.Why }

// Unsubmitted is a line that was typed and never submitted: the text went into
// the terminal, the program in it never showed the text arriving, and so no
// Enter was pressed (submit.go). It is not Unsent — the text may be sitting in
// the input line, or may arrive there once the program reads again — and it is
// not a delivery. Typing the same line again can leave two copies in one input
// line; it cannot submit half of one.
type Unsubmitted struct{ Why string }

func (u Unsubmitted) Error() string { return u.Why }

// Unconfirmed is an effect that was asked for and not answered, and whose
// outcome a look afterwards could not settle either way. It is neither a
// success nor a failure: an iTerm2 close that ran out of time has been seen to
// close its session later all the same — iTerm2 was asking a person first — so
// a caller must not count it done, the tab may still be there, and must not ask
// again as though it had failed.
type Unconfirmed struct {
	Why string
	// Attention is an effect that went unanswered because something on this
	// Mac's screen is waiting for a person: iTerm2's own "Close tab #N? This
	// tab is running …" sheet, or a refused automation permission. It is kept
	// apart from every other unanswered effect because it is the one a person
	// can end by walking to the machine, and telling them that is the whole
	// difference between a dead end and a next step.
	Attention bool
}

func (u Unconfirmed) Error() string { return u.Why }

// Failure is TerminalFailure: an opening that did not happen, with the
// terminal's own words. Attention is iTerm2 refusing because something on its
// screen — a modal, a permission prompt — wants a person first.
type Failure struct {
	Attention bool
	Message   string
}

func (f Failure) Error() string { return f.Message }

// HeldAfterEnter is a send whose text was seen arriving, was pressed Enter on,
// and was still held in the assistant's composer after every bounded press.
type HeldAfterEnter struct{ Enters int }

func (h HeldAfterEnter) Error() string {
	return fmt.Sprintf("the text arrived in the composer and Enter was pressed %d times, but the composer still holds it", h.Enters)
}

// Unwrap makes it Unsubmitted as well: the words are in the input line.
func (h HeldAfterEnter) Unwrap() error { return Unsubmitted{Why: h.Error()} }
