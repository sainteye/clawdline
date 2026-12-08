package dispatchsvc

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// ErrShowingDialog is composerReady finding a dialog where the composer
// should be.
var ErrShowingDialog = errors.New("the child is showing a dialog; the briefing would have answered it")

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
	DialogLostVerdict = "The child is waiting at its first dialog and its local task credential is unavailable. Dispatch it again."
	DialogLeftVerdict = "The child's first screen was a dialog, and it was answered by leaving: the assistant " +
		"is no longer running in the tab, so the briefing was never typed."
	dialogClosedVerdict = "The child's first screen was a dialog, and its tab was closed before anybody " +
		"answered it, so the briefing was never typed."
)

// TendDialog is the beat's look at a child left at a dialog. It answers true
// when the task became terminal.
func (b *Service) TendDialog(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, p *brokerstate.Pulse) bool {
	s, present := rd.Session(r.ChildTerminalID)
	switch {
	case !present && rd.SourceComplete(r.ChildBackend):
		return b.endDialog(ctx, r, dialogClosedVerdict, false, p)
	case !present:
		// A source that could not answer says nothing about the tab.
		return false
	case !s.IsAssistant():
		return b.endDialog(ctx, r, DialogLeftVerdict, true, p)
	}
	if ready, _ := b.ComposerReady(ctx, r.ChildTerminalID, r.Assistant); !ready {
		return false
	}
	current, hash, err := b.tasks.Record(ctx, r.ID)
	if err != nil || !current.LeftAtDialog() || current.ChildTerminalID != r.ChildTerminalID {
		return false
	}
	if !strings.HasPrefix(hash, brokerstate.LocalCredentialPrefix) {
		return b.endDialog(ctx, current, DialogLostVerdict, true, p)
	}
	if err := b.tasks.CheckLocalCredential(r.ID, hash); errors.Is(err, task.ErrCredentialUnreadable) {
		return false // The next beat reads it again.
	} else if err != nil {
		return b.endDialog(ctx, current, DialogLostVerdict, true, p)
	}
	claimed := false
	_, err = b.tasks.Mutate(ctx, r.ID, "task.dialog_send_intent", func(t *brokerstate.Record) error {
		if !t.LeftAtDialog() || !t.AwaitingDialogSince.Equal(current.AwaitingDialogSince) || t.ChildTerminalID != r.ChildTerminalID {
			return brokerstate.ErrUnchanged
		}
		t.AwaitingDialogSince = time.Time{}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return false
	}
	err = b.host.TypeLine(ctx, r.ChildTerminalID, FirstLine(r, b.host.Language))
	ctx, cancel := outboxsvc.RecordContext(ctx)
	defer cancel()
	if err != nil && brokerstate.NothingTyped(err) {
		_, _ = b.tasks.Mutate(ctx, r.ID, "task.dialog_send_unsent", func(t *brokerstate.Record) error {
			if t.State != model.StateSpawning || t.ChildTerminalID != r.ChildTerminalID {
				return brokerstate.ErrUnchanged
			}
			t.AwaitingDialogSince = current.AwaitingDialogSince
			return nil
		})
		return false
	}
	_, _ = b.tasks.Mutate(ctx, r.ID, "task.briefed_after_dialog", func(t *brokerstate.Record) error {
		if t.State.Terminal() || t.ChildTerminalID != r.ChildTerminalID {
			return brokerstate.ErrUnchanged
		}
		t.Briefing = brokerstate.BriefingStages(err, b.tasks.Now())
		if err != nil {
			t.SpawnError = brokerstate.SpawnErrorOf(err)
		}
		return nil
	})
	return false
}

// endDialog settles a child left at a dialog as spawn_failed, closing its tab
// when there is one to close.
func (b *Service) endDialog(ctx context.Context, r brokerstate.Record, why string, present bool, p *brokerstate.Pulse) bool {
	_, ids, err := b.SettleResult(ctx, r.ID, model.StateSpawnFailed, why, nil, b.beatService.CloseChild(r, present)...)
	if err != nil {
		return false
	}
	p.SpawnFail++
	for _, res := range b.runtime.RunRecorded(ctx, ids) {
		if res.State == ledger.EffectDone && res.Outcome == "closed" {
			p.Closed++
		}
	}
	return true
}
