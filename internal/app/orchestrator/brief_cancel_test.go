package orchestrator

import (
	"context"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// hangUpLauncher opens the child's tab and, in the same moment, the
// dispatcher's request goes away: the MCP call that asked for the work timed
// out while the composer was still being drawn.
type hangUpLauncher struct {
	openingLauncher
	hangUp func()
	opened int
}

func (l *hangUpLauncher) NewTmuxSession(context.Context, string, string, string) (string, error) {
	l.opened++
	l.hangUp()
	return l.pane, nil
}

// A dispatcher that hangs up after the tab opened used to cancel the briefing
// with it: the task ended spawn_failed with "context canceled" while its tab
// sat open with nothing typed. The spawn now runs on its own lifetime, the
// briefing is typed, and a resend of the same task id replays the record
// without opening a second tab.
func TestACallerThatHangsUpDuringTheBriefingDoesNotCancelIt(t *testing.T) {
	b, base := newTestBroker(t)
	id := "b7000000-0000-4000-8000-000000000041"
	ctx, hangUp := context.WithCancel(base)
	defer hangUp()
	launcher := &hangUpLauncher{openingLauncher: openingLauncher{pane: "%41"}, hangUp: hangUp}
	b.Host.Launcher = launcher
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{
			{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
			{ID: launcher.pane, Assistant: session.AssistantClaude},
		}
	}
	typed := 0
	termIO(b).OnType = func(ctx context.Context, _ string, _ string) error {
		// A real terminal write refuses a cancelled context.
		if err := ctx.Err(); err != nil {
			return err
		}
		typed++
		return nil
	}
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": string(session.AssistantClaude)})
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("the fault was not injected: the caller never hung up")
	}
	if out.Record.State != model.StateSpawning || out.Record.Unbriefed || out.Record.SpawnError != "" || typed != 1 {
		t.Fatalf("state=%v unbriefed=%v spawn_error=%q typed=%d", out.Record.State, out.Record.Unbriefed, out.Record.SpawnError, typed)
	}
	again, err := b.Dispatch.Dispatch(base, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil || !again.Replayed || again.Record.State == model.StateSpawnFailed {
		t.Fatalf("resend: replayed=%v state=%v error=%v", again.Replayed, again.Record.State, err)
	}
	if launcher.opened != 1 || typed != 1 {
		t.Fatalf("resend opened %d tabs and typed %d briefings", launcher.opened, typed)
	}
}
