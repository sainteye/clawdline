package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// What the broker needs to ask a repository: where it is, whether a branch
// exists, whether it has been merged, whether a checkout is dirty, and how many
// commits a delivery branch carries.
//
// Every answer comes from git itself, and every one of them distinguishes "no"
// from "I could not ask". That distinction is the whole point: an inventory
// that turns an unreadable repository into `droppable` deletes somebody's work,
// so unknown is carried as unknown all the way to the wire, where it reads as
// `null` and keeps the row visible.

// CommonDir identifies the Git repository shared by a checkout and its linked worktrees.
func (g *Git) CommonDir(ctx context.Context, dir string) (string, error) {
	common, err := g.runIn(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(common) {
		return "", fmt.Errorf("git did not return an absolute common directory")
	}
	return filepath.Clean(common), nil
}

// Toplevel resolves a directory to the repository that owns it — the **main**
// worktree, not a linked one.
//
// A task working in a linked worktree must be arbitrated against the tasks in
// the repository it came from, and `--show-toplevel` inside a linked worktree
// answers with the linked checkout. `--git-common-dir` is the one that is
// shared, and its parent is the main worktree.
func (g *Git) Toplevel(ctx context.Context, dir string) (string, error) {
	common, err := g.CommonDir(ctx, dir)
	if err != nil {
		return "", err
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), nil
	}
	// A bare repository, or a `.git` file layout this does not recognise: fall
	// back to the checkout's own top level rather than inventing a parent.
	top, err := g.runIn(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return filepath.Clean(top), nil
}

// AddWorktree creates an isolated checkout on a new branch at base.
//
// `--no-track` because the branch is a delivery, not a follower: a branch that
// tracks the base will report itself behind the moment anybody else lands, and
// "behind" is not a fact about this task.
func (g *Git) AddWorktree(ctx context.Context, repo, path, branch, base string) error {
	_, err := g.run(ctx, repo, "worktree", "add", "--no-track", "-b", branch, path, base)
	return err
}

// AddDetachedWorktree creates a checkout pinned to an exact commit and no
// movable branch. Verification checkers use it so repository HEAD movement
// after admission cannot change what they inspect.
func (g *Git) AddDetachedWorktree(ctx context.Context, repo, path, commit string) error {
	_, err := g.run(ctx, repo, "worktree", "add", "--detach", path, commit)
	return err
}

// RemoveWorktree takes a checkout away, leaving the branch.
func (g *Git) RemoveWorktree(ctx context.Context, repo, path string) error {
	_, err := g.run(ctx, repo, "worktree", "remove", "--force", path)
	return err
}

// RemoveCleanWorktree lets Git refuse a checkout that changes before removal.
func (g *Git) RemoveCleanWorktree(ctx context.Context, repo, path string) error {
	_, err := g.run(ctx, repo, "worktree", "remove", path)
	return err
}

// BranchExists asks whether a local branch is there. The third answer — the
// listing failed — is `false, false`, and no caller may read that as absence.
func (g *Git) BranchExists(ctx context.Context, repo, branch string) (exists bool, known bool) {
	out, err := g.run(ctx, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/"+branch)
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(out) != "", true
}

// Merged is whether every commit on branch is already on target.
func (g *Git) Merged(ctx context.Context, repo, branch, target string) (merged bool, known bool) {
	cmd := exec.CommandContext(ctx, g.Binary, "-C", repo,
		"merge-base", "--is-ancestor", "refs/heads/"+branch, target)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	if err := cmd.Run(); err != nil {
		// Only exit 1 means two readable commits that are not ancestors.
		// Missing/invalid refs and other failures remain unknown; they do
		// not require two separate rev-parse processes to distinguish.
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return false, true
		}
		return false, false
	}
	return true, true
}

// UpstreamRemote is the remote a local branch tracks (`branch.<name>.remote`),
// or "" when it tracks none or tracks another local branch. An error is "could
// not ask", never "tracks none".
func (g *Git) UpstreamRemote(ctx context.Context, repo, branch string) (string, error) {
	out, err := g.run(ctx, repo, "for-each-ref", "--format=%(upstream:remotename)", "--end-of-options", "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	if out == "." {
		return "", nil
	}
	return out, nil
}

// BranchesContaining names every local branch whose history holds commit,
// without the `refs/heads/` prefix. An error is "could not ask", never "no
// branch has it".
func (g *Git) BranchesContaining(ctx context.Context, repo, commit string) ([]string, error) {
	if commit == "" || strings.HasPrefix(commit, "-") {
		return nil, fmt.Errorf("%q is not a commit to ask about", commit)
	}
	out, err := g.run(ctx, repo, "for-each-ref", "--format=%(refname)", "--contains", commit, "refs/heads/")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimPrefix(strings.TrimSpace(line), "refs/heads/"); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// Commits counts what a delivery branch carries over the commit it started
// from.
func (g *Git) Commits(ctx context.Context, repo, base, branch string) (int, bool) {
	if base == "" || branch == "" {
		return 0, false
	}
	out, err := g.run(ctx, repo, "rev-list", "--count", base+".."+branch)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, false
	}
	return n, true
}

// PatchesIn reports, for the commits base..head, how many have no
// patch-equivalent commit reachable from upstream (git cherry, which compares
// patch-ids) and how many it compared. Merge commits are not compared.
func (g *Git) PatchesIn(ctx context.Context, repo, upstream, head, base string) (missing, total int, err error) {
	out, err := g.run(ctx, repo, "cherry", upstream, head, base)
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "+ "):
			missing++
			total++
		case strings.HasPrefix(line, "- "):
			total++
		}
	}
	return missing, total, nil
}

// UpstreamEquivalents names the commits on upstream, past base, whose patch
// matches one of head's (git log --cherry-mark, which compares patch-ids as
// git cherry does): the commits a cherry-picked or rebased delivery reached
// its target as. Merge commits are not compared.
func (g *Git) UpstreamEquivalents(ctx context.Context, repo, upstream, head, base string) ([]string, error) {
	out, err := g.run(ctx, repo, "log", "--cherry-mark", "--left-only", "--no-merges", "--format=%m %H",
		"--end-of-options", upstream+"..."+head, "^"+base)
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, line := range strings.Split(out, "\n") {
		if c, ok := strings.CutPrefix(strings.TrimSpace(line), "= "); ok && c != "" {
			commits = append(commits, c)
		}
	}
	return commits, nil
}

// Dirty reports uncommitted changes in a checkout, tracked or not.
func (g *Git) Dirty(ctx context.Context, worktree string) (dirty bool, known bool) {
	out, err := g.runIn(ctx, worktree, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(out) != "", true
}

// CleanForClose includes in-progress Git operations that a clean status can hide.
func (g *Git) CleanForClose(ctx context.Context, checkout string) (clean, known bool) {
	status, err := g.runIn(ctx, checkout, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil || status != "" {
		return false, err == nil
	}
	paths, err := g.runIn(ctx, checkout, "rev-parse", "--path-format=absolute",
		"--git-path", "MERGE_HEAD", "--git-path", "CHERRY_PICK_HEAD", "--git-path", "REVERT_HEAD",
		"--git-path", "rebase-merge", "--git-path", "rebase-apply", "--git-path", "sequencer", "--git-path", "BISECT_START")
	if err != nil || paths == "" {
		return false, false
	}
	for _, path := range strings.Split(paths, "\n") {
		if !filepath.IsAbs(path) {
			return false, false
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return false, err == nil
		}
	}
	return true, true
}

// ResolveCommit turns a caller's text into the commit git says it names.
//
// `--end-of-options` is not decoration: without it a ref beginning with `-` is
// read by git as a flag, and the caller chose that string.
func (g *Git) ResolveCommit(ctx context.Context, repo, rev string) (string, error) {
	return g.run(ctx, repo, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
}

// ValidBranchName is `git check-ref-format --branch`, asked of git rather than
// guessed at with a regular expression.
func (g *Git) ValidBranchName(ctx context.Context, name string) bool {
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	cmd := exec.CommandContext(ctx, g.Binary, "check-ref-format", "--branch", name)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	return cmd.Run() == nil
}

// runIn is run with the working directory set rather than `-C`, for the two
// questions that are about a directory rather than about a repository.
func (g *Git) runIn(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, g.Binary, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// WorktreeCommitSince returns the newest commit made in this checkout, as
// recorded by its own HEAD reflog. Moving the checkout to someone else's
// commit does not establish that its owner made that commit.
func (g *Git) WorktreeCommitSince(ctx context.Context, dir string, since int64) (string, error) {
	return g.run(ctx, dir, "log", "-g", "-1", "--format=%H", "--since=@"+strconv.FormatInt(since, 10),
		"--grep-reflog=^commit[: (]", "HEAD", "--")
}
