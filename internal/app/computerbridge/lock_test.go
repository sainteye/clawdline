package computerbridge

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

func TestBusyNamesHolderAndQueueBound(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	if _, err := call(e, alice, "list_apps", `{}`); err != nil {
		t.Fatal(err)
	}
	_, err := call(e, bob, "list_apps", `{}`)
	var r *computer.RefusalError
	if !errors.As(err, &r) || r.Code != computer.CodeBusy || r.HolderName != "Alice Session" {
		t.Fatalf("got %v", err)
	}
	e.b.mu.Lock()
	e.b.waiters = MaxLockWaiters
	e.b.mu.Unlock()
	_, err = call(e, bob, "list_apps", `{}`)
	wantCode(t, err, computer.CodeQueueFull)
}

func TestHolderLapseAndStaleRelease(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	r1, err := call(e, alice, "list_apps", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	e.c.add(HolderLapseSeconds * time.Second)
	r2, err := call(e, bob, "list_apps", `{}`)
	if err != nil || r2.LockEpoch != r1.LockEpoch+1 {
		t.Fatalf("lapse did not free the lock: %v %d", err, r2.LockEpoch)
	}
	wantCode(t, e.b.Release(alice, r1.LockEpoch), computer.CodeEpochMismatch)
	if s := e.b.Status(); s.Holder == nil || s.Holder.ID != "bob" {
		t.Fatal("a stale release released the newer holder")
	}
	if err := e.b.Release(bob, r2.LockEpoch); err != nil {
		t.Fatal(err)
	}
}

type deadActors struct{}

func (deadActors) IsLive(computer.Actor) bool { return false }

func TestDeadHolderLosesLock(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Liveness = deadActors{} })
	e.enable(t, computer.AppPolicyAllApps)
	if _, err := call(e, alice, "list_apps", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, bob, "list_apps", `{}`); err != nil {
		t.Fatal(err)
	}
}

func TestRecheckAfterWaitingForLock(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.LockWait = 2 * time.Second })
	e.enable(t, computer.AppPolicyAllApps)
	r, err := call(e, alice, "list_apps", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := call(e, bob, "click", `{"window_id":"w1"}`); done <- err }()
	waitFor(t, func() bool { return e.b.Status().Waiters == 1 })
	_ = e.b.UpdateSettings(computer.Settings{AppPolicyMode: computer.AppPolicyAllApps})
	_ = e.b.Release(alice, r.LockEpoch)
	wantCode(t, <-done, computer.CodeDisabled)
	if s := e.b.Status(); s.Holder != nil {
		t.Fatal("a refused waiter kept the lock")
	}
	if e.d.n.Load() != 1 {
		t.Fatal("waiter dispatched after revocation")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition never held")
}

// Every transition waits for the dispatched call: a new holder, a person's
// input and a new write are never admitted while one is in flight.
func TestTransitionsDrainBeforeAdmitting(t *testing.T) {
	for _, name := range []string{"release", "takeover", "handback", "stop", "lease"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, func(o *Options) { o.LockWait = 2 * time.Second })
			e.enable(t, computer.AppPolicyAllApps)
			release := make(chan struct{})
			e.d.block, e.d.started = release, make(chan struct{}, 4)
			first := make(chan error, 1)
			go func() { _, err := call(e, alice, "click", `{"window_id":"w1"}`); first <- err }()
			<-e.d.started
			switch name {
			case "release":
				_ = e.b.Release(alice, 1)
				second := make(chan error, 1)
				go func() { _, err := call(e, bob, "click", `{"window_id":"w1"}`); second <- err }()
				time.Sleep(50 * time.Millisecond)
				if e.d.n.Load() != 1 {
					t.Fatal("new holder dispatched while the old call ran")
				}
				e.d.mu.Lock()
				e.d.block = nil
				e.d.mu.Unlock()
				close(release)
				if err := <-second; err != nil {
					t.Fatal(err)
				}
			case "takeover", "handback", "lease":
				h, _ := e.b.TakeOver("dev", "panel")
				if name == "handback" {
					_ = e.b.HandBack("dev", "panel", h.ControlEpoch)
				}
				if name == "lease" {
					e.c.add(PersonLeaseSeconds * time.Second)
				}
				pi := make(chan error, 1)
				go func() {
					pi <- e.b.PersonInput(context.Background(), "dev", "panel", h.ControlEpoch, 0, "click", []byte(`{"x":1,"y":1}`))
				}()
				time.Sleep(50 * time.Millisecond)
				if e.d.n.Load() != 1 {
					t.Fatal("dispatched while the agent call ran")
				}
				close(release)
				err := <-pi
				if name == "takeover" && err != nil {
					t.Fatal(err)
				}
				if name != "takeover" && err == nil {
					t.Fatal("input after control ended was accepted")
				}
			case "stop":
				_ = e.b.Stop()
				close(release)
				_, err := call(e, alice, "click", `{"window_id":"w1"}`)
				wantCode(t, err, computer.CodeStopped)
			}
			<-first
		})
	}
}

func TestTimeoutQuarantinesWithoutRetry(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.CallTimeout = 50 * time.Millisecond })
	e.enable(t, computer.AppPolicyAllApps)
	e.d.block = make(chan struct{})
	_, err := call(e, alice, "click", `{"window_id":"w1"}`)
	wantCode(t, err, computer.CodeTimeout)
	if e.d.n.Load() != 1 || e.d.killed.Load() != 1 {
		t.Fatalf("calls %d kills %d", e.d.n.Load(), e.d.killed.Load())
	}
	if rows := e.b.Audit(nil, 1); rows[0].Outcome != string(StateUnknown) {
		t.Fatalf("audit outcome %q", rows[0].Outcome)
	}
	e.d.mu.Lock()
	e.d.block = nil
	e.d.mu.Unlock()
	_, err = call(e, alice, "click", `{"window_id":"w1"}`)
	wantCode(t, err, computer.CodeDriverQuarantined)
	wantCode(t, e.b.ClearQuarantine(context.Background()), computer.CodeDriverQuarantined)
	e.d.mu.Lock()
	e.d.gen = 2
	e.d.mu.Unlock()
	if err := e.b.ClearQuarantine(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, alice, "click", `{"window_id":"w1"}`); err != nil {
		t.Fatal(err)
	}
	if e.d.n.Load() != 2 {
		t.Fatal("the timed-out call was retried")
	}
}

type switchLiveness struct{ dead atomic.Bool }

func (s *switchLiveness) IsLive(computer.Actor) bool { return !s.dead.Load() }

// TestLapsedHoldersQueuedCallNeverRunsUnderTheNextLock: A1 is in the driver,
// A2 is queued behind it, A lapses and B takes the lock the moment the
// driver frees. A2 must be refused without reaching the driver.
func TestLapsedHoldersQueuedCallNeverRunsUnderTheNextLock(t *testing.T) {
	live := &switchLiveness{}
	e := newEnv(t, func(o *Options) { o.Liveness = live })
	e.enable(t, computer.AppPolicyAllApps)
	block, started := make(chan struct{}), make(chan struct{}, 1)
	e.d.mu.Lock()
	e.d.block, e.d.started = block, started
	e.d.mu.Unlock()
	a1 := make(chan error, 1)
	go func() { _, err := call(e, alice, "list_apps", `{}`); a1 <- err }()
	<-started
	e.d.mu.Lock()
	e.d.block, e.d.started = nil, nil
	e.d.mu.Unlock()
	a2 := make(chan error, 1)
	go func() { _, err := call(e, alice, "list_apps", `{}`); a2 <- err }()
	waitFor(t, func() bool { e.b.mu.Lock(); defer e.b.mu.Unlock(); return e.b.queued == 1 })
	live.dead.Store(true)

	// B wins the race for the freed driver: the in-flight count drops as A1's
	// completion would, and B acquires before anything wakes A2.
	e.b.mu.Lock()
	e.b.inFlight--
	e.b.mu.Unlock()
	if _, err := e.b.acquire(context.Background(), bob); err != nil {
		t.Fatal(err)
	}
	e.b.mu.Lock()
	e.b.inFlight++
	e.b.mu.Unlock()
	close(block)

	// A1 ran under A's lock; its answer is fenced as stale, never handed on.
	if err := <-a1; err != nil && computer.CodeOf(err) != computer.CodeTargetStale {
		t.Fatalf("A1: %v", err)
	}
	wantCode(t, <-a2, computer.CodeEpochMismatch)
	if n := e.d.n.Load(); n != 1 {
		t.Fatalf("the driver saw %d calls; A2 was dispatched under B's lock", n)
	}
	if s := e.b.Status(); s.Holder == nil || s.Holder.ID != "bob" {
		t.Fatalf("holder = %+v", s.Holder)
	}
}
