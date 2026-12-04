package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

func TestReclaimGraceForReviewAndWriteTasks(t *testing.T) {
	b := &Broker{}

	reviewOK := Record{
		ID:        "rev-1",
		Kind:      "review",
		State:     StateSuccess,
		Isolation: "none",
	}
	if got := b.reclaimGraceFor(reviewOK); got != time.Duration(taskresource.ReviewScratchRetentionSecondsLimit)*time.Second {
		t.Fatalf("succeeded read-only review grace = %v, want %ds", got, taskresource.ReviewScratchRetentionSecondsLimit)
	}

	reviewFailed := reviewOK
	reviewFailed.State = StateFailure
	if got := b.reclaimGraceFor(reviewFailed); got != ReclaimGraceDefault {
		t.Fatalf("failed review grace = %v, want %v", got, ReclaimGraceDefault)
	}

	writeTask := Record{
		ID:        "edit-1",
		Kind:      "implement",
		State:     StateSuccess,
		Isolation: "none",
		Claims:    []string{"internal/a.go"},
	}
	if got := b.reclaimGraceFor(writeTask); got != ReclaimGraceDefault {
		t.Fatalf("write task with claims grace = %v, want %v", got, ReclaimGraceDefault)
	}

	wtTask := Record{
		ID:        "wt-1",
		Kind:      "review",
		State:     StateSuccess,
		Isolation: "worktree",
		Worktree:  &Worktree{Path: "/nonexistent/wt"},
	}
	if got := b.reclaimGraceFor(wtTask); got != ReclaimGraceDefault {
		t.Fatalf("worktree task grace = %v, want %v", got, ReclaimGraceDefault)
	}

	b.ReclaimGrace = 42 * time.Second
	if got := b.reclaimGraceFor(reviewOK); got != 42*time.Second {
		t.Fatalf("explicit broker ReclaimGrace override = %v, want 42s", got)
	}
}

func TestReclaimRootAssignmentCachesRemovesOnlyAgedVerifiedIdleGoCache(t *testing.T) {
	stateDir := t.TempDir()
	tasksDir := filepath.Join(stateDir, "tasks")
	raDir := filepath.Join(stateDir, "root-assignments")
	if err := os.MkdirAll(tasksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldTime := now.Add(-8 * 24 * time.Hour)
	freshTime := now.Add(-2 * 24 * time.Hour)

	mkCache := func(id string, withReadme bool, mod time.Time) (string, string) {
		t.Helper()
		aDir := filepath.Join(raDir, id)
		cDir := filepath.Join(aDir, "go-cache")
		artDir := filepath.Join(aDir, "artifacts")
		if err := os.MkdirAll(cDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(artDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(aDir, "ASSIGNMENT.md"), []byte("brief"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artDir, "note.md"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if withReadme {
			readme := filepath.Join(cDir, "README")
			if err := os.WriteFile(readme, []byte("This directory holds cached build artifacts.\nGo build cache\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = os.Chtimes(readme, mod, mod)
		}
		obj := filepath.Join(cDir, "00", "deadbeef-a")
		if err := os.MkdirAll(filepath.Dir(obj), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(obj, make([]byte, 1024), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(obj, mod, mod)
		_ = os.Chtimes(filepath.Dir(obj), mod, mod)
		_ = os.Chtimes(cDir, mod, mod)
		return aDir, cDir
	}

	agedDir, agedCache := mkCache("aged-valid", true, oldTime)
	_, freshCache := mkCache("fresh-valid", true, freshTime)
	_, unmarkedCache := mkCache("unmarked-old", false, oldTime)
	_, gitCache := mkCache("nested-git-old", true, oldTime)
	if err := os.MkdirAll(filepath.Join(gitCache, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(gitCache, ".git"), oldTime, oldTime)
	_ = os.Chtimes(gitCache, oldTime, oldTime)
	activeDir, activeCache := mkCache("active-old", true, oldTime)

	b := &Broker{
		Tasks: taskdir.Root{Dir: tasksDir},
		ProcessUses: func(_ context.Context, path string) string {
			if path == activeDir || path == activeCache {
				return "present"
			}
			return "absent"
		},
	}

	// Dry run identifies only aged-valid without deleting anything.
	dry := ReclaimReport{At: now}
	b.reclaimRootAssignmentCaches(context.Background(), &dry, true)
	if len(dry.Decisions) != 1 || dry.Decisions[0].Path != agedCache || dry.Decisions[0].Outcome != ReclaimWouldRemove {
		t.Fatalf("dry-run decisions = %+v, want only aged-valid would_remove", dry.Decisions)
	}
	if _, err := os.Stat(agedCache); err != nil {
		t.Fatalf("dry-run deleted %s", agedCache)
	}

	// Real sweep removes ONLY aged-valid/go-cache and preserves artifacts, ASSIGNMENT.md, and all other caches.
	real := ReclaimReport{At: now}
	b.reclaimRootAssignmentCaches(context.Background(), &real, false)
	if real.Removed != 1 || len(real.Decisions) != 1 || real.Decisions[0].Outcome != ReclaimRemoved {
		t.Fatalf("real sweep = removed:%d decisions:%+v, want 1 removed", real.Removed, real.Decisions)
	}
	if _, err := os.Stat(agedCache); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed", agedCache)
	}
	for _, mustKeep := range []string{
		filepath.Join(agedDir, "ASSIGNMENT.md"),
		filepath.Join(agedDir, "artifacts", "note.md"),
		freshCache,
		unmarkedCache,
		gitCache,
		activeCache,
	} {
		if _, err := os.Stat(mustKeep); err != nil {
			t.Fatalf("expected %s to remain untouched: %v", mustKeep, err)
		}
	}
}

func TestScanStorageBreakdownPerCategoryTimeoutIsolatesSlowBucket(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{
		filepath.Join(dir, "task-resources-v1", "shared"),
		filepath.Join(dir, "tasks", "t1"),
		filepath.Join(dir, "reports"),
	} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "task-resources-v1", "shared", "obj"), make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tasks", "t1", "x"), make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reports", "r1.json"), make([]byte, 256), 0o600); err != nil {
		t.Fatal(err)
	}

	slowMeasure := func(ctx context.Context, path string) (int64, error) {
		if filepath.Base(path) == "tasks" {
			<-ctx.Done()
			return 512, ctx.Err()
		}
		return 2048, nil
	}

	buckets, _, anyLower := scanStorageBreakdownWithMeasure(context.Background(), dir, 40*time.Millisecond, slowMeasure)
	if !anyLower {
		t.Fatalf("expected anyLower=true when tasks category timed out")
	}
	byCat := map[contract.MachineStorageCategory]contract.MachineStorageBucket{}
	for _, b := range buckets {
		byCat[b.Category] = b
	}
	tasksBucket := byCat[contract.MachineStorageCategoryTasksAndScratch]
	if tasksBucket.Known || !tasksBucket.IsLowerBound {
		t.Fatalf("tasks_and_scratch should be Known=false IsLowerBound=true on timeout, got %+v", tasksBucket)
	}
	for cat, b := range byCat {
		if cat == contract.MachineStorageCategoryTasksAndScratch {
			continue
		}
		if !b.Known || b.IsLowerBound {
			t.Errorf("category %s was starved by slow tasks bucket: %+v", cat, b)
		}
	}
	if byCat[contract.MachineStorageCategoryBuildCache].Bytes != 2048 {
		t.Errorf("build_cache bytes = %d, want 2048", byCat[contract.MachineStorageCategoryBuildCache].Bytes)
	}
}
