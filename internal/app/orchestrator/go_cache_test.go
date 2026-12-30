package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func cacheTask(t *testing.T, pane string, register bool, states ...model.State) (*Broker, context.Context, brokerstate.Record, string) {
	t.Helper()
	b, ctx := newTestBroker(t)
	id := "b7310000-0000-4000-8000-000000000001"
	work := filepath.Join(b.Ledger.Resources.Tasks.Path(id), "work")
	cache := filepath.Join(work, "cache")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	r := brokerstate.Record{
		Protocol:        brokerstate.Protocol,
		ID:              id,
		Assistant:       "codex",
		Title:           "gate",
		Dir:             b.Ledger.Resources.Tasks.Path(id),
		State:           model.StateSuccess,
		CreatedAt:       time.Now().Add(-26 * time.Hour),
		FinishedAt:      time.Now().Add(-25 * time.Hour),
		ChildBackend:    "tmux",
		ChildTerminalID: pane,
		RecordOwnership: brokerstate.RecordOwnership{Gate: &brokerstate.GateOrigin{}},
	}
	if len(states) > 0 {
		r.State = states[0]
	}
	status := "success"
	if r.State != model.StateSuccess {
		status = "failure"
	}
	r.Result = &taskdir.Result{Protocol: brokerstate.Protocol, TaskID: id, Status: status, Summary: "Saved fixture completion"}
	if err := os.MkdirAll(filepath.Join(r.Dir, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r.Result)
	if err := os.WriteFile(filepath.Join(r.Dir, "result.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("fictional-secret"), "task.success"); err != nil {
		t.Fatal(err)
	}
	if register {
		if err := b.ResourceService().RegisterGateGoCache(ctx, brokerstate.ResourceTask(r)); err != nil {
			t.Fatal(err)
		}
	}
	b.testProcesses().OnCWDs = func(context.Context) ([]string, error) { return []string{"/"}, nil }
	// This policy fixture supplies a complete, idle process observation.
	b.testProcesses().OnUses = func(context.Context, string) string { return "absent" }
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sessions: []session.Session{{ID: "%root", Assistant: session.AssistantClaude}},
			Sources: map[string]bool{"tmux": true}}
	}
	return b, ctx, r, cache
}

func TestEveryCompletedTaskKeepsScratchForTwentyFourHours(t *testing.T) {
	for _, state := range []model.State{model.StateSuccess, model.StateFailure, model.StateCancelled} {
		t.Run(string(state), func(t *testing.T) {
			b, ctx, r, cache := cacheTask(t, "%child", true, state)
			b.Ledger.Clock = func() time.Time { return r.FinishedAt.Add(23 * time.Hour) }
			rep, err := b.Maintenance.Reclaim(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Outcome != resourcesvc.ReclaimKept || d.Reason != resourcesvc.WhyGrace {
				t.Fatalf("scratch before 24 hours: %+v", d)
			}
			if _, err := os.Stat(cache); err != nil {
				t.Fatal("fresh scratch removed", err)
			}
			b.Ledger.Clock = func() time.Time { return r.FinishedAt.Add(25 * time.Hour) }
			rep, err = b.Maintenance.Reclaim(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Outcome != resourcesvc.ReclaimRemoved {
				t.Fatalf("eligible old scratch remains: %+v", d)
			}
		})
	}
}

func oneCache(t *testing.T, b *Broker, ctx context.Context, id string) (outcome, reason string) {
	t.Helper()
	rows, err := usagestore.NewResource(testSQLite(b.Ledger.Store).DB()).GoCachesByOwner(ctx, "task", id)
	if err != nil || len(rows) != 1 {
		t.Fatalf("Go cache registration: %d rows, %v", len(rows), err)
	}
	if rows[0].Path != b.Ledger.GateScratch(id).Cache || rows[0].OwnerKind != "task" ||
		rows[0].OwnerID != id || !rows[0].Rebuildable || rows[0].Purpose == "" || rows[0].CreatedAt.IsZero() {
		t.Fatalf("incomplete durable cache owner: %+v", rows[0])
	}
	return rows[0].LastOutcome, rows[0].LastReason
}

func TestGateGoCacheRegistrationRejectsSharedAndEscapedPaths(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", true)
	if err := b.ResourceService().RegisterGateGoCache(ctx, brokerstate.ResourceTask(r)); err != nil {
		t.Fatalf("idempotent registration: %v", err)
	}
	if err := usagestore.NewResource(testSQLite(b.Ledger.Store).DB()).RegisterGoCache(ctx, ledger.GoCache{Path: cache, OwnerKind: "task",
		OwnerID: "b7310000-0000-4000-8000-000000000002", Purpose: "verification_gate_build_cache",
		Rebuildable: true, CreatedAt: time.Now()}); err == nil {
		t.Fatal("a second owner claimed the same cache path")
	}
	shared := filepath.Join(t.TempDir(), "go-build")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := validateGateGoCache(r.Dir, shared); err == nil {
		t.Fatal("a shared cache was accepted as task scratch")
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, cache); err != nil {
		t.Fatal(err)
	}
	if err := validateGateGoCache(r.Dir, cache); err == nil {
		t.Fatal("a symlink escape was accepted")
	}
	if err := b.ResourceService().RegisterGateGoCache(ctx, brokerstate.ResourceTask(r)); err == nil {
		t.Fatal("the broker registered an escaped cache")
	}
	// The launch preparation must reject the same escape before its chmod.
	r.Worktree = &brokerstate.Worktree{Path: t.TempDir(), Detached: true}
	if err := b.Coordination.PrepareGateReadonly(r); err == nil {
		t.Fatal("gate preparation accepted a symlink into shared storage")
	}
	if info, err := os.Stat(shared); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("shared cache was altered: %v, %v", info, err)
	}
}

func TestLegacyUnregisteredGateScratchKeepsLinksForReview(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", false)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cache, "outside")); err != nil {
		t.Fatal(err)
	}
	rep, err := b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Outcome != resourcesvc.ReclaimKept || d.Reason != resourcesvc.WhyUnreadable {
		t.Fatalf("linked legacy data needs review: %+v", d)
	}
	if _, err := os.Stat(cache); err != nil {
		t.Fatalf("uncertain legacy scratch was removed: %v", err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "untouched" {
		t.Fatalf("outside symlink target changed: %q, %v", got, err)
	}
	if rows, err := usagestore.NewResource(testSQLite(b.Ledger.Store).DB()).GoCachesByOwner(ctx, "task", r.ID); err != nil || len(rows) != 0 {
		t.Fatalf("legacy cache gained invented registration: %+v, %v", rows, err)
	}
}

func TestGateGoCacheKeepsUnknownAndPresentOwnersThenRemovesReadOnlyScratch(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", true)
	b.Beat.Reading = func(context.Context) session.Inventory { return session.Inventory{} }
	rep, err := b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Reason != resourcesvc.WhyOwnerUnknown {
		t.Fatalf("unknown owner: %+v", d)
	}
	if outcome, reason := oneCache(t, b, ctx, r.ID); outcome != resourcesvc.ReclaimKept || reason != resourcesvc.WhyOwnerUnknown {
		t.Fatalf("cache after unknown owner: %s/%s", outcome, reason)
	}
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sessions: []session.Session{{ID: "%child", Assistant: session.AssistantCodex}},
			Sources: map[string]bool{"tmux": true}}
	}
	rep, err = b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Reason != resourcesvc.WhyOwnerPresent {
		t.Fatalf("present owner: %+v", d)
	}
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sessions: []session.Session{{ID: "%root", Assistant: session.AssistantClaude}},
			Sources: map[string]bool{"tmux": true}}
	}
	module := filepath.Join(cache, "go-mod", "example.invalid", "read-only@v1")
	if err := os.MkdirAll(module, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(module, 0o555); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cache, "outside")); err != nil {
		t.Fatal(err)
	}
	rep, err = b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Outcome != resourcesvc.ReclaimKept || d.Reason != resourcesvc.WhyUnreadable {
		t.Fatal("uncertain linked scratch was not retained", d)
	}
	if err := os.Remove(filepath.Join(cache, "outside")); err != nil {
		t.Fatal(err)
	}
	rep, err = b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Outcome != resourcesvc.ReclaimRemoved {
		t.Fatalf("owner gone: %+v", d)
	}
	if outcome, reason := oneCache(t, b, ctx, r.ID); outcome != resourcesvc.ReclaimRemoved || reason != resourcesvc.WhyWorkScratch {
		t.Fatalf("cache after removal: %s/%s", outcome, reason)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "untouched" {
		t.Fatalf("symlink target changed: %q, %v", got, err)
	}
}

type interruptedScratchRemoval struct{ resourcesvc.ResourceFSPort }

func (interruptedScratchRemoval) RemoveLegacyScratchRooted(string, string) error {
	return errors.New("injected interruption")
}

func TestGateGoCacheRemovalFailureRetriesAndInterruptedIntentRecovers(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", true)
	fs := b.Ledger.Resources.FS
	b.Ledger.Resources.FS = interruptedScratchRemoval{fs}
	rep, err := b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if d := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); d.Reason != resourcesvc.WhyRemoveFailed {
		t.Fatalf("interrupted removal: %+v", d)
	}
	if outcome, reason := oneCache(t, b, ctx, r.ID); outcome != resourcesvc.ReclaimKept || reason != resourcesvc.WhyRemoveFailed {
		t.Fatalf("interrupted cache: %s/%s", outcome, reason)
	}
	if _, err := os.Stat(cache); err != nil {
		t.Fatalf("cache lost after injected failure: %v", err)
	}
	b.Ledger.Resources.FS = fs
	if _, err := b.Maintenance.Reclaim(ctx, false); err != nil {
		t.Fatal(err)
	}
	if outcome, _ := oneCache(t, b, ctx, r.ID); outcome != resourcesvc.ReclaimRemoved {
		t.Fatalf("retry outcome: %s", outcome)
	}

	// A process may stop after recording the removal intent and unlinking
	// work/, but before it records the final cache outcome. The next sweep
	// reconciles that exact intent rather than losing the cleanup history.
	b2, ctx2, r2, _ := cacheTask(t, "%child", true)
	if err := usagestore.NewResource(testSQLite(b2.Ledger.Store).DB()).MarkGoCacheCleanup(ctx2, b2.Ledger.GateScratch(r2.ID).Cache, "task", r2.ID,
		reclaimRemoving, resourcesvc.WhyWorkScratch, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r2.Dir, "work")); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.Maintenance.Reclaim(ctx2, false); err != nil {
		t.Fatal(err)
	}
	if outcome, reason := oneCache(t, b2, ctx2, r2.ID); outcome != resourcesvc.ReclaimRemoved || reason != resourcesvc.WhyWorkScratch {
		t.Fatalf("recovered intent: %s/%s", outcome, reason)
	}
}

func TestLegacyResourceUsageCountsGateCacheOnceInsideScratch(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", true)
	if err := os.WriteFile(filepath.Join(cache, "compiled-entry"), []byte("rebuildable"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "work", "other-temporary"), []byte("scratch"), 0o600); err != nil {
		t.Fatal(err)
	}
	usage, err := b.ResourceService().LegacyUsage(ctx)
	if err != nil || !usage.Known {
		t.Fatal(usage, err)
	}
	whole, err := resourcefs.LegacySize(ctx, filepath.Join(r.Dir, "work"))
	if err != nil {
		t.Fatal(err)
	}
	cached, err := resourcefs.LegacySize(ctx, cache)
	if err != nil {
		t.Fatal(err)
	}
	if cached <= 0 || usage.CacheTotal != cached || usage.LargestCache != cached || usage.ScratchTotal+usage.CacheTotal != whole {
		t.Fatal(usage, whole, cached)
	}
}

func TestLegacyScratchKeepsMissingOrChangedSavedResults(t *testing.T) {
	for _, change := range []string{"missing", "changed"} {
		t.Run(change, func(t *testing.T) {
			b, ctx, r, cache := cacheTask(t, "%child", true)
			path := filepath.Join(r.Dir, "result.json")
			if change == "missing" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(path, []byte(`{"status":"success","summary":"unaccepted replacement"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			decision := b.ResourceService().ReclaimScratch(ctx, brokerstate.ResourceTabs(b.Beat.Read(ctx)), brokerstate.ResourceTask(r), time.Now(), false)
			if decision.Outcome != resourcesvc.ReclaimKept || decision.Reason != resourcesvc.WhyOutputsUnverified {
				t.Fatal(decision)
			}
			if _, err := os.Stat(cache); err != nil {
				t.Fatal("unpreserved scratch removed", err)
			}
		})
	}
}

// A child writes `"symbols": []`; the store keeps the accepted result with
// omitempty, so it decodes as nil. The same saved result must still count as
// saved, or every such task keeps its scratch forever (2026-11-23: 38 tasks).
func TestLegacyScratchTreatsEmptyListsInSavedResultAsTheAcceptedResult(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", true)
	raw := `{"clawdline_protocol":1,"task_id":"` + r.ID + `","status":"success",` +
		`"summary":"Saved fixture completion","symbols":[],"artifacts":[]}`
	if err := os.WriteFile(filepath.Join(r.Dir, "result.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	decision := b.ResourceService().ReclaimScratch(ctx, brokerstate.ResourceTabs(b.Beat.Read(ctx)), brokerstate.ResourceTask(r), time.Now(), false)
	if decision.Outcome != resourcesvc.ReclaimRemoved || decision.Reason != resourcesvc.WhyWorkScratch {
		t.Fatal(decision)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("scratch with a saved result survived", err)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "result.json")); err != nil {
		t.Fatal("saved result was removed", err)
	}
}

type countingLegacyFS struct {
	resourcesvc.ResourceFSPort
	calls int
}

func (c *countingLegacyFS) LegacySize(ctx context.Context, path string) (int64, error) {
	c.calls++
	return c.ResourceFSPort.LegacySize(ctx, path)
}

func TestLegacyUsageCachesUnchangedTerminalWorkAndInvalidatesOnChange(t *testing.T) {
	b, ctx, r, cache := cacheTask(t, "%child", true)
	if err := os.WriteFile(filepath.Join(cache, "compiled-entry"), []byte("rebuildable"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "work", "other-temporary"), []byte("scratch"), 0o600); err != nil {
		t.Fatal(err)
	}
	counter := &countingLegacyFS{ResourceFSPort: b.ResourceService().FS}
	b.ResourceService().FS = counter

	first, err := b.ResourceService().LegacyUsage(ctx)
	if err != nil || !first.Known || first.CacheTotal <= 0 || first.ScratchTotal <= 0 {
		t.Fatalf("first LegacyUsage = %+v, %v", first, err)
	}
	if counter.calls != 2 {
		t.Fatalf("first LegacyUsage called LegacySize %d times, want 2", counter.calls)
	}

	second, err := b.ResourceService().LegacyUsage(ctx)
	if err != nil || second != first {
		t.Fatalf("second LegacyUsage = %+v, %v (want %+v)", second, err, first)
	}
	if counter.calls != 2 {
		t.Fatalf("unchanged terminal task re-walked work/cache: calls=%d, want 2", counter.calls)
	}

	extra := filepath.Join(r.Dir, "work", "added-later")
	if err := os.WriteFile(extra, []byte("more-scratch-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(r.Dir, "work"), future, future); err != nil {
		t.Fatal(err)
	}
	third, err := b.ResourceService().LegacyUsage(ctx)
	if err != nil || !third.Known || third.ScratchTotal <= first.ScratchTotal {
		t.Fatalf("modified work/ was not re-measured: third=%+v first=%+v err=%v", third, first, err)
	}
	if counter.calls != 4 {
		t.Fatalf("modified work/ should re-measure once: calls=%d, want 4", counter.calls)
	}

	if err := os.RemoveAll(filepath.Join(r.Dir, "work")); err != nil {
		t.Fatal(err)
	}
	fourth, err := b.ResourceService().LegacyUsage(ctx)
	if err != nil || !fourth.Known || fourth.ScratchTotal != 0 || fourth.CacheTotal != 0 {
		t.Fatalf("removed work/ retained cached usage: %+v, %v", fourth, err)
	}
}
