package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
)

type countingTerminal struct {
	itermOpen  bool
	reach      projects.TmuxReach
	itermCalls atomic.Int32
	tmuxCalls  atomic.Int32
}

func (c *countingTerminal) ITermRunning(context.Context) (bool, error) {
	c.itermCalls.Add(1)
	return c.itermOpen, nil
}
func (c *countingTerminal) TmuxReach(context.Context) int {
	c.tmuxCalls.Add(1)
	return int(c.reach)
}
func (c *countingTerminal) NewITermTab(context.Context, string) (string, error) {
	return "iterm-1", nil
}
func (c *countingTerminal) NewTmuxWindow(context.Context, string, string) (string, error) {
	return "%1", nil
}
func (c *countingTerminal) NewTmuxSession(context.Context, string, string, string) (string, error) {
	return "%1", nil
}
func (c *countingTerminal) PrepareTmuxViewer(context.Context, string) (string, error) {
	return "exec tmux attach", nil
}
func (c *countingTerminal) CloseTmuxSession(context.Context, string, string) (bool, error) {
	return false, nil
}

func TestStartSkipsUnusedTerminalProbes(t *testing.T) {
	dir := t.TempDir()
	place := projects.Place{ID: "p1", Path: dir, Label: "p1"}

	t.Run("tmux choice skips ITermRunning", func(t *testing.T) {
		term := &countingTerminal{itermOpen: true, reach: projects.TmuxRunning}
		starter := Starter{
			Terminal: func() projects.TerminalChoice { return projects.TerminalTmux },
			Launcher: term,
		}
		if _, err := starter.Start(context.Background(), place, projects.AssistantClaude, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if term.itermCalls.Load() != 0 {
			t.Fatalf("ITermRunning called %d times for TerminalTmux", term.itermCalls.Load())
		}
		if term.tmuxCalls.Load() != 1 {
			t.Fatalf("TmuxReach called %d times, want 1", term.tmuxCalls.Load())
		}
	})

	t.Run("iterm_native choice skips TmuxReach", func(t *testing.T) {
		term := &countingTerminal{itermOpen: true, reach: projects.TmuxRunning}
		starter := Starter{
			Terminal: func() projects.TerminalChoice { return projects.TerminalITermNative },
			Launcher: term,
		}
		if _, err := starter.Start(context.Background(), place, projects.AssistantClaude, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if term.tmuxCalls.Load() != 0 {
			t.Fatalf("TmuxReach called %d times for TerminalITermNative", term.tmuxCalls.Load())
		}
		if term.itermCalls.Load() != 1 {
			t.Fatalf("ITermRunning called %d times, want 1", term.itermCalls.Load())
		}
	})

	t.Run("iterm choice skips TmuxReach when iTerm2 is closed", func(t *testing.T) {
		term := &countingTerminal{itermOpen: false, reach: projects.TmuxRunning}
		starter := Starter{
			Terminal: func() projects.TerminalChoice { return projects.TerminalITerm },
			Launcher: term,
		}
		if _, err := starter.Start(context.Background(), place, projects.AssistantClaude, "", "", ""); err == nil {
			t.Fatal("expected refusal when iTerm2 is closed")
		}
		if term.tmuxCalls.Load() != 0 {
			t.Fatalf("TmuxReach called %d times when iTerm2 was closed", term.tmuxCalls.Load())
		}
	})
}
