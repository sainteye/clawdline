package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

func TestReclaimGraceForReviewAndWriteTasks(t *testing.T) {
	b := New(Config{})

	reviewOK := brokerstate.Record{
		ID:        "rev-1",
		Kind:      "review",
		State:     model.StateSuccess,
		Isolation: brokerstate.IsolationNone,
		Claims:    []string{}, // explicitly empty declared writes
	}
	if got := b.Ledger.ReclaimGraceFor(reviewOK); got != time.Duration(taskresource.ReviewScratchRetentionSecondsLimit)*time.Second {
		t.Fatalf("succeeded read-only review grace = %v, want %ds", got, taskresource.ReviewScratchRetentionSecondsLimit)
	}

	// Nil Claims (unknown declared writes) must stay on 24h default.
	nilClaims := reviewOK
	nilClaims.Claims = nil
	if got := b.Ledger.ReclaimGraceFor(nilClaims); got != resourcesvc.ReclaimGraceDefault {
		t.Fatalf("nil-claims review grace = %v, want %v", got, resourcesvc.ReclaimGraceDefault)
	}

	// Callback tasks must stay on 24h default even with empty Claims.
	cbTask := reviewOK
	cbTask.Callback = &model.Callback{}
	if got := b.Ledger.ReclaimGraceFor(cbTask); got != resourcesvc.ReclaimGraceDefault {
		t.Fatalf("callback task grace = %v, want %v", got, resourcesvc.ReclaimGraceDefault)
	}

	// Non-read-only kind (e.g. implement) must stay on 24h default even with empty Claims.
	implEmpty := reviewOK
	implEmpty.Kind = "implement"
	if got := b.Ledger.ReclaimGraceFor(implEmpty); got != resourcesvc.ReclaimGraceDefault {
		t.Fatalf("implement task grace = %v, want %v", got, resourcesvc.ReclaimGraceDefault)
	}

	reviewFailed := reviewOK
	reviewFailed.State = model.StateFailure
	if got := b.Ledger.ReclaimGraceFor(reviewFailed); got != resourcesvc.ReclaimGraceDefault {
		t.Fatalf("failed review grace = %v, want %v", got, resourcesvc.ReclaimGraceDefault)
	}

	writeTask := brokerstate.Record{
		ID:        "edit-1",
		Kind:      "review",
		State:     model.StateSuccess,
		Isolation: brokerstate.IsolationNone,
		Claims:    []string{"internal/a.go"},
	}
	if got := b.Ledger.ReclaimGraceFor(writeTask); got != resourcesvc.ReclaimGraceDefault {
		t.Fatalf("task with write claims grace = %v, want %v", got, resourcesvc.ReclaimGraceDefault)
	}

	wtTask := brokerstate.Record{
		ID:        "wt-1",
		Kind:      "review",
		State:     model.StateSuccess,
		Isolation: brokerstate.IsolationWorktree,
		Claims:    []string{},
		Worktree:  &brokerstate.Worktree{Path: "/nonexistent/wt"},
	}
	if got := b.Ledger.ReclaimGraceFor(wtTask); got != resourcesvc.ReclaimGraceDefault {
		t.Fatalf("worktree task grace = %v, want %v", got, resourcesvc.ReclaimGraceDefault)
	}

	b.Ledger.Resources.ReclaimGrace = 42 * time.Second
	if got := b.Ledger.ReclaimGraceFor(reviewOK); got != 42*time.Second {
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

	validEntry := strings.Repeat("a", 64) + "-a"
	mkCache := func(id string, readmeBody string, cacheMod, parentMod time.Time) (string, string) {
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
		brief := filepath.Join(aDir, "ASSIGNMENT.md")
		if err := os.WriteFile(brief, []byte("brief"), 0o600); err != nil {
			t.Fatal(err)
		}
		note := filepath.Join(artDir, "note.md")
		if err := os.WriteFile(note, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if readmeBody != "" {
			readme := filepath.Join(cDir, "README")
			if err := os.WriteFile(readme, []byte(readmeBody), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = os.Chtimes(readme, cacheMod, cacheMod)
		}
		trimTxt := filepath.Join(cDir, "trim.txt")
		if err := os.WriteFile(trimTxt, []byte("1700000000"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(trimTxt, cacheMod, cacheMod)

		obj := filepath.Join(cDir, "00", validEntry)
		if err := os.MkdirAll(filepath.Dir(obj), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(obj, make([]byte, 1024), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(obj, cacheMod, cacheMod)
		_ = os.Chtimes(filepath.Dir(obj), cacheMod, cacheMod)
		_ = os.Chtimes(cDir, cacheMod, cacheMod)
		_ = os.Chtimes(brief, parentMod, parentMod)
		_ = os.Chtimes(note, parentMod, parentMod)
		_ = os.Chtimes(artDir, parentMod, parentMod)
		_ = os.Chtimes(aDir, parentMod, parentMod)
		return aDir, cDir
	}

	realReadme := resourcesvc.GoBuildCacheMarker + "\nSee go help cache.\n"
	agedDir, agedCache := mkCache("aged-valid", realReadme, oldTime, oldTime)
	_, freshCache := mkCache("fresh-valid", realReadme, freshTime, freshTime)
	_, recentParentCache := mkCache("recent-parent", realReadme, oldTime, freshTime)
	_, unmarkedCache := mkCache("unmarked-old", "not a go cache\n", oldTime, oldTime)
	_, foreignFileCache := mkCache("foreign-file-old", realReadme, oldTime, oldTime)
	if err := os.WriteFile(filepath.Join(foreignFileCache, "user-notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(foreignFileCache, "user-notes.txt"), oldTime, oldTime)
	_ = os.Chtimes(foreignFileCache, oldTime, oldTime)

	activeDir, activeCache := mkCache("active-old", realReadme, oldTime, oldTime)

	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Resources: resourcesvc.Service{Tasks: taskdir.Root{Dir: tasksDir}},
		},
		Host: brokerstate.SessionHost{
			Processes: &brokerstate.ProcessPortFuncs{
				OnUses: func(_ context.Context, path string) string {
					if path == activeDir || path == activeCache {
						return "present"
					}
					return "absent"
				},
			},
		},
	})

	// Dry run reports the exact same Removed count and BytesFreed as a real run without deleting anything.
	dry := resourcesvc.ReclaimReport{At: now}
	b.ResourceService().ReclaimRootAssignmentCaches(context.Background(), &dry, brokerstate.RootAssignmentCacheRetentionSecondsLimit*time.Second, true)
	if dry.Removed != 1 || dry.BytesFreed < 1024 || dry.Kept != 5 {
		t.Fatalf("dry-run summary = removed:%d bytes:%d kept:%d decisions:%+v", dry.Removed, dry.BytesFreed, dry.Kept, dry.Decisions)
	}
	if _, err := os.Stat(agedCache); err != nil {
		t.Fatalf("dry-run deleted %s", agedCache)
	}

	// Real sweep removes ONLY aged-valid/go-cache and preserves artifacts, ASSIGNMENT.md, and all other caches.
	real := resourcesvc.ReclaimReport{At: now}
	b.ResourceService().ReclaimRootAssignmentCaches(context.Background(), &real, brokerstate.RootAssignmentCacheRetentionSecondsLimit*time.Second, false)
	if real.Removed != 1 || real.BytesFreed != dry.BytesFreed || real.Kept != 5 {
		t.Fatalf("real sweep = removed:%d bytes:%d kept:%d (dry bytes:%d)", real.Removed, real.BytesFreed, real.Kept, dry.BytesFreed)
	}
	if _, err := os.Stat(agedCache); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed", agedCache)
	}
	for _, mustKeep := range []string{
		filepath.Join(agedDir, "ASSIGNMENT.md"),
		filepath.Join(agedDir, "artifacts", "note.md"),
		freshCache,
		recentParentCache,
		unmarkedCache,
		filepath.Join(foreignFileCache, "user-notes.txt"),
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

	buckets, _, anyLower := resourcesvc.ScanStorageBreakdown(context.Background(), dir, 40*time.Millisecond, slowMeasure)
	if !anyLower {
		t.Fatalf("expected anyLower=true when tasks category timed out")
	}
	byCat := map[contract.MachineStorageCategory]contract.MachineStorageBucket{}
	for _, b := range buckets {
		byCat[b.Category] = b
	}
	tasksBucket := byCat[contract.MachineStorageCategoryTasksAndScratch]
	if tasksBucket.Known || !tasksBucket.IsLowerBound || tasksBucket.ItemCount != 0 {
		t.Fatalf("tasks_and_scratch should be Known=false IsLowerBound=true ItemCount=0 on timeout, got %+v", tasksBucket)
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
