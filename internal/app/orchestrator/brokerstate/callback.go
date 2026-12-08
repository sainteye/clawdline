package brokerstate

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

// Bounds on a callback, registered in internal/domain/capacity.
const (
	// MaxCallbackArgs is how many words one callback's command may have.
	MaxCallbackArgs = 64
	// CallbackCommandLimit is the bytes of all of a command's words together.
	CallbackCommandLimit = 16 << 10
	// MaxCallbacksPerRoot is how many callbacks one root may have running.
	MaxCallbacksPerRoot = 8
	// MaxCallbacksPerMachine is how many may run on this machine at once.
	MaxCallbacksPerMachine = 16
	// CallbackLogLimit is the size at which a running callback's output.log
	// is emptied, with a line saying so; the command keeps appending.
	CallbackLogLimit = 8 << 20
	// CallbackTailLimit is how much of the end of output.log is read for the
	// verdict.
	CallbackTailLimit = 8 << 10
	// CallbackRetentionDays is how long a settled callback's files are kept.
	CallbackRetentionDays = 7
)

// CallbackFiles are the paths a callback's evidence lives at.
type CallbackFiles struct{ Dir string }

func (f CallbackFiles) Log() string { return filepath.Join(f.Dir, "output.log") }

func (f CallbackFiles) Lock() string { return filepath.Join(f.Dir, "run.lock") }

func (f CallbackFiles) Pid() string { return filepath.Join(f.Dir, "pid") }

func (f CallbackFiles) Exit() string { return filepath.Join(f.Dir, "exit") }

// Attempt is written, durably, by the daemon just before it starts the
// command: the one fact that tells "never started" from "started and died".
func (f CallbackFiles) Attempt() string { return filepath.Join(f.Dir, "attempt") }

// callbackWrapper is the shell the command runs under. It records its own
// pid, runs the command, and writes the exit status where a daemon that
// restarted meanwhile can still read it.
const callbackWrapper = `d=$CLAWDLINE_CALLBACK_DIR; echo $$ > "$d/pid"; "$@"; c=$?; ` +
	`printf '%s' "$c" > "$d/exit.tmp" && mv "$d/exit.tmp" "$d/exit"; exit $c`

// CallbackFinishedLine is the notice sentence for a callback: how its command
// ended, in the verdict's own first line, and the one command to read it.
func CallbackFinishedLine(r Record, short, noticeID string) string {
	head := r.Verdict
	if i := strings.IndexAny(head, ";\n"); i >= 0 {
		head = head[:i]
	}
	line := fmt.Sprintf("callback %s finished: %s", short, r.State)
	if head != "" {
		line += " (" + head + ")"
	}
	if r.State == model.StateCancelled {
		line += "; its command was stopped"
	}
	return line + " — run " + outboxsvc.ShowCommand(r.ID, noticeID)
}
