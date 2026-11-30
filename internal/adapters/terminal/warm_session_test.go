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
	got := strings.TrimSpace(readFile(t, out))
	want, _ := filepath.EvalSymlinks(project)
	if resolved, _ := filepath.EvalSymlinks(got); resolved != want {
		t.Fatalf("the launch line ran in %q, not %q", got, want)
	}
	waitFor(t, "the next warm shell", func() bool {
		next := warmPanes(t, bin)
		return len(next) == 1 && next[0] != id
	})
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
