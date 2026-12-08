package resourcesvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/repository"
)

func initWorktreeEffectRepo(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	repo := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(repo, "no-global-config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.invalid",
			"LC_ALL=C",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "initial")
	head := run("rev-parse", "HEAD")
	return repo, head
}

// PRE-02 regression: if the branch exists on a DIFFERENT worktree while the
// target path is a plain directory (or another worktree on a different branch),
// RunWorktreeEffect must refuse instead of falsely reporting done "already there".
func TestRunWorktreeEffectRequiresPathAndBranchOnSameEntry(t *testing.T) {
	ctx := context.Background()
	repo, head := initWorktreeEffectRepo(t)
	g := git.New()
	svc := Service{Git: g}
	branch := "clawdline/task/11111111-1111-4111-8111-111111111111"

	// Put <branch> on a different worktree.
	otherWT := filepath.Join(t.TempDir(), "other-wt")
	if err := g.AddWorktree(ctx, repo, otherWT, branch, head); err != nil {
		t.Fatal(err)
	}

	// 1. Target path is a plain directory while <branch> exists elsewhere.
	plainDir := filepath.Join(t.TempDir(), "plain-target")
	if err := os.MkdirAll(plainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(model.WorktreeEffect{
		Repository: repo,
		Path:       plainDir,
		Branch:     branch,
		Base:       head,
	})
	state, outcome, events := svc.RunWorktreeEffect(ctx, ledger.Effect{Subject: "task-1", Payload: raw})
	if state != ledger.EffectFailed {
		t.Fatalf("plain dir + branch elsewhere: state=%q outcome=%q, want failed", state, outcome)
	}
	if len(events) != 1 || events[0].Kind != "task.worktree.failed" {
		t.Fatalf("events = %+v, want task.worktree.failed", events)
	}

	// 2. Target path is a worktree of the same repo on a DIFFERENT branch.
	wrongBranchWT := filepath.Join(t.TempDir(), "wrong-branch-wt")
	if err := g.AddWorktree(ctx, repo, wrongBranchWT, "clawdline/task/22222222-2222-4222-8222-222222222222", head); err != nil {
		t.Fatal(err)
	}
	rawWrongBranch, _ := json.Marshal(model.WorktreeEffect{
		Repository: repo,
		Path:       wrongBranchWT,
		Branch:     branch,
		Base:       head,
	})
	state, outcome, _ = svc.RunWorktreeEffect(ctx, ledger.Effect{Subject: "task-1", Payload: rawWrongBranch})
	if state != ledger.EffectFailed {
		t.Fatalf("worktree on wrong branch: state=%q outcome=%q, want failed", state, outcome)
	}

	// 3. Real recovery: target path AND exact branch belong to the SAME worktree entry.
	rawSame, _ := json.Marshal(model.WorktreeEffect{
		Repository: repo,
		Path:       otherWT,
		Branch:     branch,
		Base:       head,
	})
	state, outcome, events = svc.RunWorktreeEffect(ctx, ledger.Effect{Subject: "task-1", Payload: rawSame})
	if state != ledger.EffectDone || outcome != "already there" {
		t.Fatalf("same worktree entry: state=%q outcome=%q, want done / already there", state, outcome)
	}
	if len(events) != 1 || events[0].Kind != "task.worktree.added" {
		t.Fatalf("events = %+v, want task.worktree.added", events)
	}
}

type failingWorktreesGit struct {
	GitPort
	err error
}

func (f failingWorktreesGit) Worktrees(context.Context, string) ([]repository.WorktreeEntry, error) {
	return nil, f.err
}

func TestRunWorktreeEffectFailsWhenWorktreesUnreadable(t *testing.T) {
	ctx := context.Background()
	target := t.TempDir()
	svc := Service{Git: failingWorktreesGit{err: errors.New("git worktree list failed")}}
	raw, _ := json.Marshal(model.WorktreeEffect{
		Repository: t.TempDir(),
		Path:       target,
		Branch:     "clawdline/task/33333333-3333-4333-8333-333333333333",
		Base:       strings.Repeat("a", 40),
	})
	state, outcome, events := svc.RunWorktreeEffect(ctx, ledger.Effect{Subject: "task-3", Payload: raw})
	if state != ledger.EffectFailed || !strings.Contains(outcome, "git worktree list failed") {
		t.Fatalf("unreadable worktree list: state=%q outcome=%q", state, outcome)
	}
	if len(events) != 1 || events[0].Kind != "task.worktree.failed" {
		t.Fatalf("events = %+v, want task.worktree.failed", events)
	}
}
