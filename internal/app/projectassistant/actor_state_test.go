package projectassistant

import (
	"context"
	"errors"
	"testing"
)

type stubProviderSession struct{}

func (stubProviderSession) SessionID() string { return "stub" }
func (stubProviderSession) Send(context.Context, PromptRequest) (PendingPrompt, error) {
	return nil, nil
}
func (stubProviderSession) Answer(context.Context, string, string) error { return nil }
func (stubProviderSession) Cancel(context.Context) error                 { return nil }
func (stubProviderSession) Close(context.Context) error                  { return nil }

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

	// Retaining with allowRetry starts exactly one retry loop.
	err1 := errors.New("close timed out")
	if !o.retain(err1, true) {
		t.Fatal("first retain with allowRetry=true should start retry loop")
	}
	if !o.isRetained() || !o.isRetrying() || o.cleanupErr != err1 {
		t.Fatalf("expected cleanupRetrying with err1, got %+v", o)
	}

	// Second retain while retrying updates error without starting a second loop.
	err2 := errors.New("still alive")
	if o.retain(err2, true) {
		t.Fatal("duplicate retain while already retrying must not start a second loop")
	}
	if !o.isRetrying() || o.cleanupErr != err2 {
		t.Fatalf("expected cleanupRetrying with err2, got %+v", o)
	}

	// Releasing all users does not allow eviction or clearing processOwned while retained.
	o.releaseUser()
	o.clearProcessOwnedIfUnretained()
	if o.canEvict() || !o.processOwned {
		t.Fatalf("retained actor must keep slot and processOwned: %+v", o)
	}

	// Stopping retry loop keeps retention intact until cleanup is confirmed.
	o.stopRetry()
	if !o.isRetained() || o.isRetrying() {
		t.Fatalf("stopRetry should keep retained=true and retrying=false: %+v", o)
	}

	// Confirming cleanup resets phase, cleanupErr, and processOwned together.
	o.confirmCleaned()
	if o.isRetained() || o.isRetrying() || o.processOwned || o.cleanupErr != nil || !o.canEvict() {
		t.Fatalf("confirmCleaned must reset ownership cleanly: %+v", o)
	}

	// stopRetry after confirmCleaned must never resurrect cleanupRetained.
	o.stopRetry()
	if o.isRetained() || o.isRetrying() {
		t.Fatalf("stopRetry on cleanupNone must stay cleanupNone: %+v", o)
	}
}

func TestActorSessionStateTransitions(t *testing.T) {
	var s actorSessionState
	if s.isOpening() || s.isClosing() || s.handle() != nil {
		t.Fatalf("unexpected zero session state: %+v", s)
	}

	// Opening transitions exclusively to sessionOpening (never simultaneously closing).
	s.beginOpening()
	if !s.isOpening() || s.isClosing() {
		t.Fatalf("expected sessionOpening, got %+v", s)
	}

	// Failed open with entered=true clears session and returns to sessionAbsent.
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

	// Closing keeps sessionClosing across detachSession until resetAfterTurn,
	// so late steer/permission gates still observe closing during turn teardown.
	s.beginClosing()
	if !s.isClosing() || s.isOpening() {
		t.Fatalf("expected sessionClosing, got %+v", s)
	}
	s.detachSession()
	if !s.isClosing() || s.handle() != nil {
		t.Fatalf("detachSession should clear handle while preserving sessionClosing: %+v", s)
	}
	s.resetAfterTurn()
	if s.isClosing() || s.isOpening() || s.handle() != nil {
		t.Fatalf("resetAfterTurn should return to sessionAbsent: %+v", s)
	}
}
