package projectassistant

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type stubProviderSession struct{}

func (stubProviderSession) SessionID() string { return "stub" }
func (stubProviderSession) Send(context.Context, PromptRequest) (PendingPrompt, error) {
	return nil, nil
}
func (stubProviderSession) Answer(context.Context, string, string) error { return nil }
func (stubProviderSession) Cancel(context.Context) error                 { return nil }
func (stubProviderSession) Close(context.Context) error                  { return nil }

type scriptedCloseSession struct {
	stubProviderSession
	closeFn func() error
}

func (s *scriptedCloseSession) Close(context.Context) error {
	if s.closeFn != nil {
		return s.closeFn()
	}
	return nil
}

func TestActorOwnershipTransitions(t *testing.T) {
	var o actorOwnership
	if !o.canEvict() || o.isRetained() || o.isRetrying() || o.processOwned {
		t.Fatalf("unexpected zero ownership state: %+v", o)
	}

	// Active user with process ownership cannot be evicted.
	o.acquireUser()
	o.markProcessOwned()
	if o.canEvict() {
		t.Fatal("actor with active user must not be evictable")
	}

	// Retaining with allowRetry=false enters cleanupRetained without starting a loop.
	err0 := errors.New("cleanup disabled")
	if gen := o.retain(err0, false); gen != 0 {
		t.Fatalf("allowRetry=false must not start retry loop, got gen=%d", gen)
	}
	if !o.isRetained() || o.isRetrying() || o.cleanupErr != err0 {
		t.Fatalf("expected cleanupRetained with err0, got %+v", o)
	}

	// Retaining with allowRetry=true while a user still holds the actor defers
	// launching the retry loop until the last user releases.
	err1 := errors.New("close timed out")
	if gen := o.retain(err1, true); gen != 0 {
		t.Fatalf("retain while users>0 must defer retry launch, got gen=%d", gen)
	}
	if !o.isRetained() || !o.isRetrying() || !o.retryPending || o.cleanupErr != err1 {
		t.Fatalf("expected deferred cleanupRetrying with err1, got %+v", o)
	}
	if gen := o.takePendingRetry(); gen != 0 {
		t.Fatalf("takePendingRetry must not start while users>0, got gen=%d", gen)
	}

	// Releasing all users does not allow eviction or clearing processOwned while retained,
	// and now claims the single deferred retry generation.
	o.releaseUser()
	o.clearProcessOwnedIfUnretained()
	if o.canEvict() || !o.processOwned {
		t.Fatalf("retained actor must keep slot and processOwned: %+v", o)
	}
	gen1 := o.takePendingRetry()
	if gen1 == 0 || !o.ownsRetry(gen1) {
		t.Fatalf("expected takePendingRetry to claim gen1, got gen1=%d state=%+v", gen1, o)
	}

	// Duplicate retain while already retrying updates error without starting a second loop.
	err2 := errors.New("still alive")
	if gen := o.retain(err2, true); gen != 0 {
		t.Fatalf("duplicate retain while already retrying must not start a second loop, got gen=%d", gen)
	}
	if !o.ownsRetry(gen1) || o.cleanupErr != err2 {
		t.Fatalf("expected gen1 to remain active with err2, got %+v", o)
	}

	// Confirming cleanup while gen1's goroutine has not yet called stopRetry
	// keeps retryLoopGen=gen1 so a subsequent retain cannot spawn a second
	// concurrent retry goroutine.
	o.confirmCleaned()
	if o.isRetained() || o.isRetrying() || o.processOwned || o.cleanupErr != nil || !o.canEvict() {
		t.Fatalf("confirmCleaned must reset ownership cleanly: %+v", o)
	}
	if o.ownsRetry(gen1) {
		t.Fatalf("gen1 must no longer own retry after confirmCleaned: %+v", o)
	}

	// Re-retaining before gen1 exits must queue retryPending instead of starting a second loop.
	err3 := errors.New("second retention")
	if gen := o.retain(err3, true); gen != 0 {
		t.Fatalf("retain while old retry loop gen1 is still alive must return 0, got %d", gen)
	}
	if !o.retryPending || o.retryGen == gen1 || o.ownsRetry(gen1) {
		t.Fatalf("expected fresh retryGen queued behind gen1: %+v", o)
	}

	// When gen1 exits via stopRetry(gen1), takePendingRetry hands off gen2 cleanly.
	o.stopRetry(gen1)
	gen2 := o.takePendingRetry()
	if gen2 == 0 || gen2 == gen1 || !o.ownsRetry(gen2) {
		t.Fatalf("expected handoff to fresh gen2, got gen1=%d gen2=%d state=%+v", gen1, gen2, o)
	}

	// A stale stopRetry(gen1) must never disturb gen2.
	o.stopRetry(gen1)
	if !o.ownsRetry(gen2) || !o.isRetrying() {
		t.Fatalf("stale stopRetry(gen1) disturbed gen2: %+v", o)
	}

	// Stopping gen2 keeps retention intact until cleanup is confirmed.
	o.stopRetry(gen2)
	if !o.isRetained() || o.isRetrying() {
		t.Fatalf("stopRetry should keep retained=true and retrying=false: %+v", o)
	}

	// Confirm cleanup and verify stopRetry on cleanupNone never resurrects cleanupRetained.
	o.confirmCleaned()
	o.stopRetry(gen2)
	if o.isRetained() || o.isRetrying() {
		t.Fatalf("stopRetry on cleanupNone must stay cleanupNone: %+v", o)
	}
}

func TestActorSessionStateTransitions(t *testing.T) {
	var s actorSessionState
	if s.isOpening() || s.isClosing() || s.handle() != nil {
		t.Fatalf("unexpected zero session state: %+v", s)
	}

	// Opening from absent transitions exclusively to sessionOpening.
	if !s.beginOpening() {
		t.Fatal("beginOpening from sessionAbsent should succeed")
	}
	if !s.isOpening() || s.isClosing() {
		t.Fatalf("expected sessionOpening, got %+v", s)
	}

	// Boundary refusal (entered=false) from sessionOpening returns to sessionAbsent.
	s.finishOpening(nil, false)
	if s.isOpening() || s.isClosing() || s.handle() != nil {
		t.Fatalf("expected sessionAbsent after boundary refusal, got %+v", s)
	}

	// Failed open with entered=true clears session and returns to sessionAbsent.
	s.beginOpening()
	s.finishOpening(nil, true)
	if s.isOpening() || s.isClosing() || s.handle() != nil {
		t.Fatalf("expected sessionAbsent after nil open, got %+v", s)
	}

	// Successful open transitions to sessionReady.
	sess := stubProviderSession{}
	s.beginOpening()
	s.finishOpening(sess, true)
	if s.isOpening() || s.isClosing() || s.handle() == nil {
		t.Fatalf("expected sessionReady with handle, got %+v", s)
	}

	// beginOpening refuses to overwrite an unclosed handle.
	if s.beginOpening() {
		t.Fatal("beginOpening must refuse while a session handle is still held")
	}
	if s.isOpening() || s.isClosing() || s.handle() == nil {
		t.Fatalf("refused beginOpening must preserve sessionReady: %+v", s)
	}

	// detachSession from non-closing returns to sessionAbsent.
	s.detachSession()
	if s.isOpening() || s.isClosing() || s.handle() != nil {
		t.Fatalf("detachSession from sessionReady should return to sessionAbsent: %+v", s)
	}

	// Closing keeps sessionClosing across detachSession and across a subsequent
	// turn-2 / fallback Open window until finishOpening(entered=true).
	s.beginOpening()
	s.finishOpening(sess, true)
	s.beginClosing()
	if !s.isClosing() || s.isOpening() {
		t.Fatalf("expected sessionClosing, got %+v", s)
	}
	// Failed close retains handle and stays closing; beginOpening must refuse.
	if s.beginOpening() {
		t.Fatal("beginOpening must refuse while a failed-close handle is still held")
	}
	s.finishOpening(nil, false)
	if !s.isClosing() || s.handle() == nil {
		t.Fatalf("finishOpening(entered=false) must preserve sessionClosing and failed handle: %+v", s)
	}

	// Once close succeeds (or is abandoned), handle is detached while closing stays active.
	s.detachSession()
	if !s.isClosing() || s.isOpening() || s.handle() != nil {
		t.Fatalf("detachSession should clear handle while preserving sessionClosing: %+v", s)
	}

	// Reopening from sessionClosing enters sessionClosingReopen (opening && closing).
	if !s.beginOpening() {
		t.Fatal("beginOpening from detached sessionClosing should succeed")
	}
	if !s.isOpening() || !s.isClosing() {
		t.Fatalf("expected opening && closing during reopen, got %+v", s)
	}

	// Boundary refusal during reopen restores sessionClosing without clearing the guard.
	s.finishOpening(nil, false)
	if s.isOpening() || !s.isClosing() || s.handle() != nil {
		t.Fatalf("boundary refusal during reopen must restore sessionClosing: %+v", s)
	}

	// Entering Open clears both opening and closing and installs the new handle.
	s.beginOpening()
	s.finishOpening(sess, true)
	if s.isOpening() || s.isClosing() || s.handle() == nil {
		t.Fatalf("finishOpening(entered=true) must transition to sessionReady: %+v", s)
	}
}

func TestRetryRetainedDeferredUntilBorrowerReleases(t *testing.T) {
	key := pa.BotKey{MachineID: "m1", BotID: "b1"}
	limits := RuntimeLimits{
		CleanupRetries:        1,
		CleanupRetryDelay:     5 * time.Millisecond,
		CleanupSlowRetryDelay: 0,
		CleanupTimeout:        time.Second,
	}

	var closeCalls atomic.Int32
	sess := &scriptedCloseSession{
		closeFn: func() error {
			closeCalls.Add(1)
			return nil
		},
	}

	r := &Engine{
		o:        RuntimeOptions{Limits: limits},
		actors:   map[pa.BotKey]*runtimeActor{},
		disabled: map[pa.ProjectSelection]bool{},
		changed:  make(chan struct{}),
	}
	a := r.newActorLocked(key)
	a.maintenance = true
	a.owner.acquireUser() // simulate finishing worker still holding the actor
	a.sessionState.beginOpening()
	a.sessionState.finishOpening(sess, true)
	a.owner.markProcessOwned()

	// Retain while worker still holds users==1: retry must stay queued with no
	// active retry goroutine yet (so even if a worker hangs across Disable, no
	// goroutine blocks indefinitely waiting on users==0).
	r.retain(a, errors.New("initial close failed"))
	time.Sleep(25 * time.Millisecond)

	r.mu.Lock()
	loopBeforeRelease := a.owner.retryLoopGen
	pendingBeforeRelease := a.owner.retryPending
	r.mu.Unlock()
	if loopBeforeRelease != 0 || !pendingBeforeRelease || closeCalls.Load() != 0 {
		t.Fatalf("expected retry deferred while borrower holds actor: loop=%d pending=%v closes=%d",
			loopBeforeRelease, pendingBeforeRelease, closeCalls.Load())
	}

	// Releasing the worker launches attempt 1 cleanly and confirms cleanup.
	r.release(a)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		retained := a.owner.isRetained()
		_, present := r.actors[key]
		r.mu.Unlock()
		if !retained && !present {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.mu.Lock()
	retained := a.owner.isRetained()
	r.mu.Unlock()
	if retained || closeCalls.Load() != 1 {
		t.Fatalf("expected attempt 1 to confirm cleanup after borrower release: retained=%v closes=%d",
			retained, closeCalls.Load())
	}
}

func TestRetryRetainedOldGenerationDoesNotTakeOverNewRetention(t *testing.T) {
	key := pa.BotKey{MachineID: "m1", BotID: "b2"}
	limits := RuntimeLimits{
		CleanupRetries:        1,
		CleanupRetryDelay:     15 * time.Millisecond,
		CleanupSlowRetryDelay: 15 * time.Millisecond,
		CleanupSlowRetries:    1,
		CleanupTimeout:        time.Second,
	}

	var closeCalls atomic.Int32
	closeErr := errors.New("still running")
	sess1 := &scriptedCloseSession{closeFn: func() error { return closeErr }}
	sess2 := &scriptedCloseSession{
		closeFn: func() error {
			if closeCalls.Add(1) == 1 {
				return closeErr
			}
			return nil
		},
	}

	r := &Engine{
		o:        RuntimeOptions{Limits: limits},
		actors:   map[pa.BotKey]*runtimeActor{},
		disabled: map[pa.ProjectSelection]bool{},
		changed:  make(chan struct{}),
	}
	a := r.newActorLocked(key)
	a.maintenance = true
	a.sessionState.beginOpening()
	a.sessionState.finishOpening(sess1, true)
	a.owner.markProcessOwned()

	// Start gen1 retry loop immediately (users==0).
	r.retain(a, closeErr)
	r.mu.Lock()
	gen1 := a.owner.retryLoopGen
	r.mu.Unlock()
	if gen1 == 0 {
		t.Fatal("expected gen1 retry loop to start immediately when users==0")
	}

	// Simulate an unrelated borrower (e.g. Usage) preventing eviction while
	// cleanup is confirmed and the same actor is retained again as gen2.
	// Hold a.mu before r.mu to respect the actor.mu -> Engine.mu lock order.
	a.mu.Lock()
	r.mu.Lock()
	a.owner.acquireUser()
	a.owner.confirmCleaned()
	a.sessionState.beginClosing()
	a.sessionState.detachSession()
	a.sessionState.beginOpening()
	a.sessionState.finishOpening(sess2, true)
	a.owner.markProcessOwned()
	r.notifyLocked()
	r.mu.Unlock()
	a.mu.Unlock()

	r.retain(a, closeErr)
	r.release(a)

	// Gen2 must confirm cleanup on its own fresh retry loop (2 Close calls on sess2),
	// without gen1 prematurely running or degrading gen2.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		retained := a.owner.isRetained()
		loopGen := a.owner.retryLoopGen
		r.mu.Unlock()
		if !retained && loopGen == 0 {
			break
		}
		time.Sleep(3 * time.Millisecond)
	}
	r.mu.Lock()
	retained := a.owner.isRetained()
	loopGen := a.owner.retryLoopGen
	r.mu.Unlock()
	if retained || loopGen != 0 {
		t.Fatalf("expected gen2 cleanup to confirm cleanly and stop loop: retained=%v loopGen=%d closes=%d",
			retained, loopGen, closeCalls.Load())
	}
	if closeCalls.Load() != 2 {
		t.Fatalf("expected gen2 to take exactly 2 close attempts on sess2, got %d", closeCalls.Load())
	}
}

func TestActorStateDisallowsReopenOverOpeningAndClearsRetryPendingOnNoRetry(t *testing.T) {
	var o actorOwnership
	o.acquireUser()
	if gen := o.retain(errors.New("close failed"), true); gen != 0 || !o.retryPending || !o.isRetrying() {
		t.Fatalf("expected deferred retry while user active: gen=%d pending=%v retrying=%v", gen, o.retryPending, o.isRetrying())
	}
	if gen := o.retain(errors.New("shutdown failed"), false); gen != 0 || o.retryPending || o.isRetrying() || !o.isRetained() {
		t.Fatalf("retain(allowRetry=false) must clear retryPending and downgrade cleanupRetrying: gen=%d pending=%v retrying=%v retained=%v",
			gen, o.retryPending, o.isRetrying(), o.isRetained())
	}

	var s actorSessionState
	if !s.beginOpening() {
		t.Fatal("first beginOpening should succeed")
	}
	if s.beginOpening() {
		t.Fatal("duplicate beginOpening while already opening must be refused")
	}
	s.beginClosing()
	if !s.isOpening() || !s.isClosing() || s.phase != sessionClosingReopen {
		t.Fatalf("beginClosing during opening must enter sessionClosingReopen, got phase=%v", s.phase)
	}
}
