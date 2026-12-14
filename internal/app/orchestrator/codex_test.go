package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A Codex child, from the launch line to the briefing typed into it.
//
// Measured before this: fifty-odd Claude children went out on this daemon and
// every one of them was briefed; the first Codex one, dispatched 2026-09-20,
// came back `spawn_failed`, "the child session did not reach a prompt".
// It had reached one. Two separate things stood in the way and either
// alone was enough, which is why both are tested here rather than one:
//
//  1. Codex asks whether the directory is one to trust before it draws
//     anything, and a child's directory is always new (trustArgs);
//  2. the composer it draws once past that is not framed, and a frame was the
//     only thing the screen was read for (composer.go).

// recordingLauncher is a tmux that keeps the command line it was given.
type recordingLauncher struct {
	fakeLauncher
	pane    string
	command string
}

func (l *recordingLauncher) TmuxReach(context.Context) int { return 2 }
func (l *recordingLauncher) NewTmuxSession(_ context.Context, _, _, command string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.command = command
	return l.pane, nil
}

func (l *recordingLauncher) line() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.command
}

// The whole path, with the child's screen answering as the captured one does.
func TestACodexChildIsLaunchedPastTheTrustDialogAndBriefed(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.Ledger.Clock = steppingClock(time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC), 10*time.Second)
	launcher := &recordingLauncher{pane: "%80"}
	b.Host.Launcher = launcher
	keys := &typedKeys{}
	termIO(b).OnType = keys.Type
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{
			{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
			{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex},
		}
	}
	termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) {
		return screen(t, "codex-composer"), id == "%80"
	}
	id := "c9000001-0000-4000-8000-000000000001"
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "codex", "permission_mode": "full"})
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.Record.State != model.StateSpawning || out.Record.Unbriefed {
		t.Fatalf("a Codex child that drew its composer is %q (unbriefed=%v, spawn_error %q)",
			out.Record.State, out.Record.Unbriefed, out.Record.SpawnError)
	}
	if keys.count("%80") != 1 {
		t.Fatalf("the briefing was typed %d times, want once", keys.count("%80"))
	}
	line := launcher.line()
	for _, want := range []string{
		"codex ",
		`--ask-for-approval on-request -c 'approvals_reviewer="auto_review"' --sandbox workspace-write -c sandbox_workspace_write.network_access=true`,
		`-c 'projects={"` + b.Ledger.Dir + `"={trust_level="trusted"}}'`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("the launch line does not carry %q:\n%s", want, line)
		}
	}
}

// The same child on a machine where the trust dialog still comes up — an older
// Codex, a directory answered "No, quit" before. Nothing is typed, and the
// record says what was on the screen rather than that nothing was.
func TestACodexChildHoldingTheTrustDialogIsNeverTypedInto(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.Ledger.Clock = steppingClock(time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC), 50*time.Second)
	b.Host.Launcher = &recordingLauncher{pane: "%81"}
	keys := &typedKeys{}
	termIO(b).OnType = keys.Type
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{
			{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
			{ID: "%81", Backend: session.BackendTmux, Assistant: session.AssistantCodex},
		}
	}
	termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) {
		return screen(t, "codex-trust"), id == "%81"
	}
	id := "c9000002-0000-4000-8000-000000000002"
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "codex", "permission_mode": "full"})
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil {
		t.Fatal(err)
	}
	if keys.count("%81") != 0 {
		t.Fatal("the briefing was typed at a dialog; its Return would have answered it")
	}
	if out.Record.State != model.StateSpawnFailed || !out.Record.Unbriefed {
		t.Fatalf("state %q unbriefed %v", out.Record.State, out.Record.Unbriefed)
	}
	if !strings.Contains(out.Record.SpawnError, "showing a dialog") {
		t.Fatalf("the record does not say what was on the screen: %q", out.Record.SpawnError)
	}
}

// A child that never draws anything is a different sentence from one holding a
// dialog, and both are different from the sentence this used to end with.
// "The child session did not reach a prompt" was what a Codex child with a live
// composer was recorded as, and it named neither what was there nor what was
// looked for.
func TestAChildThatDrewNoInputLineSaysSo(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.Ledger.Clock = steppingClock(time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC), 50*time.Second)
	b.Host.Launcher = &recordingLauncher{pane: "%82"}
	termIO(b).OnType = (&typedKeys{}).Type
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{
			{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
			{ID: "%82", Backend: session.BackendTmux, Assistant: session.AssistantCodex},
		}
	}
	termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) { return "Loading…", id == "%82" }
	id := "c9000003-0000-4000-8000-000000000003"
	writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "codex"})
	out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Record.SpawnError, "no input line Codex draws") {
		t.Fatalf("the record does not say what was looked for: %q", out.Record.SpawnError)
	}
}

// codex-cli 0.177.4 draws its composer between two rules and wraps its status
// bar under them, and every Codex child dispatched on 2026-12-15 sat at that
// empty composer, recorded as a dialog left for a person. The first case is
// that screen briefed once; the second is the same composer in a layout no
// reading knows, which must fail in bounded time with the reason instead of
// waiting for a person who has nothing to answer.
func TestACodex0177ComposerIsBriefedNotLeftForAPerson(t *testing.T) {
	known := screen(t, "codex-0177-composer-narrow")
	unknown := strings.Replace(known, strings.Repeat("─", 80)+"\n› Ask", "› Ask", 1)
	if unknown == known {
		t.Fatal("the fixture lost the rule above its composer")
	}
	for i, c := range []struct {
		name, screen string
		briefed      bool
	}{
		{"the 0.177.4 composer", known, true},
		{"an unrecognized layout around the same empty composer", unknown, false},
	} {
		b, ctx := newTestBroker(t)
		b.Ledger.Clock = steppingClock(time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC), 50*time.Second)
		b.Host.Launcher = &recordingLauncher{pane: "%83"}
		keys := &typedKeys{}
		termIO(b).OnType = keys.Type
		b.Host.Live = func(context.Context) []session.Session {
			return []session.Session{
				{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
				{ID: "%83", Backend: session.BackendTmux, Assistant: session.AssistantCodex},
			}
		}
		termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) { return c.screen, id == "%83" }
		id := fmt.Sprintf("c9000177-0000-4000-8000-00000000000%d", i)
		writeBrief(t, b, id, b.Ledger.Dir, map[string]any{"assistant": "codex"})
		out, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true})
		if err != nil {
			t.Fatal(err)
		}
		r := out.Record
		if !r.AwaitingDialogSince.IsZero() {
			t.Errorf("%s: recorded as a dialog left for a person", c.name)
		}
		if c.briefed {
			if n := keys.count("%83"); n != 1 || r.State != model.StateSpawning || r.Unbriefed || r.SpawnError != "" {
				t.Errorf("%s: typed %d lines, state %q unbriefed %v error %q; want briefed once",
					c.name, n, r.State, r.Unbriefed, r.SpawnError)
			}
			continue
		}
		if keys.count("%83") != 0 || r.State != model.StateSpawnFailed || !r.Unbriefed ||
			!strings.Contains(r.SpawnError, "does not recognize") {
			t.Errorf("%s: state %q unbriefed %v error %q; want spawn_failed saying the layout was not recognized",
				c.name, r.State, r.Unbriefed, r.SpawnError)
		}
	}
}

// The launch line, per assistant. The permission ceiling is spelled the way
// each CLI spells it, and only Codex is told the directory is one to work in —
// Claude Code neither takes that flag nor asks that question.
func TestTheLaunchLineIsSpelledForItsOwnCLI(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	const cwd = "/private/tmp/cl-launch-probe"
	const tasks = "/private/tmp/cl-launch-tasks"
	for _, c := range []struct {
		assistant, mode string
		want, notWant   []string
	}{
		{"codex", "full",
			[]string{"--add-dir '" + tasks + "'", `--ask-for-approval on-request -c 'approvals_reviewer="auto_review"' --sandbox workspace-write -c sandbox_workspace_write.network_access=true`,
				`-c 'projects={"` + cwd + `"={trust_level="trusted"}}'`},
			[]string{"--permission-mode"}},
		{"codex", "edits",
			[]string{"--ask-for-approval on-request --sandbox workspace-write", "trust_level"},
			[]string{"--permission-mode", "network_access=true"}},
		{"codex", "ask",
			[]string{"trust_level"},
			[]string{"--ask-for-approval", "--sandbox", "network_access=true"}},
		{"claude", "full",
			[]string{"--add-dir '" + tasks + "'", "--permission-mode bypassPermissions"},
			[]string{"trust_level", "--ask-for-approval"}},
	} {
		launch, err := projects.Admit(projects.LaunchRequest{ProjectRoot: cwd, Assistant: c.assistant})
		if err != nil {
			t.Fatal(err)
		}
		line := shellCommand(project.Launch(launch), brokerstate.Record{Assistant: c.assistant, PermissionMode: c.mode}, tasks, cwd)
		if want := projects.ClawdlinePathEnv(); !strings.Contains(line, want) {
			t.Errorf("%s/%s: the launch line does not put Clawdline on PATH:\n%s", c.assistant, c.mode, line)
		}
		for _, want := range c.want {
			if !strings.Contains(line, want) {
				t.Errorf("%s/%s: the launch line does not carry %q:\n%s", c.assistant, c.mode, want, line)
			}
		}
		for _, not := range c.notWant {
			if strings.Contains(line, not) {
				t.Errorf("%s/%s: the launch line carries %q, which is the other CLI's:\n%s", c.assistant, c.mode, not, line)
			}
		}
	}
}
