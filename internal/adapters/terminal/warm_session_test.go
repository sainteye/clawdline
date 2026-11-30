package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestANewSessionTakesTheWarmShellOfItsDirectory(t *testing.T) {
	bin, tmux, dir := warmTmux(t)
	ctx := context.Background()
	project := filepath.Join(dir, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	warm := NewWarmShells()
	warm.Replenish(ctx, bin, project)
	waiting := warmPanes(t, bin)
	if len(waiting) != 1 {
		t.Fatalf("warm panes after replenishing: %v", waiting)
	}
	launcher := Launcher{Tmux: tmux, Warm: warm}
	out := filepath.Join(dir, "pwd")
	sessionName := "clawdline-session-warm0001"
	id, err := launcher.NewTmuxSession(ctx, project, sessionName, "pwd > "+out)
	if err != nil {
		t.Fatal(err)
	}
	if id != waiting[0] {
		t.Fatalf("NewTmuxSession opened %s, not the warm shell %s", id, waiting[0])
	}
	if session, mark, _ := paneFacts(t, bin, id); session != sessionName || mark != "" {
		t.Fatalf("the taken shell is in %q marked %q, want %q unmarked", session, mark, sessionName)
	}
	managed, err := runTmux(ctx, bin, "display-message", "-p", "-t", id, "#{?@clawdline_managed,1,0}")
	if err != nil || strings.TrimSpace(managed) != "1" {
		t.Fatalf("taken pane managed flag = %q, err = %v", strings.TrimSpace(managed), err)
	}
	sessPath, err := runTmux(ctx, bin, "display-message", "-p", "-t", id, "#{session_path}")
	if err != nil {
		t.Fatalf("session_path: %v", err)
	}
	want, _ := filepath.EvalSymlinks(project)
	if gotSess, _ := filepath.EvalSymlinks(strings.TrimSpace(sessPath)); gotSess != want {
		t.Fatalf("session_path = %q, want %q", gotSess, want)
	}
	got := strings.TrimSpace(readFile(t, out))
	if resolved, _ := filepath.EvalSymlinks(got); resolved != want {
		t.Fatalf("the launch line ran in %q, not %q", got, want)
	}
	waitFor(t, "the next warm shell", func() bool {
		next := warmPanes(t, bin)
		return len(next) == 1 && next[0] != id
	})
}

func TestWarmPutBackClosesSupersededPaneAndPartialCleanupKillsMovedPane(t *testing.T) {
	bin, _, dir := warmTmux(t)
	ctx := context.Background()
	project := filepath.Join(dir, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	warm := NewWarmShells()
	warm.Replenish(ctx, bin, project)
	first := warmPanes(t, bin)
	if len(first) != 1 {
		t.Fatalf("initial warm panes: %v", first)
	}
	// Pop first, replenish a second warm shell into the same directory, then
	// putBack the first — it must be closed rather than leaked outside MaxWarmShells.
	shell, ok := warm.takeValidated(ctx, bin, project)
	if !ok {
		t.Fatal("takeValidated did not return initial warm shell")
	}
	warm.Replenish(ctx, bin, project)
	warm.putBack(ctx, bin, project, shell)
	after := warmPanes(t, bin)
	if len(after) != 1 || after[0] == first[0] {
		t.Fatalf("superseded warm pane leaked: first=%v after=%v", first, after)
	}

	// Simulate a partial takeForSession where the warm pane moved into a target
	// session and lost @clawdline_warm before a subsequent command failed.
	moved, err := runTmux(ctx, bin, "new-session", "-d", "-s", "partial-fail", "-c", project, "-P", "-F", "#{pane_id}", "/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	movedID := strings.TrimSpace(moved)
	killMovedOrWarmPane(ctx, bin, movedID, "partial-fail")
	if _, err := runTmux(ctx, bin, "has-session", "-t", "=partial-fail"); err == nil {
		t.Fatal("partial-fail session still exists after killMovedOrWarmPane")
	}
}

func TestNewSessionDuplicateNamePreservesWarmShell(t *testing.T) {
	bin, tmux, dir := warmTmux(t)
	ctx := context.Background()
	project := filepath.Join(dir, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	warm := NewWarmShells()
	warm.Replenish(ctx, bin, project)
	waiting := warmPanes(t, bin)
	if len(waiting) != 1 {
		t.Fatalf("warm panes after replenishing: %v", waiting)
	}
	launcher := Launcher{Tmux: tmux, Warm: warm}
	// "home" already exists on the private server; duplicate session must fail
	// without consuming the warm shell.
	if _, err := launcher.NewTmuxSession(ctx, project, "home", "true"); err == nil {
		t.Fatal("duplicate session name succeeded")
	}
	after := warmPanes(t, bin)
	if len(after) != 1 || after[0] != waiting[0] {
		t.Fatalf("warm shell was lost on duplicate session refusal: before=%v after=%v", waiting, after)
	}
}
