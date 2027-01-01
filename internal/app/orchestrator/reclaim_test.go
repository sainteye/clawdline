package orchestrator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

func TestCompletedCallbackScratchUsesItsOwnOwnerProof(t *testing.T) {
	b, ctx, r, scratch := cacheTask(t, "", false)
	if err := os.WriteFile(filepath.Join(r.Dir, "artifacts", "evidence"), []byte("saved"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Gate = nil
	r.Callback = &model.Callback{NotStarted: true}
	r.Verdict = "verified fixture"
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.fixture", func(x *brokerstate.Record) error { *x = r; return nil }); err != nil {
		t.Fatal(err)
	}
	b.Ledger.Clock = func() time.Time { return r.FinishedAt.Add(25 * time.Hour) }
	for _, tc := range []struct{ presence, outcome, reason string }{
		{"present", resourcesvc.ReclaimKept, resourcesvc.WhyOwnerPresent},
		{"unknown", resourcesvc.ReclaimKept, resourcesvc.WhyOwnerUnknown},
		{"absent", resourcesvc.ReclaimRemoved, resourcesvc.WhyWorkScratch},
	} {
		b.testProcesses().OnUses = func(context.Context, string) string { return tc.presence }
		rep, err := b.Maintenance.Reclaim(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := w6Decision(rep, r.ID, resourcesvc.ReclaimTaskDir); got.Outcome != tc.outcome || got.Reason != tc.reason {
			t.Fatalf("%s: %+v", tc.presence, got)
		}
		_, err = os.Stat(scratch)
		if (tc.outcome == resourcesvc.ReclaimRemoved && !os.IsNotExist(err)) || (tc.outcome == resourcesvc.ReclaimKept && err != nil) {
			t.Fatalf("%s: scratch has unexpected state: %v", tc.presence, err)
		}
	}
	for _, path := range []string{"result.json", filepath.Join("artifacts", "evidence")} {
		if _, err := os.Stat(filepath.Join(r.Dir, path)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManagedCleanupReclaimsRecentScratchOverBudget(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.testProcesses().OnUses = func(context.Context, string) string { return "absent" }
	if err := b.ResourceService().Enable(b.Ledger.Dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.ResourceService().Close(); err != nil {
			t.Error(err)
		}
	})
	policy := taskresource.DefaultPolicy()
	policy.ScratchTotal = 1
	b.Ledger.Resources.Managed.Policy = func() taskresource.Policy { return policy }
	b.Ledger.Resources.Managed.FreeSpace = func() (int64, error) { return 1 << 40, nil }
	b.Ledger.Resources.ReclaimAuto = true
	now := time.Now()
	id := "ee3d0000-0000-4000-8000-000000000001"
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, State: model.StateBriefed, Dir: b.Ledger.Resources.Tasks.Path(id),
		ProjectDir: t.TempDir(), CreatedAt: now, Callback: &model.Callback{NotStarted: true}}
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "test.fixture"); err != nil {
		t.Fatal(err)
	}
	scope := resourcesvc.ResourceOwnerScope()
	a, err := b.Ledger.Resources.Managed.Allocate(ctx, scope, "task", id, taskresource.Scratch)
	if err != nil {
		t.Fatal(err)
	}
	artifact := reclaimFixtureArtifact(t, r)
	legacy := filepath.Join(r.Dir, "work")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	r.State, r.FinishedAt, r.Verdict = model.StateFailure, now, "fixture stopped before launch"
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "test.fixture"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Path, "temporary"), []byte("rebuildable"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ledger.Resources.Managed.Seal(ctx, scope, a.Resource.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.ResourceService().AdmitHeavy(ctx); err != nil {
		t.Fatalf("scratch over budget prevented admission despite sufficient reserve: %v", err)
	}
	if _, err := os.Stat(a.Path); err != nil {
		t.Fatalf("admission ran early scratch cleanup: %v", err)
	}
	b.ResourceService().ScheduleCleanup(ctx, false)
	done := resourcesvc.CleanupProgress(&b.Ledger.Resources).Done
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("managed cleanup worker did not finish")
	}
	if _, err := os.Stat(a.Path); !os.IsNotExist(err) {
		t.Fatalf("over-budget scratch younger than 24 hours with all proofs was not reclaimed: %v", err)
	}
	if _, err := b.Maintenance.Reclaim(ctx, false); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{legacy, artifact} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("legacy scratch or saved artifact was not retained: %v", err)
		}
	}
}

func TestReclaimChecksProvableOwnersBeforeUnknownOwners(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Now()
	b.Ledger.Clock = func() time.Time { return now }
	sources := map[string]bool{"iterm": false, "tmux": true}
	b.Beat.Reading = func(_ context.Context) session.Inventory {
		return session.Inventory{
			Sessions: []session.Session{{ID: "%live"}},
			Sources:  sources,
		}
	}
	b.testProcesses().OnCWDs = func(_ context.Context) ([]string, error) { return []string{"/"}, nil }
	b.testProcesses().OnUses = func(_ context.Context, _ string) string { return "absent" }

	var blockedFile, eligibleFile string
	for i := range reclaimSweepLimit + 8430 {
		id := fmt.Sprintf("ee3c0000-0000-4000-8000-%012x", i)
		finishedAt := now.Add(-artifactRetention() - 48*time.Hour).Add(time.Duration(i) * time.Second)
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, State: model.StateSuccess, CreatedAt: finishedAt, FinishedAt: finishedAt,
			Dir: b.Ledger.Resources.Tasks.Path(id), ChildTerminalID: "%finished", ChildBackend: "iterm"}
		switch {
		case i < reclaimSweepLimit:
			file := reclaimFixtureArtifact(t, r)
			if i == 0 {
				blockedFile = file
			}
		case i == reclaimSweepLimit+8429:
			r.ChildBackend = "tmux"
			eligibleFile = reclaimFixtureArtifact(t, r)
		}
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "test.fixture"); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("removed=%d deferred=%d kept=%d", rep.Removed, rep.Deferred, rep.Kept)
	if rep.Removed != 1 || rep.Deferred != 1 || rep.Kept != reclaimSweepLimit-1 {
		t.Fatalf("reclaim should remove the provably idle artifact before the older blocked tasks and defer only the unchecked candidate")
	}
	if _, err := os.Stat(eligibleFile); !os.IsNotExist(err) {
		t.Fatalf("eligible artifact survived: %v", err)
	}
	if _, err := os.Stat(blockedFile); err != nil {
		t.Fatalf("artifact with unverified owner went away: %v", err)
	}
	keptID := filepath.Base(filepath.Dir(filepath.Dir(blockedFile)))
	if d := w6Decision(rep, keptID, resourcesvc.ReclaimTaskArtifacts); d.Reason != resourcesvc.WhyOwnerUnknown {
		t.Fatalf("missing owner-source reason: %+v", d)
	}

	sources["iterm"] = true
	rep, err = b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("source healthy: removed=%d deferred=%d kept=%d", rep.Removed, rep.Deferred, rep.Kept)
	if rep.Removed != reclaimSweepLimit || rep.Deferred != 0 {
		t.Fatalf("artifacts are still waiting after their source became readable")
	}
}

func TestArtifactBacklogCannotDelayExpiredScratch(t *testing.T) {
	b, ctx, scratchTask, scratch := cacheTask(t, "%child", false)
	for i := range reclaimSweepLimit + 1 {
		id := fmt.Sprintf("ee3c0001-0000-4000-8000-%012x", i)
		finished := scratchTask.FinishedAt.Add(-artifactRetention())
		r := brokerstate.Record{
			Protocol: brokerstate.Protocol, ID: id, State: model.StateSuccess,
			CreatedAt: finished, FinishedAt: finished,
			Dir: b.Ledger.Resources.Tasks.Path(id), ChildTerminalID: "%finished", ChildBackend: "tmux",
		}
		reclaimFixtureArtifact(t, r)
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "test.fixture"); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := b.Maintenance.Reclaim(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := w6Decision(rep, scratchTask.ID, resourcesvc.ReclaimTaskDir); got.Outcome != resourcesvc.ReclaimWouldRemove {
		t.Fatalf("artifact backlog blocked scratch: %+v", got)
	}
	if rep.Deferred == 0 {
		t.Fatal("the fixture did not exhaust the artifacts lane")
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("dry run touched scratch: %v", err)
	}
}

func TestReclaimRecordsTimedOutOwnerProofAndChecksTheNextTask(t *testing.T) {
	b, ctx := newTestBroker(t)
	finishedAt := time.Now().Add(-artifactRetention() - time.Hour)
	b.Beat.Reading = func(_ context.Context) session.Inventory {
		return session.Inventory{
			Sessions: []session.Session{{ID: "%live"}},
			Sources:  map[string]bool{"tmux": true},
		}
	}
	firstRead := true
	b.testProcesses().OnCWDs = func(_ context.Context) ([]string, error) {
		if firstRead {
			firstRead = false
			return nil, fmt.Errorf("injected process-table failure: %w", context.DeadlineExceeded)
		}
		return []string{"/"}, nil
	}
	b.testProcesses().OnUses = func(_ context.Context, _ string) string { return "absent" }

	var records [2]brokerstate.Record
	var paths [2]string
	for i := range records {
		id := fmt.Sprintf("ee3d0000-0000-4000-8000-%012x", i)
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, State: model.StateSuccess, CreatedAt: finishedAt, FinishedAt: finishedAt,
			Dir: b.Ledger.Resources.Tasks.Path(id), ChildTerminalID: "%finished", ChildBackend: "tmux"}
		records[i] = r
		paths[i] = reclaimFixtureArtifact(t, r)
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "test.fixture"); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := b.Maintenance.Reclaim(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("injected process-table timeout: removed=%d deferred=%d kept=%d", rep.Removed, rep.Deferred, rep.Kept)
	if rep.Removed != 1 || rep.Deferred != 0 || rep.Kept != 1 {
		t.Fatalf("a deadline on one candidate should preserve it and let the next one proceed")
	}
	if d := w6Decision(rep, records[0].ID, resourcesvc.ReclaimTaskArtifacts); d.Reason != taskresource.ProcessTableTimeout {
		t.Fatalf("missing deadline in sweep report: %+v", d)
	}
	row, err := proposalstore.NewHandover(testSQLite(b.Ledger.Store).DB()).ReclaimOf(ctx, records[0].ID, resourcesvc.ReclaimTaskArtifacts)
	if err != nil || row.Outcome != resourcesvc.ReclaimKept || row.Reason != taskresource.ProcessTableTimeout {
		t.Fatalf("missing standing deadline decision: %+v, %v", row, err)
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatalf("timed out proof removed its artifact: %v", err)
	}
	if _, err := os.Stat(paths[1]); !os.IsNotExist(err) {
		t.Fatalf("the next task did not reclaim its artifact: %v", err)
	}
	rep, err = b.Maintenance.Reclaim(ctx, false)
	if err != nil || rep.Removed != 1 || rep.Deferred != 0 {
		t.Fatalf("the next sweep did not retry the timed out resource: %+v, %v", rep, err)
	}
}

func TestReclaimRecordsSweepDeadlineAndDefersTheNextTask(t *testing.T) {
	b, ctx := newTestBroker(t)
	finishedAt := time.Now().Add(-artifactRetention() - time.Hour)
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sessions: []session.Session{{ID: "%live"}}, Sources: map[string]bool{"tmux": true}}
	}
	b.testProcesses().OnCWDs = func(ctx context.Context) ([]string, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for i := range 2 {
		id := fmt.Sprintf("ee3d0000-0000-4000-8000-%012x", i)
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, State: model.StateSuccess, CreatedAt: finishedAt, FinishedAt: finishedAt,
			Dir: b.Ledger.Resources.Tasks.Path(id), ChildTerminalID: "%finished", ChildBackend: "tmux"}
		reclaimFixtureArtifact(t, r)
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "test.fixture"); err != nil {
			t.Fatal(err)
		}
	}
	sweep, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	rep, err := b.Maintenance.Reclaim(sweep, false)
	if err != nil || rep.Removed != 0 || rep.Deferred != 1 || rep.Kept != 1 ||
		len(rep.Decisions) != 1 || rep.Decisions[0].Reason != resourcesvc.WhyReclaimDeadline {
		t.Fatalf("expected one sweep deadline and one deferred task: %+v, %v", rep, err)
	}
	row, err := proposalstore.NewHandover(testSQLite(b.Ledger.Store).DB()).ReclaimOf(ctx, rep.Decisions[0].Task, resourcesvc.ReclaimTaskArtifacts)
	if err != nil || row.Outcome != resourcesvc.ReclaimKept || row.Reason != resourcesvc.WhyReclaimDeadline {
		t.Fatalf("missing standing sweep deadline: %+v, %v", row, err)
	}
	t.Logf("whole-sweep deadline: removed=%d deferred=%d kept=%d", rep.Removed, rep.Deferred, rep.Kept)
}

func reclaimFixtureArtifact(t *testing.T, r brokerstate.Record) string {
	t.Helper()
	dir := filepath.Join(r.Dir, "artifacts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "evidence.txt")
	if err := os.WriteFile(path, []byte("fixture output"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
