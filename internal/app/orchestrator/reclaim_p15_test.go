package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGitCmd(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "README.md")
	runGitCmd(t, repo, "commit", "-m", "initial")
	return repo
}

func TestReclaimMergedTaskBranchesCASAndProtections(t *testing.T) {
	ctx := context.Background()
	state := t.TempDir()
	st, err := store.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	repo := initTestRepo(t)
	g := git.New()

	now := time.Now().UTC()
	oldLanded := now.Add(-time.Duration(beatsvc.MergedBranchRetentionSecondsLimit+3600) * time.Second)
	recentLanded := now.Add(-24 * time.Hour)

	// 1. Eligible: landed >7d, merged into main, no worktree checked out.
	idEligible := "11111111-1111-4111-8111-111111111111"
	runGitCmd(t, repo, "checkout", "-b", "clawdline/task/"+idEligible)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "a.txt")
	runGitCmd(t, repo, "commit", "-m", "task a")
	runGitCmd(t, repo, "checkout", "main")
	runGitCmd(t, repo, "merge", "--no-ff", "clawdline/task/"+idEligible, "-m", "merge a")

	// 2. Recent (<7d): must be kept.
	idRecent := "22222222-2222-4222-8222-222222222222"
	runGitCmd(t, repo, "branch", "clawdline/task/"+idRecent, "main")

	// 3. Incorporated (squash): must be kept.
	idSquash := "33333333-3333-4333-8333-333333333333"
	runGitCmd(t, repo, "branch", "clawdline/task/"+idSquash, "main")

	// 4. Extra unmerged commit on branch: must be kept (WhyBranchNotAncestor).
	idUnmerged := "44444444-4444-4444-8444-444444444444"
	runGitCmd(t, repo, "checkout", "-b", "clawdline/task/"+idUnmerged)
	if err := os.WriteFile(filepath.Join(repo, "extra.txt"), []byte("extra\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "extra.txt")
	runGitCmd(t, repo, "commit", "-m", "extra unmerged")
	runGitCmd(t, repo, "checkout", "main")

	// 5. Checked out in a worktree: must be kept (WhyBranchCheckedOut).
	idCheckedOut := "55555555-5555-4555-8555-555555555555"
	wtCheckedOut := filepath.Join(t.TempDir(), "wt-checked-out")
	runGitCmd(t, repo, "worktree", "add", "-b", "clawdline/task/"+idCheckedOut, wtCheckedOut, "main")

	// 6. Non-task user branch: must never be touched.
	runGitCmd(t, repo, "branch", "fix/person-branch", "main")

	// 7. Ambiguous tag named "main" pointing at unmerged task branch: must NOT fool IsAncestor.
	runGitCmd(t, repo, "tag", "main", "clawdline/task/"+idUnmerged)

	// 8. DeleteRefCAS must refuse symbolic refs, non-UUID refs, and non-hex OIDs.
	idSym := "66666666-6666-4666-8666-666666666666"
	runGitCmd(t, repo, "symbolic-ref", "refs/heads/clawdline/task/"+idSym, "refs/heads/main")
	mainSHA, err := g.RefCommit(ctx, repo, "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.DeleteRefCAS(ctx, repo, "refs/heads/clawdline/task/"+idSym, mainSHA, "refs/heads/main", mainSHA); err == nil {
		t.Fatal("DeleteRefCAS must refuse symbolic ref")
	}
	if _, err := g.RefCommit(ctx, repo, "refs/heads/main"); err != nil {
		t.Fatalf("main was harmed by symbolic ref DeleteRefCAS: %v", err)
	}
	if err := g.DeleteRefCAS(ctx, repo, "refs/heads/clawdline/task/not-a-uuid", mainSHA, "refs/heads/main", mainSHA); err == nil {
		t.Fatal("DeleteRefCAS must refuse non-UUID ref")
	}
	if err := g.DeleteRefCAS(ctx, repo, "refs/heads/clawdline/task/"+idRecent, "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz", "refs/heads/main", mainSHA); err == nil {
		t.Fatal("DeleteRefCAS must refuse non-hex OID")
	}

	records := []brokerstate.Record{
		{ID: idEligible, State: model.StateSuccess, FinishedAt: oldLanded, Worktree: &brokerstate.Worktree{Repository: repo, Branch: "clawdline/task/" + idEligible}, Landing: &brokerstate.Landing{State: model.LandingLanded, Target: "main", At: oldLanded}},
		{ID: idRecent, State: model.StateSuccess, FinishedAt: recentLanded, Worktree: &brokerstate.Worktree{Repository: repo, Branch: "clawdline/task/" + idRecent}, Landing: &brokerstate.Landing{State: model.LandingLanded, Target: "main", At: recentLanded}},
		{ID: idSquash, State: model.StateSuccess, FinishedAt: oldLanded, Worktree: &brokerstate.Worktree{Repository: repo, Branch: "clawdline/task/" + idSquash}, Landing: &brokerstate.Landing{State: model.LandingIncorporated, Target: "main", At: oldLanded}},
		{ID: idUnmerged, State: model.StateSuccess, FinishedAt: oldLanded, Worktree: &brokerstate.Worktree{Repository: repo, Branch: "clawdline/task/" + idUnmerged}, Landing: &brokerstate.Landing{State: model.LandingLanded, Target: "main", At: oldLanded}},
		{ID: idCheckedOut, State: model.StateSuccess, FinishedAt: oldLanded, Worktree: &brokerstate.Worktree{Repository: repo, Branch: "clawdline/task/" + idCheckedOut}, Landing: &brokerstate.Landing{State: model.LandingLanded, Target: "main", At: oldLanded}},
	}

	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Git: g},
			Clock:     func() time.Time { return now },
		},
	})
	rep := resourcesvc.ReclaimReport{At: now}
	b.Maintenance.ReclaimMergedBranches(ctx, records, &rep, false)

	if _, err := g.RefCommit(ctx, repo, "refs/heads/clawdline/task/"+idEligible); err == nil {
		t.Fatalf("eligible merged task branch should have been deleted")
	}
	for _, keepRef := range []string{
		"refs/heads/clawdline/task/" + idRecent,
		"refs/heads/clawdline/task/" + idSquash,
		"refs/heads/clawdline/task/" + idUnmerged,
		"refs/heads/clawdline/task/" + idCheckedOut,
		"refs/heads/fix/person-branch",
	} {
		if _, err := g.RefCommit(ctx, repo, keepRef); err != nil {
			t.Fatalf("expected %s to remain, err=%v", keepRef, err)
		}
	}
}

type rewindBeforeDeleteGit struct {
	resourcesvc.GitPort
	onBeforeDelete func()
	rewound        bool
}

func (g *rewindBeforeDeleteGit) DeleteRefCAS(ctx context.Context, repo, ref, expectedCommit, targetRef, expectedTargetCommit string) error {
	if !g.rewound && g.onBeforeDelete != nil {
		g.rewound = true
		g.onBeforeDelete()
	}
	return g.GitPort.DeleteRefCAS(ctx, repo, ref, expectedCommit, targetRef, expectedTargetCommit)
}

// PRE-03 end-to-end regression: if the landing target ref rewinds between
// ancestry verification (and MarkReclaim) and DeleteRefCAS, the atomic ref
// transaction aborts and preserves the task branch.
func TestReclaimMergedTaskBranchesPreservesBranchWhenTargetRewindsBeforeDelete(t *testing.T) {
	ctx := context.Background()
	state := t.TempDir()
	st, err := store.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	repo := initTestRepo(t)
	g := git.New()

	baseSHA, err := g.RefCommit(ctx, repo, "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	taskID := "77777777-7777-4777-8777-777777777777"
	branch := "clawdline/task/" + taskID
	runGitCmd(t, repo, "checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(repo, "work.txt"), []byte("important\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "work.txt")
	runGitCmd(t, repo, "commit", "-m", "task work")
	taskSHA, err := g.RefCommit(ctx, repo, "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "checkout", "main")
	runGitCmd(t, repo, "merge", "--no-ff", branch, "-m", "merge task")

	now := time.Now().UTC()
	oldLanded := now.Add(-time.Duration(beatsvc.MergedBranchRetentionSecondsLimit+3600) * time.Second)
	records := []brokerstate.Record{{
		ID:         taskID,
		State:      model.StateSuccess,
		FinishedAt: oldLanded,
		Worktree:   &brokerstate.Worktree{Repository: repo, Branch: branch},
		Landing:    &brokerstate.Landing{State: model.LandingLanded, Target: "main", At: oldLanded},
	}}

	hookedGit := &rewindBeforeDeleteGit{
		GitPort: g,
		onBeforeDelete: func() {
			runGitCmd(t, repo, "reset", "--hard", baseSHA)
		},
	}
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Git: hookedGit},
			Clock:     func() time.Time { return now },
		},
	})
	rep := resourcesvc.ReclaimReport{At: now}
	b.Maintenance.ReclaimMergedBranches(ctx, records, &rep, false)

	gotSHA, err := g.RefCommit(ctx, repo, "refs/heads/"+branch)
	if err != nil || gotSHA != taskSHA {
		t.Fatalf("task branch must be preserved when target rewinds before delete: sha=%q err=%v", gotSHA, err)
	}
	if rep.Removed != 0 || rep.Kept != 1 || len(rep.Decisions) != 1 || rep.Decisions[0].Reason != beatsvc.WhyBranchChanged {
		t.Fatalf("unexpected reclaim report: %+v", rep)
	}
}

func TestReclaimRootWorktreesRemovesOldCleanLandedOnly(t *testing.T) {
	ctx := context.Background()
	state := t.TempDir()
	tasksDir := filepath.Join(state, "tasks")
	rootWTDir := filepath.Join(state, "root-worktrees")
	if err := os.MkdirAll(tasksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootWTDir, 0o700); err != nil {
		t.Fatal(err)
	}
	repo := initTestRepo(t)
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	g := git.New()
	now := time.Now().UTC()
	oldTime := now.Add(-time.Duration(brokerstate.RootWorktreeRetentionSecondsLimit+3600) * time.Second)

	makeRootWT := func(name string, created time.Time, dirty bool) string {
		wtPath := filepath.Join(rootWTDir, name)
		runGitCmd(t, repo, "worktree", "add", "--detach", wtPath, "main")
		if dirty {
			if err := os.WriteFile(filepath.Join(wtPath, "draft.txt"), []byte("wip"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		realWT, err := filepath.EvalSymlinks(wtPath)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(resourcesvc.RootWorktreeOwnerRecord{
			Kind:       "root_checkout",
			Repository: realRepo,
			Path:       realWT,
			CreatedAt:  created.Unix(),
		})
		if err := os.WriteFile(filepath.Join(rootWTDir, name+".owner.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(wtPath, created, created); err != nil {
			t.Fatal(err)
		}
		return wtPath
	}

	oldClean := makeRootWT("old-clean", oldTime, false)
	oldDirty := makeRootWT("old-dirty", oldTime, true)
	recentClean := makeRootWT("recent-clean", now.Add(-24*time.Hour), false)

	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.Root{Dir: tasksDir}, Git: g},
			Clock:     func() time.Time { return now },
		},
		Host: brokerstate.SessionHost{
			Processes: &brokerstate.ProcessPortFuncs{
				OnUses: func(context.Context, string) string {
					return "absent"
				},
			},
		},
	})
	rep := resourcesvc.ReclaimReport{At: now}
	b.ResourceService().ReclaimRootWorktrees(ctx, &rep, brokerstate.RootWorktreeRetentionSecondsLimit*time.Second, false)

	if _, err := os.Stat(oldClean); !os.IsNotExist(err) {
		t.Fatalf("old clean landed root-worktree should be removed: %v", err)
	}
	if _, err := os.Stat(oldClean + ".owner.json"); !os.IsNotExist(err) {
		t.Fatalf("owner record for removed root-worktree should be removed: %v", err)
	}
	for _, keep := range []string{oldDirty, recentClean} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}
}
