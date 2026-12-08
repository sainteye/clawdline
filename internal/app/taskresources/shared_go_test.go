package taskresources

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

func TestSharedGoPressureTrimsOldEntriesAndReplaysWithoutRemovingTheCache(t *testing.T) {
	f := setup(t, taskresource.Cache)
	ctx := context.Background()
	var resource taskresource.Resource
	var path string
	if err := f.s.UseSharedGo(ctx, f.scope, f.scope.Project, func(r taskresource.Resource, p string) error { resource, path = r, p; return nil }); err != nil {
		t.Fatal(err)
	}
	originalOwner := f.s.Owner
	f.s.Owner = func(ctx context.Context, kind, id string) (OwnerState, error) {
		if kind != "shared_go" {
			return originalOwner(ctx, kind, id)
		}
		return OwnerState{Owner: resource.Owner, Complete: true, CompletedAt: f.now.Unix(), Presence: "absent", UsePresence: "absent", OutputsSaved: true, OutputRoot: f.output, EvidenceDigest: "verified-consumers"}, nil
	}
	if err := os.Mkdir(filepath.Join(path, "ab"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(path, "ab", fmt.Sprintf("%064x-d", 1))
	recent := filepath.Join(path, "ab", fmt.Sprintf("%064x-d", 2))
	for _, p := range []string{old, recent} {
		if err := os.WriteFile(p, []byte("compiled cache"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	then := f.now.Add(-time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.s.FS.Snapshot(ctx, resource)
	if err != nil {
		t.Fatal(err)
	}
	// Derive a one-entry pressure budget from the real filesystem allocation.
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	remaining, err := f.s.FS.Snapshot(ctx, resource)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("compiled cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	policy := taskresource.DefaultPolicy()
	policy.CacheBytes = remaining.Logical
	if remaining.AllocationKnown {
		policy.CacheBytes = remaining.Allocated
	}
	f.s.Policy = func() taskresource.Policy { return policy }
	if _, err := f.s.Seal(ctx, f.scope, resource.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.Plan(ctx, f.scope, []string{resource.ID})
	if err != nil || plan.Items[0].Decision.Outcome != "eligible" {
		t.Fatal(plan, err)
	}
	execution := uuid.NewString()
	result, err := f.s.Apply(ctx, f.scope, plan, execution)
	if err != nil || result.Items[0].Reason != "shared_cache_trimmed" || result.Items[0].LogicalBytes != snapshot.Logical-remaining.Logical {
		t.Fatal(result, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old entry retained", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatal("recent entry lost", err)
	}
	replay, err := f.s.Apply(ctx, f.scope, plan, execution)
	if err != nil || !replay.Replayed || replay.Items[0].LogicalBytes != result.Items[0].LogicalBytes {
		t.Fatal(replay, err)
	}
	if err := f.s.FS.Verify(resource); err != nil {
		t.Fatal("reusable cache removed", err)
	}
	preserved(t, f)
}

func TestSharedGoUseReconcilesAnInterruptedTrimWithoutRepeatingDeletion(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprint("other-live-process=", foreign), func(t *testing.T) {
			f := setup(t, taskresource.Cache)
			ctx := context.Background()
			var resource taskresource.Resource
			var path string
			if err := f.s.UseSharedGo(ctx, f.scope, f.scope.Project, func(r taskresource.Resource, p string) error { resource, path = r, p; return nil }); err != nil {
				t.Fatal(err)
			}
			originalOwner := f.s.Owner
			f.s.Owner = func(ctx context.Context, kind, id string) (OwnerState, error) {
				if kind != "shared_go" {
					return originalOwner(ctx, kind, id)
				}
				return OwnerState{Owner: resource.Owner, Complete: true, CompletedAt: f.now.Unix(), Presence: "absent", UsePresence: "absent", OutputsSaved: true, OutputRoot: f.output, EvidenceDigest: "verified-consumers"}, nil
			}
			file := filepath.Join(path, "retained-cache-entry")
			if err := os.WriteFile(file, []byte("still reusable"), 0600); err != nil {
				t.Fatal(err)
			}
			candidates := filepath.Join(path, "ab")
			if err := os.Mkdir(candidates, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(candidates, fmt.Sprintf("%064x-d", 1)), []byte("trim candidate"), 0o600); err != nil {
				t.Fatal(err)
			}
			policy := taskresource.DefaultPolicy()
			policy.CacheBytes = 1
			f.s.Policy = func() taskresource.Policy { return policy }
			if _, err := f.s.Seal(ctx, f.scope, resource.ID); err != nil {
				t.Fatal(err)
			}
			plan, err := f.s.Plan(ctx, f.scope, []string{resource.ID})
			if err != nil || plan.Items[0].Decision.Outcome != "eligible" {
				t.Fatal(plan, err)
			}
			execution := uuid.NewString()
			f.s.Fault = func(phase, id string) error {
				if phase == "after_intent" {
					return fmt.Errorf("synthetic interrupted trim")
				}
				return nil
			}
			if _, err := f.s.Apply(ctx, f.scope, plan, execution); err == nil {
				t.Fatal("fault did not interrupt cleanup")
			}
			consumer := f.s
			if foreign {
				// The Store protocol permits one handle per daemon process. Use
				// a genuinely live other process, not an unsupported second local
				// handle, to prove its pending execution cannot be taken over.
				key := receipt.Key{Scope: "resources.cleanup", Actor: f.scope.Actor, Key: uuid.NewString()}
				processCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				process := exec.CommandContext(processCtx, os.Args[0], "-test.run=^TestSharedGoPendingTrimOwnerProcess$")
				process.Env = append(os.Environ(), "CLAWDLINE_TEST_TRIM_DB="+f.db, "CLAWDLINE_TEST_TRIM_KEY="+key.Key, "CLAWDLINE_TEST_TRIM_DIGEST="+plan.Digest)
				process.Stderr = os.Stderr
				input, err := process.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				output, err := process.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := process.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					_ = input.Close()
					if err := process.Wait(); err != nil {
						t.Error(err)
					}
				}()
				if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
					t.Fatal("pending owner did not start", line, err)
				}
				if _, err := f.s.Store.UpdateTaskResource(ctx, resource.ID, "resource.test_pending", f.now, func(r *taskresource.Resource) error { r.LastExecution = key.Key; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			attached := false
			err = consumer.UseSharedGo(ctx, f.scope, f.scope.Project, func(r taskresource.Resource, p string) error {
				attached = r.ID == resource.ID && p == path
				return nil
			})
			if foreign {
				if err == nil || attached {
					t.Fatal("another live handle's cleanup was taken over", err)
				}
				current, readErr := f.s.Store.TaskResource(ctx, resource.ID)
				if readErr != nil || current.LastOutcome != "removing" {
					t.Fatal("pending intent was changed", current, readErr)
				}
				pending, readErr := f.s.Store.LookupReceipt(ctx, receipt.Key{Scope: "resources.cleanup", Actor: current.LastActor, Key: current.LastExecution})
				if readErr != nil || pending.Outcome != receipt.Pending {
					t.Fatal("another live execution's receipt was changed", pending, readErr)
				}
			} else if err != nil || !attached {
				t.Fatal("interrupted cleanup permanently blocked normal cache use", err)
			} else {
				replayed, replayErr := f.s.Apply(ctx, f.scope, plan, execution)
				if replayErr != nil || !replayed.Replayed || !replayed.OutcomeUnknown {
					t.Fatal("reconciliation replaced an uncertain receipt", replayed, replayErr)
				}
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "still reusable" {
				t.Fatal("reconciliation repeated deletion", err)
			}
			preserved(t, f)
		})
	}
}

func TestOverTargetSharedGoWithoutCandidatesPreservesAdmission(t *testing.T) {
	f := setup(t, taskresource.Cache)
	ctx := context.Background()
	var resource taskresource.Resource
	if err := f.s.UseSharedGo(ctx, f.scope, f.scope.Project, func(r taskresource.Resource, path string) error {
		resource = r
		return os.WriteFile(filepath.Join(path, "unrecognized-entry"), []byte("keep my data"), 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	f.s.Owner = func(context.Context, string, string) (OwnerState, error) {
		return OwnerState{Owner: resource.Owner, Complete: true, CompletedAt: f.now.Unix(), Presence: "absent", UsePresence: "absent", OutputsSaved: true, OutputRoot: f.output, EvidenceDigest: "verified-consumers"}, nil
	}
	policy := taskresource.DefaultPolicy()
	policy.CacheBytes = 1
	f.s.Policy = func() taskresource.Policy { return policy }
	if _, err := f.s.Seal(ctx, f.scope, resource.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := f.s.Plan(ctx, f.scope, []string{resource.ID})
	if err != nil || plan.Items[0].Decision.Outcome != "eligible" {
		t.Fatal(plan, err)
	}
	if err := f.s.Admit(ctx); err != nil {
		t.Fatal(err)
	}
	ticket := f.s.AdmissionTicket()
	result, err := f.s.Apply(ctx, f.scope, plan, uuid.NewString())
	if err != nil || result.Items[0].Reason != "shared_cache_no_trim_candidates" || !f.s.ConsumeAdmission(ticket) {
		t.Fatal("no trim candidates should leave the ready ticket usable", result, err)
	}
	current, err := f.s.Store.TaskResource(ctx, resource.ID)
	if err != nil || current.LastExecution != "" {
		t.Fatal("no trim candidates should leave no removal intent", current, err)
	}
}

func TestSharedGoPendingTrimOwnerProcess(t *testing.T) {
	dir := os.Getenv("CLAWDLINE_TEST_TRIM_DB")
	if dir == "" {
		return
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key := receipt.Key{Scope: "resources.cleanup", Actor: "person", Key: os.Getenv("CLAWDLINE_TEST_TRIM_KEY")}
	if _, err := st.Tasks.Receipts.ClaimReceipt(context.Background(), key, os.Getenv("CLAWDLINE_TEST_TRIM_DIGEST"), receipt.Policy{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(os.Stdout, "ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestSweepResourceOnlineTrimsActiveSharedGoAndPreservesHotEntriesAndGoMod(t *testing.T) {
	f := setup(t, taskresource.Cache)
	ctx := context.Background()
	var resource taskresource.Resource
	var path string
	if err := f.s.UseSharedGo(ctx, f.scope, f.scope.Project, func(r taskresource.Resource, p string) error { resource, path = r, p; return nil }); err != nil {
		t.Fatal(err)
	}
	// Simulate an active consumer so full idle Plan returns completion_missing.
	f.s.Owner = func(context.Context, string, string) (OwnerState, error) {
		return OwnerState{Owner: resource.Owner, Complete: false, Presence: "present", UsePresence: "present"}, nil
	}
	bucket := filepath.Join(path, "ab")
	if err := os.Mkdir(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	oldEntry := filepath.Join(bucket, fmt.Sprintf("%064x-d", 1))
	hotEntry := filepath.Join(bucket, fmt.Sprintf("%064x-d", 2))
	modFile := filepath.Join(filepath.Dir(path), "go-mod", "keep.mod")
	for _, p := range []string{oldEntry, hotEntry, modFile} {
		if err := os.WriteFile(p, make([]byte, 8192), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := f.now.Add(-3 * time.Hour)
	hotTime := f.now.Add(-20 * time.Minute)
	if err := os.Chtimes(oldEntry, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(hotEntry, hotTime, hotTime); err != nil {
		t.Fatal(err)
	}
	policy := taskresource.DefaultPolicy()
	policy.CacheBytes = 1
	f.s.Policy = func() taskresource.Policy { return policy }

	// Read-only plan still reports real measured bytes even when kept/completion_missing.
	plan, err := f.s.Plan(ctx, f.scope, []string{resource.ID})
	if err != nil || plan.Items[0].Decision.Reason != "completion_missing" || !plan.Items[0].Snapshot.Measured || plan.Items[0].Snapshot.Logical < 16384 {
		t.Fatalf("plan should report measured bytes while active: %+v err=%v", plan, err)
	}

	if err := f.s.Admit(ctx); err != nil {
		t.Fatal(err)
	}
	ticket := f.s.AdmissionTicket()

	res, err := f.s.SweepResource(ctx, resource.ID)
	if err != nil || len(res.Items) != 1 || res.Items[0].Reason != "shared_cache_trimmed" || res.Items[0].RemovedFiles != 1 {
		t.Fatalf("SweepResource online trim failed: %+v err=%v", res, err)
	}
	if f.s.ConsumeAdmission(ticket) {
		t.Fatal("online trim should invalidate prior admission ticket")
	}
	if _, err := os.Stat(oldEntry); !os.IsNotExist(err) {
		t.Fatalf("old entry retained: %v", err)
	}
	for _, keep := range []string{hotEntry, modFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("protected file %s removed: %v", keep, err)
		}
	}

	// Second pass with only hot entry remaining must write no removal intent
	// and preserve a fresh admission ticket.
	if err := f.s.Admit(ctx); err != nil {
		t.Fatal(err)
	}
	ticket2 := f.s.AdmissionTicket()
	res2, err := f.s.SweepResource(ctx, resource.ID)
	if err != nil || len(res2.Items) != 1 || res2.Items[0].Reason != "shared_cache_no_trim_candidates" {
		t.Fatalf("expected no_trim_candidates on hot-only cache: %+v err=%v", res2, err)
	}
	if !f.s.ConsumeAdmission(ticket2) {
		t.Fatal("no-candidate online trim must preserve admission ticket")
	}
}

func TestOnlineSharedGoTrimRespectsPinAndRecoversAfterInterruption(t *testing.T) {
	f := setup(t, taskresource.Cache)
	ctx := context.Background()
	var resource taskresource.Resource
	var path string
	if err := f.s.UseSharedGo(ctx, f.scope, f.scope.Project, func(r taskresource.Resource, p string) error { resource, path = r, p; return nil }); err != nil {
		t.Fatal(err)
	}
	f.s.Owner = func(context.Context, string, string) (OwnerState, error) {
		return OwnerState{Owner: resource.Owner, Complete: false, Presence: "present", UsePresence: "present"}, nil
	}
	bucket := filepath.Join(path, "ff")
	if err := os.Mkdir(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	oldEntry := filepath.Join(bucket, fmt.Sprintf("%064x-d", 9))
	if err := os.WriteFile(oldEntry, make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := f.now.Add(-4 * time.Hour)
	if err := os.Chtimes(oldEntry, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	policy := taskresource.DefaultPolicy()
	policy.CacheBytes = 1
	f.s.Policy = func() taskresource.Policy { return policy }

	// Pinned cache must never be trimmed online.
	if _, err := f.s.Pin(ctx, f.scope, resource.ID, true); err != nil {
		t.Fatal(err)
	}
	res, err := f.s.TrimSharedGoBuild(ctx, f.scope, resource.ID, uuid.NewString())
	if err != nil || len(res.Items) != 1 || res.Items[0].Reason != "pinned" {
		t.Fatalf("pinned cache should not trim: %+v err=%v", res, err)
	}
	if _, err := os.Stat(oldEntry); err != nil {
		t.Fatal("pinned entry was removed")
	}
	if _, err := f.s.Pin(ctx, f.scope, resource.ID, false); err != nil {
		t.Fatal(err)
	}

	// Interrupt right after durable removing intent, then verify recovery and next sweep.
	execID := uuid.NewString()
	f.s.Fault = func(phase, id string) error {
		if phase == "after_intent" {
			return fmt.Errorf("synthetic crash during online trim")
		}
		return nil
	}
	if _, err := f.s.TrimSharedGoBuild(ctx, f.scope, resource.ID, execID); err == nil {
		t.Fatal("expected fault to interrupt online trim")
	}
	f.s.Fault = nil

	// Replaying the interrupted execution must report OutcomeUnknown without re-running deletion.
	replay, err := f.s.TrimSharedGoBuild(ctx, f.scope, resource.ID, execID)
	if err != nil || !replay.Replayed || !replay.OutcomeUnknown {
		t.Fatalf("expected replayed unknown receipt, got %+v err=%v", replay, err)
	}
	// Next sweep reconciles removing -> kept/interrupted_cleanup and completes the trim.
	res2, err := f.s.SweepResource(ctx, resource.ID)
	if err != nil || len(res2.Items) != 1 || res2.Items[0].Reason != "shared_cache_trimmed" || res2.Items[0].RemovedFiles != 1 {
		t.Fatalf("next sweep failed to recover and trim: %+v err=%v", res2, err)
	}
	if _, err := os.Stat(oldEntry); !os.IsNotExist(err) {
		t.Fatalf("old entry still present after recovered sweep: %v", err)
	}
}
