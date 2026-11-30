package projectassistant

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Each turn transition with a failed storage write: the stored turn keeps
// its previous lifecycle, nothing reaches the agent twice, and once storage
// recovers the move completes (or the same request completes it). The steer
// transitions (StartSteer, RecordSteerFallback, SettleSteer and a lost
// answer) are covered in send_now_test.go and send_now_lost_answer_test.go.

var errInjectedWrite = errors.New("injected storage write failure")

// failMoves fails the first `times` commits whose turn change matches move,
// given the turn as stored before the commit.
func failMoves(f *runtimeFixture, times int32, move func(old, next pa.Turn) bool) *atomic.Int32 {
	var hits atomic.Int32
	f.r.o.Repository = &steerFaultStore{runtimeStore: f.store, commit: func(ctx context.Context, m Mutation) (pa.Receipt, error) {
		if m.Turn != nil {
			f.store.mu.Lock()
			old, ok := f.store.turns[m.Turn.ID]
			f.store.mu.Unlock()
			if ok && move(old, *m.Turn) && hits.Add(1) <= times {
				return pa.Receipt{}, errInjectedWrite
			}
		}
		return f.store.Commit(ctx, m)
	}}
	f.r.o.Limits.CleanupRetryDelay = 10 * time.Millisecond
	return &hits
}

func stateMove(from, to pa.TurnState) func(old, next pa.Turn) bool {
	return func(old, next pa.Turn) bool { return old.State == from && next.State == to }
}

// noSecondPrompt fails if the agent receives another prompt soon.
func noSecondPrompt(t *testing.T, f *runtimeFixture) {
	t.Helper()
	select {
	case q := <-f.provider.sent:
		t.Fatalf("a second prompt reached the agent: %+v", q.Turn.ID)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestAFailedStartWriteNeverPromptsAndStartsOnceStorageRecovers(t *testing.T) {
	f := newRuntimeFixture(t)
	hits := failMoves(f, 1, stateMove(pa.TurnQueued, pa.TurnRunning))
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	var q PromptRequest
	select {
	case q = <-f.provider.sent:
	case <-time.After(3 * time.Second):
		tt := f.turn(t, first.ResourceID)
		t.Fatalf("no prompt after the failed start write: %d failures, state %s, failure %+v, attempts %d", hits.Load(), tt.State, tt.Failure, len(tt.Attempts))
	}
	if hits.Load() < 1 {
		t.Fatal("the start write was never failed")
	}
	if q.Turn.ID != first.ResourceID || f.turn(t, first.ResourceID).State != pa.TurnRunning {
		t.Fatalf("after the failed start, prompt %+v and turn %+v", q.Turn.ID, f.turn(t, first.ResourceID))
	}
	noSecondPrompt(t, f)
}

func TestAFailedFinishWriteLeavesTheTurnSettledNotRunning(t *testing.T) {
	f := newRuntimeFixture(t)
	hits := failMoves(f, 1, stateMove(pa.TurnRunning, pa.TurnSucceeded))
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	f.provider.session().reply <- PromptResult{FinalText: "done"}
	eventually(t, func() bool {
		s := f.turn(t, first.ResourceID).State
		return s == pa.TurnSucceeded || s == pa.TurnUnknown
	})
	if hits.Load() < 1 {
		t.Fatal("the finish write was never failed")
	}
	noSecondPrompt(t, f)
}

// The answer reaches the agent before its resolved write. When that write
// fails, the answer is never sent again: the same request replays its
// unknown receipt, and the turn still finishes when the agent replies. Until
// then the card stays unknown and the turn reads as waiting; no settlement
// retries that write (left for the permission flow, outside item B).
func TestAFailedPermissionAnswerWriteNeverAnswersTwiceAndTheTurnStillFinishes(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	s := f.provider.session()
	offer := pa.PermissionOffer{ID: "offer", Fence: q.Turn.Fence, TurnID: q.Turn.ID, NativeRequestID: "7", ExpiresAt: time.Now().Add(time.Minute),
		Options: []pa.PermissionOption{{ID: "once", Kind: pa.AllowOnce, Allow: true, ReadOnly: true}}}
	if err := s.sink(context.Background(), ProtocolEvent{ID: "offer", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, first.ResourceID, pa.TurnWaitingPermission)
	hits := failMoves(f, 1, stateMove(pa.TurnWaitingPermission, pa.TurnRunning))
	answer := AnswerRequest{Command: pa.Command{Key: f.key, Operation: pa.AnswerOperation, IdempotencyKey: "answer", ContentHash: strings.Repeat("b", 64)},
		Answer: pa.PermissionAnswer{Fence: q.Turn.Fence, TurnID: q.Turn.ID, OfferID: "offer", OptionID: "once"}}
	if _, err := f.r.Answer(context.Background(), answer); err == nil {
		t.Fatal("an answer whose write failed reported success")
	}
	if hits.Load() != 1 {
		t.Fatalf("the answer write was failed %d times", hits.Load())
	}
	native := 0
	drain := func() {
		for {
			select {
			case <-s.answered:
				native++
			default:
				return
			}
		}
	}
	drain()
	if _, err := f.r.Answer(context.Background(), answer); err != nil {
		t.Fatalf("the same answer after storage recovered: %v", err)
	}
	drain()
	if native != 1 {
		t.Fatalf("the agent received the answer %d times, want once", native)
	}
	s.reply <- PromptResult{FinalText: "done"}
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)
	noSecondPrompt(t, f)
}

func TestAFailedPermissionWaitWriteDoesNotLeaveAWaitingTurnWithoutItsOffer(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	hits := failMoves(f, 1, stateMove(pa.TurnRunning, pa.TurnWaitingPermission))
	offer := pa.PermissionOffer{ID: "offer", Fence: q.Turn.Fence, TurnID: q.Turn.ID, NativeRequestID: "7", ExpiresAt: time.Now().Add(time.Minute),
		Options: []pa.PermissionOption{{ID: "once", Kind: pa.AllowOnce, Allow: true, ReadOnly: true}}}
	if err := f.provider.session().sink(context.Background(), ProtocolEvent{ID: "offer", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Permission: &offer}); err == nil {
		t.Fatal("a permission whose write failed was accepted")
	}
	if hits.Load() != 1 {
		t.Fatalf("the wait write was failed %d times", hits.Load())
	}
	f.store.mu.Lock()
	_, stored := f.store.permissions["offer"]
	f.store.mu.Unlock()
	if turn := f.turn(t, first.ResourceID); stored || turn.State == pa.TurnWaitingPermission {
		t.Fatalf("after the failed write: offer stored %v, turn %s", stored, turn.State)
	}
}

// Quiescing a Bot's history (a stop, a disabled project, a restart) settles
// each pending turn in its own write. A failed write leaves that turn as it
// was and reports the failure; running the same cleanup again settles it.
func TestAFailedQuiesceWriteKeepsTheTurnAndTheSameCleanupSettlesIt(t *testing.T) {
	f := newRuntimeFixture(t)
	f.store.mu.Lock()
	fence := currentFence(f.store.bot, f.store.c)
	f.store.turns["was-running"] = pa.Turn{ID: "was-running", Fence: fence, MessageID: "m1", State: pa.TurnRunning}
	f.store.turns["waiting"] = pa.Turn{ID: "waiting", Fence: fence, MessageID: "m2", State: pa.TurnQueued}
	f.store.order = append(f.store.order, "was-running", "waiting")
	f.store.mu.Unlock()
	hits := failMoves(f, 1, stateMove(pa.TurnRunning, pa.TurnUnknown))
	repo := f.r.o.Repository
	if err := QuiesceHistory(context.Background(), repo, time.Now, func() string { return "cleanup" }, f.key); err == nil {
		t.Fatal("a cleanup whose write failed reported success")
	}
	if hits.Load() != 1 || f.turn(t, "was-running").State != pa.TurnRunning {
		t.Fatalf("after the failed write: %d failures, turn %s", hits.Load(), f.turn(t, "was-running").State)
	}
	if err := QuiesceHistory(context.Background(), repo, time.Now, func() string { return "cleanup-2" }, f.key); err != nil {
		t.Fatalf("the same cleanup after storage recovered: %v", err)
	}
	for id, want := range map[string]pa.TurnState{"was-running": pa.TurnUnknown, "waiting": pa.TurnCancelled} {
		if got := f.turn(t, id).State; got != want {
			t.Errorf("turn %s is %s after the cleanup, want %s", id, got, want)
		}
	}
}

// After a restart, an interrupted turn whose continuation is declined is
// settled as not repeated before the queue behind it is released. A failed
// settlement write keeps the turn unknown and sends nothing; recovering
// again settles it and releases the queue once.
func TestAFailedRestartSettlementSendsNothingAndTheNextRecoveryReleasesTheQueue(t *testing.T) {
	f := newRuntimeFixture(t)
	original, err := f.submit(t, "first request", "first")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	next, err := f.submit(t, "next request", "next")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, original.ResourceID, pa.TurnUnknown)
	var hits atomic.Int32
	options := f.r.o
	options.Clock = func() time.Time { return time.Now().Add(2 * time.Hour) }
	options.Repository = &steerFaultStore{runtimeStore: f.store, commit: func(ctx context.Context, m Mutation) (pa.Receipt, error) {
		if m.Turn != nil && m.Turn.ID == original.ResourceID && m.Turn.State == pa.TurnFailed && hits.Add(1) == 1 {
			return pa.Receipt{}, errInjectedWrite
		}
		return f.store.Commit(ctx, m)
	}}
	r, err := NewRuntime(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	_ = r.Recover(t.Context(), f.key)
	select {
	case q := <-f.provider.sent:
		t.Fatalf("a prompt was sent before the interrupted turn was settled: %s", q.Turn.ID)
	case <-time.After(300 * time.Millisecond):
	}
	if hits.Load() != 1 || f.turn(t, original.ResourceID).State != pa.TurnUnknown {
		t.Fatalf("after the failed settlement: %d failures, turn %s", hits.Load(), f.turn(t, original.ResourceID).State)
	}
	if err = r.Recover(t.Context(), f.key); err != nil {
		t.Fatalf("recovering again after storage recovered: %v", err)
	}
	continued := receivePrompt(t, f.provider)
	if continued.Turn.ID != next.ResourceID {
		t.Fatalf("released prompt = %s", continued.Turn.ID)
	}
	if old := f.turn(t, original.ResourceID); old.State != pa.TurnFailed || old.Failure.Field != pa.RestartNotRepeatedField {
		t.Fatalf("interrupted turn = %s %+v", old.State, old.Failure)
	}
	noSecondPrompt(t, f)
	if f.provider.count() != 2 {
		t.Fatalf("sent %d prompts; the interrupted turn must not be repeated", f.provider.count())
	}
}
