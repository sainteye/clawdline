package orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A child whose first screen is a dialog is left for a person (dialog.go).

// bypassScreen is the first screen a scheduled child opened with
// --permission-mode bypassPermissions drew on 2026-09-26: a dialog, no
// composer, "No, exit" under the highlight.
const bypassScreen = stallRule + "\n  WARNING: Claude Code running in Bypass Permissions mode\n\n" +
	"  By proceeding, you accept all responsibility for actions taken while running\n" +
	"  in Bypass Permissions mode.\n\n" +
	"  ❯ No, exit\n    Yes, I accept\n\n  Enter to confirm · Esc to cancel\n"

const dialogSecret = w1Secret

// A briefed child can need approval before its acceptance command runs. That
// menu is not evidence that its briefing was never delivered.
func TestApprovalAfterBriefingSurvivesTheSpawnClock(t *testing.T) {
	x := newStallRig(t, "d1a10006-0000-4000-8000-000000000006")
	x.show("Bash command\n  clawdline task accept\n\nDo you want to proceed?\n❯ 1. Yes\n  2. No\nEnter to confirm · Esc to cancel\n")
	x.run(readyLimit + time.Minute)
	if r := x.record(); r.State != model.StateSpawning || !r.FinishedAt.IsZero() {
		t.Fatalf("approval after briefing became %s: %s; want the live child retained", r.State, r.Verdict)
	}
	if x.events("task.child.closed") != 0 || len(x.nudges()) != 0 {
		t.Fatal("the broker closed or typed into the child's approval menu")
	}
	// Only the child's signed acceptance advances it; no approval is answered
	// and the briefing is never replayed by the broker.
	x.show(readingScreen)
	if _, err := x.b.Ledger.Accept(x.ctx, x.id, "s"); err != nil {
		t.Fatal(err)
	}
	x.run(time.Minute)
	if r := x.record(); r.State != model.StateBriefed {
		t.Fatalf("signed acceptance became %s, want briefed", r.State)
	}
}

func TestAnUnsignedApprovalStillHasItsTaskDeadline(t *testing.T) {
	x := newStallRig(t, "d1a10007-0000-4000-8000-000000000007")
	x.show(bypassScreen)
	x.now = x.now.Add(241 * time.Minute)
	x.b.Beat.Pass(x.ctx)
	if r := x.record(); r.State != model.StateTimeout {
		t.Fatalf("unanswered approval became %s, want the task deadline", r.State)
	}
	if len(x.nudges()) != 0 {
		t.Fatal("the broker typed into an unanswered menu")
	}
}

// newDialogRig is the stall rig's child, with its credential and dialog
// state persisted the way Dispatch leaves them.
func newDialogRig(t *testing.T, id string) *stallRig {
	t.Helper()
	hash := brokerstate.HashSecret(dialogSecret)
	x := newStallRigWithHash(t, id, localCredentialPrefix+hash)
	brief := x.record().Brief()
	brief.CredentialSHA256 = hash
	if _, err := x.b.Ledger.Resources.Tasks.Write(brief, ""); err != nil {
		t.Fatal(err)
	}
	if err := x.b.Ledger.Resources.Tasks.WriteCredential(id, dialogSecret); err != nil {
		t.Fatal(err)
	}
	x.show(bypassScreen)
	if _, err := x.b.Ledger.Mutate(x.ctx, id, "task.spawned", func(r *brokerstate.Record) error {
		r.AwaitingDialogSince = x.now
		r.Dir = x.b.Ledger.Resources.Tasks.Path(id)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return x
}

// The briefing stops on a dialog without typing and without failing: the tab
// is kept for a person, and the record says since when.
func TestABriefingLeavesADialogForAPerson(t *testing.T) {
	b, ctx := newTestBroker(t)
	keys := &typedKeys{}
	termIO(b).OnType = keys.Type
	b.Host.Launcher = &openingLauncher{pane: "%71"}
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%71", Assistant: session.AssistantClaude}}
	}
	termIO(b).OnScreen = func(context.Context, string) (string, bool) { return bypassScreen, true }
	r := brokerstate.Record{
		Protocol:       brokerstate.Protocol,
		ID:             "d1a10001-0000-4000-8000-000000000001",
		Assistant:      "claude",
		Title:          "daily",
		Claims:         []string{},
		RecordSchedule: brokerstate.RecordSchedule{ScheduleID: "5c000000-0000-4000-8000-000000000004"},
	}

	started := time.Now()
	got := b.Dispatch.Spawn(ctx, r, t.TempDir(), dialogSecret, func() {})
	if took := time.Since(started); took > 30*time.Second {
		t.Fatalf("the briefing waited %v on a dialog before leaving it", took)
	}
	if got.State != model.StateSpawning || got.AwaitingDialogSince.IsZero() || got.Unbriefed || got.SpawnError != "" {
		t.Fatalf("state %q since %v unbriefed %v error %q: want spawning, left at the dialog",
			got.State, got.AwaitingDialogSince, got.Unbriefed, got.SpawnError)
	}
	if n := keys.count("%71"); n != 0 {
		t.Fatalf("typed %d lines at a dialog", n)
	}
}

// The spawn clock does not judge a child left at a dialog, and neither does
// the stall watch: nothing is typed and nothing ends while the dialog is up.
// After a restart and a composer is drawn, the briefing is typed exactly once.
func TestADialogAnsweredInTheTabIsBriefedOnce(t *testing.T) {
	x := newDialogRig(t, "d1a10002-0000-4000-8000-000000000002")

	x.run(readyLimit + stallIdleLimit + time.Minute)
	if r := x.record(); r.State != model.StateSpawning || r.AwaitingDialogSince.IsZero() {
		t.Fatalf("after %v at a dialog: %q, since %v; want still spawning and waiting",
			readyLimit+stallIdleLimit, r.State, r.AwaitingDialogSince)
	}
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("typed %q at a dialog", got)
	}

	reopened, err := store.Open(x.b.Ledger.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(reopened),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: x.b.Ledger.Resources.Tasks, Git: x.b.Ledger.Resources.Git},
			Dir:       x.b.Ledger.Dir,
		},
	})
	x.wire(restarted)
	x.b = restarted
	x.show(stalledScreen)
	x.run(time.Minute)
	got := x.nudges()
	if len(got) != 1 || !strings.Contains(got[0], x.id) || strings.Contains(got[0], dialogSecret) {
		t.Fatalf("once the composer was up, typed %q; want the briefing once", got)
	}
	if r := x.record(); r.State != model.StateSpawning || !r.AwaitingDialogSince.IsZero() {
		t.Fatalf("after the briefing: %q, since %v; want spawning and no longer waiting", r.State, r.AwaitingDialogSince)
	}
	if _, err := x.b.Ledger.Accept(x.ctx, x.id, dialogSecret); err != nil {
		t.Fatal(err)
	}
	if r := x.record(); r.State != model.StateBriefed {
		t.Fatalf("signed receipt did not advance task: %v", r.State)
	}
	if n := x.events("task.briefed_after_dialog"); n != 1 {
		t.Fatalf("task.briefed_after_dialog events = %d, want 1", n)
	}
}

// Answered by leaving — the assistant is gone from the tab — the task ends,
// saying so, with nothing typed.
func TestADialogAnsweredByLeavingEndsTheTask(t *testing.T) {
	x := newDialogRig(t, "d1a10003-0000-4000-8000-000000000003")
	x.b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sources: map[string]bool{"tmux": true},
			Sessions: []session.Session{
				{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
				{ID: x.pane, Backend: session.BackendTmux},
			}}
	}
	x.run(time.Minute)
	r := x.record()
	if r.State != model.StateSpawnFailed || r.Verdict != dialogLeftVerdict {
		t.Fatalf("%q: %q; want spawn_failed, left", r.State, r.Verdict)
	}
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
}

// A revoked credential prevents a delayed send.
func TestADialogOutlivingItsSecretEndsTheTask(t *testing.T) {
	x := newDialogRig(t, "d1a10004-0000-4000-8000-000000000004")
	if err := os.Remove(filepath.Join(x.b.Ledger.Resources.Tasks.Path(x.id), "credential")); err != nil {
		t.Fatal(err)
	}
	x.show(stalledScreen)
	x.run(time.Minute)
	r := x.record()
	if r.State != model.StateSpawnFailed || r.Verdict != dialogLostVerdict {
		t.Fatalf("%q: %q; want spawn_failed, secret lost", r.State, r.Verdict)
	}
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("typed %q with no secret", got)
	}
}

func TestDialogRetriesOnlyConfirmedUnsentInput(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		name := "uncertain"
		if confirmed {
			name = "unsent"
		}
		t.Run(name, func(t *testing.T) {
			x := newDialogRig(t, "d1a10008-0000-4000-8000-000000000008")
			x.show(stalledScreen)
			sends := 0
			termIO(x.b).OnType = func(context.Context, string, string) error {
				sends++
				if sends > 1 {
					return nil
				}
				if confirmed {
					return terminal.Unsent{Why: "synthetic refusal before writing"}
				}
				return errors.New("synthetic uncertain write")
			}
			x.b.Beat.Pass(x.ctx)
			x.b.Beat.Pass(x.ctx)
			want := 1
			if confirmed {
				want++
			}
			if sends != want {
				t.Fatalf("%s send happened %d times, expected %d", name, sends, want)
			}
		})
	}
}

// Nobody answers: the task's own timeout ends the wait.
func TestADialogNobodyAnswersEndsAtTheTimeout(t *testing.T) {
	x := newDialogRig(t, "d1a10005-0000-4000-8000-000000000005")
	x.run(241 * time.Minute)
	if r := x.record(); r.State != model.StateTimeout {
		t.Fatalf("%q after the timeout at a dialog, want timeout", r.State)
	}
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("typed %q at a dialog", got)
	}
}
