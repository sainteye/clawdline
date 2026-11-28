package orchestrator

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
)

// A child whose first screen is a dialog is left for a person to answer.
//
// Measured on 2026-09-26: a schedule dispatched with permission_mode full
// opened Claude Code with --permission-mode bypassPermissions on a machine
// that had never accepted that mode, and its first screen was
//
//	WARNING: Claude Code running in Bypass Permissions mode
//	…
//	❯ No, exit
//	  Yes, I accept
//
// The briefing rightly typed nothing at it (composer.go) — but it then waited
// out its 90 seconds, the task ended spawn_failed and its tab was closed. The
// dialog was on screen for a minute and a half, in a tab nobody was looking
// at, and then it was gone: the person pressed Run again and again and never
// once saw the question they were the only one allowed to answer.
//
// So a dialog is handed to the person instead of waited out. The briefing
// stops on it (two readings in a row, so a frame drawn mid-start is not
// taken for one), the task stays `spawning` with AwaitingDialogSince set, and
// the tab stays open. It is then an ordinary session standing on a question:
// the console draws its buttons (app.Inventory reads a dialog's menu without
// the registry's gate, because nothing but a dialog has a caret with no
// composer under it) and the waiting push tells the person, with the time the
// task has left (docs/push.md "有人在等你回答").
//
// The beat then watches the tab (tendDialog):
//
//   - a composer is up — the person answered and the session went on: the
//     briefing is typed, once, and the task goes on as any briefed child;
//   - the assistant is gone from the tab, or the tab is gone — the person
//     answered by leaving, or closed it: spawn_failed, saying so;
//   - still the dialog: nothing. The task's own timeout ends the wait.
//
// The task and its local credential survive a restart during the wait.
// Once the composer is ready, the broker consumes the waiting state before
// sending. It restores that state only after a confirmed unsent attempt.

// errShowingDialog is composerReady finding a dialog where the composer
// should be.
var errShowingDialog = errors.New("the child is showing a dialog; the briefing would have answered it")

// dialogReadings is how many readings in a row must show a dialog before the
// briefing stops and leaves it for a person. Two readings are two seconds
// apart (brief).
const dialogReadings = 2

// awaitingDialog is brief stopping on a dialog without having typed anything.
type awaitingDialog struct{}

func (awaitingDialog) Error() string {
	return "the child is showing a dialog, left in its tab for a person to answer"
}

const (
	dialogLostVerdict = "The child is waiting at its first dialog and its local task credential is unavailable. Dispatch it again."
	dialogLeftVerdict = "The child's first screen was a dialog, and it was answered by leaving: the assistant " +
		"is no longer running in the tab, so the briefing was never typed."
	dialogClosedVerdict = "The child's first screen was a dialog, and its tab was closed before anybody " +
		"answered it, so the briefing was never typed."
)

// tendDialog is the beat's look at a child left at a dialog. It answers true
// when the task became terminal.
func (b *Broker) tendDialog(ctx context.Context, rd reading, r Record, p *Pulse) bool {
	s, present := rd.session(r.ChildTerminalID)
	switch {
	case !present && rd.sourceComplete(r.ChildBackend):
		return b.endDialog(ctx, r, dialogClosedVerdict, false, p)
	case !present:
		// A source that could not answer says nothing about the tab.
		return false
	case !s.IsAssistant():
		return b.endDialog(ctx, r, dialogLeftVerdict, true, p)
	}
	if ready, _ := b.composerReady(ctx, r.ChildTerminalID, r.Assistant); !ready {
		return false
	}
	current, hash, err := b.Record(ctx, r.ID)
	if err != nil || !current.leftAtDialog() || current.ChildTerminalID != r.ChildTerminalID {
		return false
	}
	if !strings.HasPrefix(hash, localCredentialPrefix) {
		return b.endDialog(ctx, current, dialogLostVerdict, true, p)
	}
	if err := b.checkLocalCredential(r.ID, hash); errors.Is(err, taskdir.ErrCredentialUnreadable) {
		return false // The next beat reads it again.
	} else if err != nil {
		return b.endDialog(ctx, current, dialogLostVerdict, true, p)
	}
	claimed := false
	_, err = b.mutate(ctx, r.ID, "task.dialog_send_intent", func(t *Record) error {
		if !t.leftAtDialog() || !t.AwaitingDialogSince.Equal(current.AwaitingDialogSince) || t.ChildTerminalID != r.ChildTerminalID {
			return errUnchanged
		}
		t.AwaitingDialogSince = time.Time{}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return false
	}
	err = b.typeLine(ctx, r.ChildTerminalID, FirstLine(r, b.Language))
	ctx, cancel := recordContext(ctx)
	defer cancel()
	if err != nil && nothingTyped(err) {
		_, _ = b.mutate(ctx, r.ID, "task.dialog_send_unsent", func(t *Record) error {
			if t.State != StateSpawning || t.ChildTerminalID != r.ChildTerminalID {
				return errUnchanged
			}
			t.AwaitingDialogSince = current.AwaitingDialogSince
			return nil
		})
		return false
	}
	_, _ = b.mutate(ctx, r.ID, "task.briefed_after_dialog", func(t *Record) error {
		if t.State.Terminal() || t.ChildTerminalID != r.ChildTerminalID {
			return errUnchanged
		}
		t.Briefing = briefingStages(err, b.now())
		if err != nil {
			t.SpawnError = spawnErrorOf(err)
		}
		return nil
	})
	return false
}

// endDialog settles a child left at a dialog as spawn_failed, closing its tab
// when there is one to close.
func (b *Broker) endDialog(ctx context.Context, r Record, why string, present bool, p *Pulse) bool {
	_, ids, err := b.settle(ctx, r.ID, StateSpawnFailed, why, nil, b.closeChild(r, present)...)
	if err != nil {
		return false
	}
	p.SpawnFail++
	for _, res := range b.runRecorded(ctx, ids) {
		if res.state == store.EffectDone && res.outcome == "closed" {
			p.Closed++
		}
	}
	return true
}

// leftAtDialog is whether r is a child left at a dialog.
func (r Record) leftAtDialog() bool {
	return r.ChildBackend != "owned" && r.State == StateSpawning && !r.AwaitingDialogSince.IsZero()
}
