package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// An archived task whose checkout was removed outside the broker has no
// clean-checkout receipt. It cannot offer disposal, regardless of Git refs.
func archivedInventory(t *testing.T, count int) (*Broker, context.Context, string) {
	t.Helper()
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	base := gitIn(t, repo, "rev-parse", "HEAD")
	for i := 0; i < count; i++ {
		r := Record{Protocol: Protocol, ID: fmt.Sprintf("a9000000-0000-4000-8000-%012d", i), Assistant: "claude", Title: "Archived task", State: StateSuccess, CreatedAt: time.Now(), ProjectDir: repo, Repository: repo,
			Worktree: &Worktree{Repository: repo, Path: filepath.Join(b.Dir, "removed", fmt.Sprint(i)), Branch: "main", Base: base, Head: base},
			Landing:  &Landing{State: LandingLanded, Target: "main"},
		}
		if err := b.save(ctx, r, HashSecret("s"), "task.test"); err != nil {
			t.Fatal(err)
		}
	}
	return b, ctx, repo
}

func TestArchivedInventoryDoesNotRecheckGit(t *testing.T) {
	b, ctx, repo := archivedInventory(t, 32)
	trace := filepath.Join(t.TempDir(), "git-trace.jsonl")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	inv, err := b.ReadInventory(ctx, repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Live)+len(inv.Unlanded)+len(inv.Droppable)+len(inv.Unreadable) != 0 {
		t.Fatalf("archived tasks became actionable: %+v", inv)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	commands := 0
	for _, line := range bytes.Split(data, []byte("\n")) {
		var event struct {
			Event string `json:"event"`
		}
		if json.Unmarshal(line, &event) == nil && event.Event == "start" {
			commands++
		}
	}
	// The sole Git read resolves the repository. Retired checkouts with no
	// cleanup receipt cannot become disposal candidates by inspecting refs.
	if commands != 1 {
		t.Fatalf("archived inventory ran %d Git commands; want only repository resolution", commands)
	}
}

func TestArchivedInventoryTiming(t *testing.T) {
	if testing.Short() {
		t.Skip("timing experiment")
	}
	b, ctx, repo := archivedInventory(t, 128)
	for i := 0; i < 3; i++ {
		start := time.Now()
		inv, err := b.ReadInventory(ctx, repo, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(inv.Live)+len(inv.Unlanded)+len(inv.Droppable)+len(inv.Unreadable) != 0 {
			t.Fatal("archived inventory is actionable")
		}
		t.Logf("archived=128 sample=%d elapsed=%s", i, time.Since(start))
	}
}

// The fast path must not hide unresolved landings or a checkout that has
// reappeared since it was reclaimed. Git failures must withhold disposal.
func TestArchivedInventoryKeepsCleanupAndLandingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		landing    LandingState
		receipt    string
		checkout   bool
		brokenGit  bool
		want       Visibility
		disposable bool
	}{
		{name: "settled without receipt", landing: LandingLanded, want: VisibilitySettled},
		{name: "preserved changes", landing: LandingLanded, receipt: ReclaimPreserved, want: VisibilitySettled},
		{name: "clean removal receipt", landing: LandingLanded, receipt: ReclaimRemoved, want: VisibilitySettled, disposable: true},
		{name: "pending without receipt", landing: LandingPending, want: VisibilityUnlanded},
		{name: "pending with clean receipt", landing: LandingPending, receipt: ReclaimRemoved, want: VisibilityUnlanded},
		{name: "legacy without landing", want: VisibilityUnlanded},
		{name: "checkout recreated dirty", landing: LandingLanded, receipt: ReclaimRemoved, checkout: true, want: VisibilitySettled},
		{name: "Git unavailable", landing: LandingLanded, receipt: ReclaimRemoved, brokenGit: true, want: VisibilitySettled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ctx, _ := archivedInventory(t, 1)
			records, _, err := b.Records(ctx)
			if err != nil {
				t.Fatal(err)
			}
			r := records[0]
			if tc.landing == "" {
				r.Landing = nil
			} else {
				r.Landing.State = tc.landing
			}
			r.ChildTerminalID = "%77"
			r.ChildBackend = "tmux"
			b.keepReading(reading{sessions: map[string]session.Session{"%1": {ID: "%1"}}, sources: map[string]bool{"tmux": true}, complete: true})
			b.ProcessCWDs = func(context.Context) ([]string, error) { return []string{"/"}, nil }
			if tc.receipt != "" {
				if _, err := b.Store.MarkReclaim(ctx, store.Reclaim{Task: r.ID, Subject: ReclaimWorktree, Outcome: tc.receipt, LastAt: time.Now()}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if tc.checkout {
				if err := os.MkdirAll(r.Worktree.Path, 0700); err != nil {
					t.Fatal(err)
				}
				gitIn(t, r.Worktree.Path, "init", "-q")
				if err := os.WriteFile(filepath.Join(r.Worktree.Path, "dirty.txt"), []byte("changes"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.brokenGit {
				b.Git.Binary = filepath.Join(t.TempDir(), "missing-git")
			}
			row := b.row(ctx, r, time.Now(), b.occupancySnapshot(ctx))
			if row.Section != tc.want || (row.Do == DoDispose) != tc.disposable {
				t.Fatalf("section=%s do=%s, want %s disposal=%v", row.Section, row.Do, tc.want, tc.disposable)
			}
			if tc.landing == LandingPending && row.Do != DoLandOrAbandon {
				t.Fatalf("pending landing lost its advice: %+v", row)
			}
		})
	}
}

func TestInventoryReadsProcessOccupancyOncePerRequest(t *testing.T) {
	b, ctx, repo := archivedInventory(t, 3)
	records, _, err := b.Records(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		r.ChildTerminalID = "%77"
		r.ChildBackend = "tmux"
		if err := b.save(ctx, r, HashSecret("s"), "task.test"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Store.MarkReclaim(ctx, store.Reclaim{Task: r.ID, Subject: ReclaimWorktree, Outcome: ReclaimRemoved, LastAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	b.keepReading(reading{sessions: map[string]session.Session{"%1": {ID: "%1"}}, sources: map[string]bool{"tmux": true}, complete: true})
	calls := 0
	var failure error
	var cwds []string
	b.ProcessCWDs = func(context.Context) ([]string, error) { calls++; return cwds, failure }
	read := func(want int) {
		t.Helper()
		calls = 0
		inv, err := b.ReadInventory(ctx, repo, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(inv.Droppable) != want {
			t.Fatalf("disposal candidates=%d, want %d", len(inv.Droppable), want)
		}
		if calls != 1 {
			t.Fatalf("process-table reads=%d, want one per inventory request", calls)
		}
	}
	read(3)
	// A failure remains unknown for every row, and the next request retries
	// from fresh evidence rather than reusing the previous success or failure.
	failure = fmt.Errorf("process table unavailable")
	read(0)
	failure = nil
	cwds = []string{records[0].Worktree.Path}
	read(2)
	cwds = nil
	read(3)
}

func writeTimedGitWrapper(t *testing.T, batchSleep, singleSleep string, failBatch bool) string {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git-wrap.sh")
	failLine := ""
	if failBatch {
		failLine = "exit 1\n"
	}
	script := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    --format=%%\(refname\))
      %s
      %s
      ;;
    --format=%%\(refname:short\))
      %s
      ;;
  esac
done
exec %q "$@"
`,
		func() string {
			if batchSleep != "" {
				return "sleep " + batchSleep
			}
			return ":"
		}(),
		failLine,
		func() string {
			if singleSleep != "" {
				return "sleep " + singleSleep
			}
			return ":"
		}(),
		realGit,
	)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func TestInventoryTimingAttributesDirectBatchFallbackAndOccupancy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell git wrapper")
	}

	t.Run("direct branch lookup and slow occupancy error", func(t *testing.T) {
		b, ctx := newTestBroker(t)
		repo := gitRepo(t)
		base := gitIn(t, repo, "rev-parse", "HEAD")
		wt := filepath.Join(t.TempDir(), "wt-direct")
		gitIn(t, repo, "worktree", "add", "-b", "task/direct-timing", wt, "HEAD")
		r := Record{
			Protocol: Protocol, ID: "a9100000-0000-4000-8000-000000000001", Assistant: "claude",
			Title: "On-disk settled task", State: StateSuccess, CreatedAt: time.Now(),
			ProjectDir: repo, Repository: repo,
			ChildTerminalID: "%77", ChildBackend: "tmux",
			Worktree: &Worktree{Repository: repo, Path: wt, Branch: "task/direct-timing", Base: base, Head: base},
			Landing:  &Landing{State: LandingLanded, Target: "main"},
		}
		if err := b.save(ctx, r, HashSecret("s"), "task.test"); err != nil {
			t.Fatal(err)
		}
		b.keepReading(reading{sessions: map[string]session.Session{"%1": {ID: "%1"}}, sources: map[string]bool{"tmux": true}, complete: true})
		b.Git = &git.Git{Binary: writeTimedGitWrapper(t, "", "0.08", false)}
		b.ProcessCWDs = func(context.Context) ([]string, error) {
			time.Sleep(80 * time.Millisecond)
			return nil, errors.New("proc scan unavailable")
		}
		var timing InventoryTiming
		if _, err := b.ReadInventory(WithInventoryTiming(ctx, &timing), repo, nil); err != nil {
			t.Fatal(err)
		}
		if timing.Branches < 60*time.Millisecond {
			t.Fatalf("expected direct BranchExists delay in Branches (>=60ms), got %s (%s)", timing.Branches, timing.Summary())
		}
		if timing.Occupancy < 60*time.Millisecond {
			t.Fatalf("expected occupancy error delay in Occupancy (>=60ms), got %s (%s)", timing.Occupancy, timing.Summary())
		}
		if timing.Rows >= 120*time.Millisecond {
			t.Fatalf("expected branch and occupancy delays excluded from Rows, got %s (%s)", timing.Rows, timing.Summary())
		}
	})

	t.Run("batch hit excludes batch time from rows", func(t *testing.T) {
		b, ctx := newTestBroker(t)
		repo := gitRepo(t)
		base := gitIn(t, repo, "rev-parse", "HEAD")
		for i := 0; i < 3; i++ {
			id := fmt.Sprintf("a9200000-0000-4000-8000-%012d", i)
			branch := fmt.Sprintf("task/batch-%d", i)
			gitIn(t, repo, "branch", branch, "HEAD")
			r := Record{
				Protocol: Protocol, ID: id, Assistant: "claude", Title: "Reclaimed clean task",
				State: StateSuccess, CreatedAt: time.Now(), ProjectDir: repo, Repository: repo,
				Worktree: &Worktree{Repository: repo, Path: filepath.Join(b.Dir, "gone", fmt.Sprint(i)), Branch: branch, Base: base, Head: base},
				Landing:  &Landing{State: LandingLanded, Target: "main"},
			}
			if err := b.save(ctx, r, HashSecret("s"), "task.test"); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Store.MarkReclaim(ctx, store.Reclaim{Task: id, Subject: ReclaimWorktree, Outcome: ReclaimRemoved, LastAt: time.Now()}, nil); err != nil {
				t.Fatal(err)
			}
		}
		b.Git = &git.Git{Binary: writeTimedGitWrapper(t, "0.08", "", false)}
		var timing InventoryTiming
		if _, err := b.ReadInventory(WithInventoryTiming(ctx, &timing), repo, nil); err != nil {
			t.Fatal(err)
		}
		if timing.Branches < 60*time.Millisecond {
			t.Fatalf("expected batch branch read in Branches (>=60ms), got %s (%s)", timing.Branches, timing.Summary())
		}
		if timing.Rows >= 80*time.Millisecond {
			t.Fatalf("expected batch branch time excluded from Rows, got %s (%s)", timing.Rows, timing.Summary())
		}
	})

	t.Run("batch failure fallback accumulates duration without truncation into rows", func(t *testing.T) {
		b, ctx := newTestBroker(t)
		repo := gitRepo(t)
		base := gitIn(t, repo, "rev-parse", "HEAD")
		for i := 0; i < 4; i++ {
			id := fmt.Sprintf("a9300000-0000-4000-8000-%012d", i)
			branch := fmt.Sprintf("task/fallback-%d", i)
			gitIn(t, repo, "branch", branch, "HEAD")
			r := Record{
				Protocol: Protocol, ID: id, Assistant: "claude", Title: "Reclaimed fallback task",
				State: StateSuccess, CreatedAt: time.Now(), ProjectDir: repo, Repository: repo,
				Worktree: &Worktree{Repository: repo, Path: filepath.Join(b.Dir, "gone-fb", fmt.Sprint(i)), Branch: branch, Base: base, Head: base},
				Landing:  &Landing{State: LandingLanded, Target: "main"},
			}
			if err := b.save(ctx, r, HashSecret("s"), "task.test"); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Store.MarkReclaim(ctx, store.Reclaim{Task: id, Subject: ReclaimWorktree, Outcome: ReclaimRemoved, LastAt: time.Now()}, nil); err != nil {
				t.Fatal(err)
			}
		}
		b.Git = &git.Git{Binary: writeTimedGitWrapper(t, "", "0.06", true)}
		var timing InventoryTiming
		if _, err := b.ReadInventory(WithInventoryTiming(ctx, &timing), repo, nil); err != nil {
			t.Fatal(err)
		}
		if timing.Branches < 200*time.Millisecond {
			t.Fatalf("expected cumulative fallback BranchExists in Branches (>=200ms), got %s (%s)", timing.Branches, timing.Summary())
		}
		if timing.Rows >= timing.Branches {
			t.Fatalf("expected fallback branch time excluded from Rows (< Branches), got rows=%s branch=%s (%s)", timing.Rows, timing.Branches, timing.Summary())
		}
		if !strings.Contains(timing.Summary(), "sel=4 tot=4") {
			t.Fatalf("unexpected summary: %s", timing.Summary())
		}
	})

	t.Run("archived rows without cleanup receipt do no branch or occupancy lookup", func(t *testing.T) {
		b, ctx, repo := archivedInventory(t, 4)
		occCalls := 0
		b.ProcessCWDs = func(context.Context) ([]string, error) {
			occCalls++
			return nil, nil
		}
		var timing InventoryTiming
		if _, err := b.ReadInventory(WithInventoryTiming(ctx, &timing), repo, nil); err != nil {
			t.Fatal(err)
		}
		if occCalls != 0 || timing.Occupancy != 0 || timing.Branches != 0 {
			t.Fatalf("expected zero occupancy/branch work on archived rows, got occCalls=%d timing=%+v", occCalls, timing)
		}
	})
}
