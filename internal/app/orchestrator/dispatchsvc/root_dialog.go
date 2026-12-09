package dispatchsvc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

const (
	rootDialogLeftFailure = "brief_failed: the first screen was a dialog, and it was answered by leaving: " +
		"the assistant is no longer running in the tab, so the assignment was never typed"
	RootDialogClosedFailure = "brief_failed: the first screen was a dialog, and its tab was closed before " +
		"anybody answered it, so the assignment was never typed"
)

// WaitComposerOrDialog is waitComposer that stops, with errShowingDialog, as
// soon as dialogReadings readings in a row showed a dialog: a question only a
// person may answer is not something waiting longer will change.
func (b *Coordination) WaitComposerOrDialog(ctx context.Context, terminalID, assistant string, within time.Duration) error {
	deadline := b.tasks.Now().Add(within)
	var last error
	dialogs := 0
	for b.tasks.Now().Before(deadline) {
		if s, ok := b.host.SessionByTerminal(ctx, terminalID); ok && s.IsAssistant() {
			ready, why := b.dispatch.ComposerReady(ctx, terminalID, assistant)
			if ready {
				return nil
			}
			if errors.Is(why, ErrShowingDialog) {
				if dialogs++; dialogs >= dialogReadings {
					return ErrShowingDialog
				}
			} else {
				dialogs = 0
			}
			if why != nil {
				last = why
			}
		} else {
			dialogs = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(b.dispatch.screenReadEvery()):
		}
	}
	if last == nil {
		last = errors.New("the session did not reach a prompt")
	}
	return last
}

// TendRootDialogs is the beat's look at every Feature Root left at a dialog.
// It answers how many it settled.
func (b *Coordination) TendRootDialogs(ctx context.Context, rd brokerstate.Reading) int {
	rows, err := b.tasks.Store.Handovers.ListOpenedIn(ctx, ledger.TableRootAssignments, model.AssignmentAwaitingDialog, brokerstate.AssignmentListLimit)
	if err != nil {
		return 0
	}
	settled := 0
	for _, o := range rows {
		var a model.RootAssignment
		if json.Unmarshal(o.Record, &a) != nil || a.State != model.AssignmentAwaitingDialog {
			continue
		}
		if out, done := b.tendRootDialog(ctx, rd, a); done {
			settled++
			if b.tasks.Outbox.RootAssignmentSettled != nil {
				b.tasks.Outbox.RootAssignmentSettled(ctx, out)
			}
		}
	}
	return settled
}

func (b *Coordination) tendRootDialog(ctx context.Context, rd brokerstate.Reading, a model.RootAssignment) (model.RootAssignment, bool) {
	if a.Executor == nil {
		return b.failAssignment(ctx, a.ID, "brief_failed: the Root Assignment names no terminal to brief"), true
	}
	s, present := rd.Session(a.Executor.TerminalID)
	switch {
	case !present && rd.SourceComplete(a.Executor.Backend):
		return b.failAssignment(ctx, a.ID, RootDialogClosedFailure), true
	case !present:
		// A source that could not answer says nothing about the tab.
		return a, false
	case !s.IsAssistant():
		return b.failAssignment(ctx, a.ID, rootDialogLeftFailure), true
	}
	if ready, _ := b.dispatch.ComposerReady(ctx, a.Executor.TerminalID, a.Assistant); !ready {
		return a, false
	}
	out, err := b.briefAssignment(ctx, a)
	switch {
	case err != nil && brokerstate.NothingTyped(err):
		// Nothing reached the tab: the next beat tries again.
		return a, false
	case err != nil:
		return b.failAssignment(ctx, a.ID, "brief_failed: "+err.Error()), true
	}
	return out, true
}
