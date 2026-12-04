package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestReclaimStaleDevScratchesRemovesOnlyCleanDeadOrphans(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix PID liveness check")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.invalid")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	commit, err := gitOutput(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commonDir := gitCommonDir(repo)
	tmpRoot := t.TempDir()

	makeDevScratch := func(name string, pid int, dirty bool) string {
		scratch := filepath.Join(tmpRoot, "clawdline-dev-"+name)
		src := filepath.Join(scratch, "src")
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}
		runGit("worktree", "add", "--detach", "-f", src, commit)
		if dirty {
			if err := os.WriteFile(filepath.Join(src, "uncommitted.txt"), []byte("wip"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		raw, _ := json.Marshal(devScratchOwner{
			CommonDir: commonDir,
			Src:       src,
			Commit:    commit,
			PID:       pid,
			CreatedAt: time.Now().Add(-time.Hour).Unix(),
		})
		if err := os.WriteFile(filepath.Join(scratch, devOwnerFileName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return scratch
	}

	deadClean := makeDevScratch("dead-clean", 9999999, false)
	deadDirty := makeDevScratch("dead-dirty", 9999998, true)
	liveClean := makeDevScratch("live-clean", os.Getpid(), false)
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", filepath.Join(deadDirty, "src")).Run()
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", filepath.Join(liveClean, "src")).Run()
	})

	if got := reclaimStaleDevScratches(repo, tmpRoot); got != 1 {
		t.Fatalf("reclaimStaleDevScratches = %d, want 1", got)
	}
	if _, err := os.Stat(deadClean); !os.IsNotExist(err) {
		t.Fatalf("deadClean still exists: %v", err)
	}
	for _, keep := range []string{deadDirty, liveClean} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}
