package projectassistant

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A steer whose answer is lost must still settle when storage is failing at
// that moment: the queued message becomes unknown (shown to the person with
// a review notice) once storage recovers. It must not stay Steering=true, a
// state the console cannot see, where Send now, edit and remove all refuse.
func TestALostSteerAnswerSettlesAfterStorageRecovers(t *testing.T) {
	// failures: how many writes fail after the lost answer. Twelve outlast
	// the bounded retries inside the call, so the settlement must be parked
	// and resumed by the runtime.
	for _, failures := range []int32{1, 12} {
		t.Run(map[int32]string{1: "one failed write", 12: "storage down past the retries"}[failures], func(t *testing.T) {
			lostSteerSettles(t, failures)
		})
	}
}

func lostSteerSettles(t *testing.T, failures int32) {
	injected := errors.New("storage unavailable while the steer answer was lost")
	var down atomic.Bool
	var failed atomic.Int32
	var target atomic.Value
	target.Store("")
	f := newRuntimeFixture(t)
	f.r.o.Repository = &steerFaultStore{runtimeStore: f.store, commit: func(ctx context.Context, m Mutation) (pa.Receipt, error) {
		// Only the steered message's own writes fail; the running turn still finishes.
		if down.Load() && m.Turn != nil && m.Turn.ID == target.Load().(string) && failed.Add(1) <= failures {
			return pa.Receipt{}, injected
		}
		return f.store.Commit(ctx, m)
	}}
	f.r.o.Limits.CleanupRetryDelay = 10 * time.Millisecond
	native := &atomic.Int32{}
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		return &steerSession{runtimeSession: s, native: native, lose: true, afterWrite: func() { down.Store(true) }}
	}
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	second, err := f.submit(t, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	target.Store(second.ResourceID)
	if _, err := f.sendNow("now", f.fence(), second.ResourceID); err == nil {
		t.Fatal("a lost steer answer must not report success")
	}
	f.provider.session().reply <- PromptResult{FinalText: "first done"}
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)

	deadline := time.Now().Add(3 * time.Second)
	for {
		turn := f.turn(t, second.ResourceID)
		if turn.State == pa.TurnUnknown && !turn.Steering && turn.Failure != nil && turn.Failure.Field == pa.SteerUnknownField {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after storage recovered the lost steer is still %s with Steering=%v; it must settle as unknown/%s", turn.State, turn.Steering, pa.SteerUnknownField)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if failed.Load() < failures {
		t.Fatalf("only %d of %d injected write failures were hit", failed.Load(), failures)
	}
	if native.Load() != 1 {
		t.Fatalf("native steer calls = %d, want exactly one", native.Load())
	}
}
