package dispatchsvc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// brief types the one line that identifies the task.
//
// It waits for a **composer**, not merely for an assistant process. A child
// whose first screen is a dialog — Claude Code's workspace-trust question, for
// one — would have the Return at the end of this line answer that dialog
// instead, and the option under the highlight is "No, exit". See composer.go.
//
// The wait is bounded here and again by the four-minute clock in the beat, so a
// child that never draws a prompt is reported rather than waited on for ever.
// A dialog is the exception: it is left in its tab for a person to answer, and
// the beat types the briefing once they have (dialog.go).
//
// A give-up before any keystroke was sent answers unbriefed, and says why: a
// tab this daemon's reading never listed under the id the terminal gave back
// is a different fault from a child that is still starting, and the record is
// the only place either is ever said.
//
// Every failed attempt to type is one of two things, and they are opposite
// instructions (the review of e54e338, F1 and F2):
//
//   - refused before its first byte (nothingTyped): the child is exactly as
//     unbriefed as before, and the next round tries again. If the wait ends on
//     such refusals the answer is unbriefed, with the last one as its reason —
//     never `spawning` until a timeout that cannot be respawned;
//   - anything else may have landed — all of the line, or the paste without
//     its Return. It is never typed again: a second line is the child told its
//     first sentence twice, or two briefings joined into one message. The
//     answer is that failure, and the beat decides the rest on evidence.
func (b *Service) brief(ctx context.Context, r brokerstate.Record) error {
	if !b.host.CanType() {
		return unbriefed{errors.New("this daemon cannot type into a terminal")}
	}
	deadline := b.tasks.Now().Add(90 * time.Second)
	var last error
	listed := false
	dialogs := 0
	for b.tasks.Now().Before(deadline) {
		if s, ok := b.host.SessionByTerminal(ctx, r.ChildTerminalID); ok && s.IsAssistant() {
			listed = true
			ready, why := b.ComposerReady(ctx, r.ChildTerminalID, r.Assistant)
			// A dialog on two readings in a row is left for a person, not
			// waited out here: nothing this loop does can answer it, and a
			// person cannot answer it in a tab that is closed (dialog.go).
			if errors.Is(why, ErrShowingDialog) {
				if dialogs++; dialogs >= dialogReadings {
					return awaitingDialog{}
				}
			} else {
				dialogs = 0
			}
			if ready {
				err := b.host.TypeLine(ctx, r.ChildTerminalID, FirstLine(r, b.host.Language))
				if err == nil {
					return nil
				}
				if !brokerstate.NothingTyped(err) {
					return err
				}
				last = err
			} else if why != nil {
				last = why
			}
		}
		select {
		case <-ctx.Done():
			return unbriefed{ctx.Err()}
		case <-time.After(b.screenReadEvery()):
		}
	}
	switch {
	case last != nil:
	case !listed:
		last = fmt.Errorf("this daemon's reading of the machine never listed the child's tab as %q with an "+
			"assistant in it", r.ChildTerminalID)
	default:
		last = errors.New("the child session did not reach a prompt")
	}
	return unbriefed{last}
}

// ComposerReady asks the child's own screen whether it is ready to be typed at.
//
// With no screen reader at all the answer is yes: a daemon that cannot see the
// terminal it drives must still be able to brief a child, and the machines
// where that is true are the ones with no dialogs to hit.
//
// A reader that is there and did not answer this time is not that machine
// (the review of e54e338, F3). The capture timed out, or the reading it asked
// did not list the tab this once, and the screen it could not show may be the
// workspace-trust dialog whose highlighted answer is "No, exit". Not ready: the
// next round asks again, and a wait that ends here says so.
//
// Every not-ready carries a reason, and the three are different work for
// whoever reads the record: a screen that could not be read, a dialog nobody
// but a person may answer, and a session that has drawn no input line yet.
// The third used to be no reason at all, and a wait that ended on it fell back
// to "the child session did not reach a prompt" — the sentence every Codex
// dispatch on this machine ended with while its composer sat on screen,
// naming neither what was there nor what was looked for.
func (b *Service) ComposerReady(ctx context.Context, terminalID, assistant string) (bool, error) {
	if s, ok := b.host.SessionByTerminal(ctx, terminalID); ok && s.Backend == session.BackendOwned {
		switch s.State {
		case session.StateIdle:
			return true, nil
		case session.StateWaiting:
			return false, ErrShowingDialog
		case session.StateWorking:
			return false, errors.New("the owned session is busy working")
		default:
			return false, fmt.Errorf("the owned session is not ready (state: %s)", s.State)
		}
	}
	if !b.host.CanReadScreen() {
		if project.OwnedAssistant(assistant) {
			return false, errors.New("provider_state_unknown")
		}
		return true, nil
	}
	screen, ok := b.host.CaptureScreen(ctx, terminalID)
	if !ok {
		return false, errors.New("the child's screen could not be read, so whether it showed a prompt or a " +
			"dialog was not known")
	}
	which := session.Assistant(assistant)
	if brokerstate.UnfurnishedPlaceholder(screen, which) {
		return false, fmt.Errorf("the child's screen showed %s's empty input line in a layout this "+
			"version of Clawdline does not recognize, so the briefing was not typed", assistantName(assistant))
	}
	if brokerstate.Choosing(screen, which) {
		return false, ErrShowingDialog
	}
	if !ComposerReady(screen, which) {
		return false, fmt.Errorf("the child's screen showed no input line %s draws, so it had not finished "+
			"starting", assistantName(assistant))
	}
	return true, nil
}

// assistantName is what to call the CLI in a sentence a person reads.
func assistantName(assistant string) string {
	switch assistant {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case project.AssistantAntigravity:
		return "Antigravity CLI"
	case project.AssistantGrok:
		return "Grok"
	}
	return "an assistant"
}

// ChildrenOf is the live tasks that hold a child slot. A callback holds none:
// it opens no tab and runs no assistant, and it has its own bound
// (callback.go).
func ChildrenOf(live []brokerstate.Record) []brokerstate.Record {
	children := live[:0:0]
	for _, other := range live {
		if other.Callback == nil {
			children = append(children, other)
		}
	}
	return children
}
