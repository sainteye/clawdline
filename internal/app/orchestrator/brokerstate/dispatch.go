package brokerstate

import (
	"errors"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

func ShortCommit(v string) string {
	if len(v) > 7 {
		return v[:7]
	}
	return v
}

// UnbriefedVerdict is the sentence a task that was never briefed ends with.
// It carries the briefing's own reason, because "passed its timeout" — what
// such a task used to end with, twelve minutes later — named nothing that
// went wrong.
func UnbriefedVerdict(r Record) string {
	why := r.SpawnError
	if why == "" {
		why = "the child session did not reach a prompt"
	}
	return "The briefing was never typed into the child's tab (" + why + "). Dispatch it again."
}

// ChildSessionName is the tmux session one child is given.
//
// Deliberately not "clawdline": that is the Swift app's name, and on this
// machine it is a session with twenty-five windows somebody is working in.
func ChildSessionName(taskID string) string {
	short := taskID
	if len(short) > 8 {
		short = short[:8]
	}
	return "clawdline-task-" + short
}

// NothingTyped is whether a failure to type is known to have put nothing on
// the terminal: the terminal's lane never came free (lane.Busy), the write was
// refused before its first byte (terminal.Unsent — the session was not found,
// the terminal was not running), or this was asked from inside a write and
// never reached the terminal at all. Everything else may have landed.
//
// The answer is read from typed errors only. A failure nobody classified is
// "may have landed", which costs a verdict at the beat; the other default
// costs a child briefed twice.
func NothingTyped(err error) bool {
	var busy lane.Busy
	var unsent terminal.Unsent
	return errors.As(err, &busy) || errors.As(err, &unsent) || errors.Is(err, outboxsvc.ErrEffectInsideWrite)
}

// ErrAlreadyTerminal is Settle finding that somebody settled the task first.
var ErrAlreadyTerminal = errors.New("already terminal")
