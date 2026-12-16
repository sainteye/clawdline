package projectassistant

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// steerSession is a native session that steers as told. native counts the
// steering calls that reached the agent.
type steerSession struct {
	*runtimeSession
	refuse     error
	outcome    SteerOutcome
	native     *atomic.Int32
	noImages   bool
	noSteering bool
	afterWrite func()
	// lose: the write reaches the agent and its answer is lost.
	lose bool
}

func TestAcceptedFollowUpSettlesAfterTheRequestDisconnects(t *testing.T) {
	f := newRuntimeFixture(t)
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	native := &atomic.Int32{}
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined, afterWrite: disconnect}
	}
	first, err := f.submit(t, "first", "first")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	submission := Submission{
		Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "disconnect", ContentHash: strings.Repeat("a", 64)},
		Message: pa.SendMessage{Fence: f.fence(), Text: "follow up"}, Feature: pa.FeatureState{Enabled: true}, Source: f.source,
		AuthorityCheck: func(ctx context.Context) error { return ctx.Err() },
	}
	receipt, err := f.r.Submit(ctx, submission)
	if err != nil || receipt.State != pa.EffectAccepted || ctx.Err() != context.Canceled {
		t.Fatalf("expected admission followed by disconnect: state=%s request=%v err=%v", receipt.State, ctx.Err(), err)
	}
	turn := f.turn(t, receipt.ResourceID)
	if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID || turn.Steering {
		t.Fatalf("accepted follow-up did not join: state=%s joined=%q steering=%t", turn.State, turn.JoinedTurnID, turn.Steering)
	}
	replay, err := f.r.Submit(t.Context(), submission)
	if err != nil || replay != receipt || native.Load() != 1 {
		t.Fatalf("retry must replay only the receipt: state=%s native writes=%d err=%v", replay.State, native.Load(), err)
	}
}

func TestPersonFollowUpSteersByBotPreference(t *testing.T) {
	for _, tt := range []struct {
		name         string
		preference   pa.ReplyInput
		permission   bool
		notSupported bool
		noSteering   bool
		refuse       error
		lose         bool
		wantJoined   bool
		wantWrites   int32
		wantFallback pa.SteerFallback
		outcome      SteerOutcome
	}{
		{name: "Bot with no saved choice", wantJoined: true, outcome: SteerJoined},
		{name: "working Bot with pictures", preference: pa.ReplyInputSteer, wantJoined: true, outcome: SteerJoined},
		{name: "Bot set to queue", preference: pa.ReplyInputQueue, outcome: SteerJoined},
		{name: "permission card", permission: true, outcome: SteerJoined, wantFallback: pa.SteerFallbackPermissionPending},
		{name: "unverified picture build", notSupported: true, outcome: SteerJoined, wantFallback: pa.SteerFallbackImagesUnsupported},
		{name: "agent without steering", noSteering: true, outcome: SteerJoined, wantFallback: pa.SteerFallbackAgentUnsupported},
		{name: "adapter found no active reply", outcome: SteerNext, wantWrites: 1, wantFallback: pa.SteerFallbackTurnEnded},
		{name: "adapter deferred input", outcome: SteerDeferred, wantWrites: 1, wantFallback: pa.SteerFallbackNotSent},
		{name: "adapter model refused the picture", outcome: SteerImagesUnsupported, wantWrites: 1, wantFallback: pa.SteerFallbackImagesUnsupported},
		{name: "permission arrived at the writer", outcome: SteerPermissionPending, wantWrites: 1, wantFallback: pa.SteerFallbackPermissionPending},
		{name: "refused unread", refuse: SteerRefused(errors.New("pipe closed before the write")), wantFallback: pa.SteerFallbackNotSent},
		{name: "refused as unsupported", refuse: SteerRefused(runtimeFailure(pa.Unsupported, "steering")), wantFallback: pa.SteerFallbackImagesUnsupported},
		{name: "answer lost after the write", lose: true, wantWrites: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.store.bot.ReplyInput = tt.preference
			native := &atomic.Int32{}
			f.provider.wrap = func(s *runtimeSession) ProviderSession {
				return &steerSession{runtimeSession: s, native: native, outcome: tt.outcome, noImages: tt.notSupported, noSteering: tt.noSteering, refuse: tt.refuse, lose: tt.lose}
			}
			first, err := f.submit(t, "first", "first")
			if err != nil {
				t.Fatal(err)
			}
			prompt := receivePrompt(t, f.provider)
			if tt.permission {
				offer := pa.PermissionOffer{ID: "offer", TurnID: prompt.Turn.ID, Fence: prompt.Turn.Fence,
					NativeRequestID: "native", Options: []pa.PermissionOption{{ID: "allow", Label: "Allow once", Kind: pa.AllowOnce, Allow: true}}}
				if err := f.provider.session().sink(t.Context(), ProtocolEvent{ID: "offer", Fence: offer.Fence, TurnID: offer.TurnID, Permission: &offer}); err != nil {
					t.Fatal(err)
				}
			}
			picture := []byte("synthetic picture")
			id := strings.Repeat("42", 32)
			f.r.o.Attachments = runtimeAttachments{id: picture}
			submission := Submission{
				Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "follow-up", ContentHash: strings.Repeat("a", 64)},
				Message: pa.SendMessage{Fence: f.fence(), Text: "follow up",
					Attachments: []pa.Attachment{{ID: id, MediaType: "image/png", Bytes: int64(len(picture))}}},
				Feature: pa.FeatureState{Enabled: true}, Source: f.source, AuthorityCheck: func(context.Context) error { return nil },
			}
			receipt, err := f.r.Submit(t.Context(), submission)
			if err != nil {
				t.Fatalf("a follow-up that fell back must not report an error: %v", err)
			}
			turn := f.turn(t, receipt.ResourceID)
			// The same message delivered twice reaches the agent at most once.
			replay, err := f.r.Submit(t.Context(), submission)
			if err != nil || replay != receipt {
				t.Fatalf("idempotent retry: %+v, %v", replay, err)
			}
			if tt.wantJoined {
				if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID || native.Load() != 1 || turn.SteerFallback != "" {
					t.Fatalf("follow-up did not join the active turn: %+v, native writes %d", turn, native.Load())
				}
				return
			}
			if tt.lose {
				if turn.State != pa.TurnUnknown || turn.Failure == nil || turn.Failure.Field != pa.SteerUnknownField || native.Load() != 1 {
					t.Fatalf("a lost answer must be unknown, never resent: %+v, native writes %d", turn, native.Load())
				}
				return
			}
			if turn.State != pa.TurnQueued || turn.Steering || turn.JoinedTurnID != "" || turn.Failure != nil || native.Load() != tt.wantWrites {
				t.Fatalf("the entire message must queue: %+v, native writes %d", turn, native.Load())
			}
			if turn.SteerFallback != tt.wantFallback {
				t.Fatalf("steer_fallback %q, want %q", turn.SteerFallback, tt.wantFallback)
			}
			f.provider.session().reply <- PromptResult{FinalText: "first"}
			next := receivePrompt(t, f.provider)
			if next.Turn.ID != turn.ID || next.Text != "follow up" || len(next.Images) != 1 || !bytes.Equal(next.Images[0].Data, picture) {
				t.Fatalf("queued follow-up lost content: %+v", next)
			}
			if native.Load() != tt.wantWrites {
				t.Fatalf("the queued message was also steered: native writes %d", native.Load())
			}
		})
	}
}

// Only the person's own words join a reply. Clawdline's notices and input
// without the sender's authority wait for their own turn even when the Bot
// steers; personMessage also excludes rooms, other Bots' requests,
// compaction and lead calls.
func TestOnlyThePersonsMessagesSteer(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*Submission)
	}{
		{name: "host notice", change: func(s *Submission) { s.Notice, s.AuthorityCheck = true, nil }},
		{name: "host notice with a grant", change: func(s *Submission) { s.Notice = true }},
		{name: "work report without a grant", change: func(s *Submission) {
			s.Notice, s.AuthorityCheck, s.Command.IdempotencyKey = true, nil, pa.WorkCompletionPrefix+"task"
		}},
		{name: "no sender authority", change: func(s *Submission) { s.AuthorityCheck = nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			native := &atomic.Int32{}
			f.provider.wrap = func(s *runtimeSession) ProviderSession {
				return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
			}
			if _, err := f.submit(t, "first", "first"); err != nil {
				t.Fatal(err)
			}
			receivePrompt(t, f.provider)
			s := Submission{
				Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "other", ContentHash: strings.Repeat("c", 64)},
				Message: pa.SendMessage{Fence: f.fence(), Text: "not the person"},
				Feature: pa.FeatureState{Enabled: true}, Source: f.source, AuthorityCheck: func(context.Context) error { return nil },
			}
			tt.change(&s)
			receipt, err := f.r.Submit(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			if turn := f.turn(t, receipt.ResourceID); native.Load() != 0 || turn.State != pa.TurnQueued || turn.SteerFallback != "" {
				t.Fatalf("a message that is not the person's was steered: %+v, native writes %d", turn, native.Load())
			}
		})
	}
}

// A work report joins the running reply instead of waiting for a turn of
// its own (2026-11-29): its queued turn ends joined, and the report text is
// what reached the agent. A Bot set to queue keeps reports queued too, and a
// reply that just ended leaves the report to run in its own turn.
func TestWorkReportSteersIntoTheRunningReply(t *testing.T) {
	for _, tt := range []struct {
		name       string
		preference pa.ReplyInput
		outcome    SteerOutcome
		wantJoined bool
		wantWrites int32
	}{
		{name: "steering Bot", outcome: SteerJoined, wantJoined: true, wantWrites: 1},
		{name: "Bot set to queue", preference: pa.ReplyInputQueue, outcome: SteerJoined},
		{name: "reply just ended", outcome: SteerNext, wantWrites: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.store.bot.ReplyInput = tt.preference
			native := &atomic.Int32{}
			var got PromptRequest
			f.provider.wrap = func(s *runtimeSession) ProviderSession {
				return &recordingSteer{steerSession: steerSession{runtimeSession: s, native: native, outcome: tt.outcome}, got: &got}
			}
			first, err := f.submit(t, "first", "first")
			if err != nil {
				t.Fatal(err)
			}
			receivePrompt(t, f.provider)
			report := Submission{
				Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: pa.WorkCompletionPrefix + "task", ContentHash: strings.Repeat("d", 64)},
				Message: pa.SendMessage{Fence: f.fence(), Text: "work report"}, Notice: true,
				Feature: pa.FeatureState{Enabled: true}, Source: f.source, AuthorityCheck: func(context.Context) error { return nil },
			}
			receipt, err := f.r.Submit(t.Context(), report)
			if err != nil {
				t.Fatal(err)
			}
			turn := f.turn(t, receipt.ResourceID)
			if native.Load() != tt.wantWrites {
				t.Fatalf("native steers %d, want %d", native.Load(), tt.wantWrites)
			}
			if tt.wantJoined {
				if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID || got.Text != "work report" || got.Turn.ID != first.ResourceID {
					t.Fatalf("report did not join the running reply: %+v, steered %+v", turn, got)
				}
				replay, err := f.r.Submit(t.Context(), report)
				if err != nil || replay != receipt || native.Load() != 1 {
					t.Fatalf("a replayed report must not reach the agent again: %+v, native %d, %v", replay, native.Load(), err)
				}
				return
			}
			if turn.State != pa.TurnQueued || turn.JoinedTurnID != "" {
				t.Fatalf("report must keep its own turn: %+v", turn)
			}
		})
	}
}

type recordingSteer struct {
	steerSession
	got *PromptRequest
}

func (s *recordingSteer) Steer(ctx context.Context, in PromptRequest) (SteerOutcome, error) {
	*s.got = in
	return s.steerSession.Steer(ctx, in)
}

func (s *steerSession) SupportsSteering(images bool) bool {
	return !s.noSteering && (!images || !s.noImages)
}

func (s *steerSession) Steer(ctx context.Context, _ PromptRequest) (SteerOutcome, error) {
	if s.refuse != nil {
		return "", s.refuse
	}
	s.native.Add(1)
	if s.afterWrite != nil {
		s.afterWrite()
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if s.lose {
		return "", errors.New("connection reset after the write")
	}
	return s.outcome, nil
}

// steerFixture is a fixture whose first message is running and whose second
// waits in the queue behind it.
func steerFixture(t *testing.T, refuse error, outcome SteerOutcome) (f *runtimeFixture, running, queued string, native *atomic.Int32, before pa.Fence) {
	t.Helper()
	f = newRuntimeFixture(t)
	native = &atomic.Int32{}
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		return &steerSession{runtimeSession: s, refuse: refuse, outcome: outcome, native: native}
	}
	before = f.fence()
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	second, err := f.submit(t, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	return f, first.ResourceID, second.ResourceID, native, before
}

func (f *runtimeFixture) fence() pa.Fence {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	return currentFence(f.store.bot, f.store.c)
}

func (f *runtimeFixture) sendNow(id string, fence pa.Fence, turnID string) (pa.Receipt, error) {
	return f.r.SendNow(context.Background(), SendNowRequest{Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: id, ContentHash: strings.Repeat("b", 64)}, Fence: fence, TurnID: turnID})
}

func (f *runtimeFixture) turn(t *testing.T, id string) pa.Turn {
	t.Helper()
	x, err := f.store.Turn(context.Background(), f.key, id)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func failureField(err error) (pa.ErrorCode, string) {
	var f *pa.Failure
	if errors.As(err, &f) {
		return f.Code, f.Field
	}
	return pa.Code(err), ""
}

type steerSettlementStore struct {
	*runtimeStore
	prefix   string
	failures atomic.Int32
}

type steerFaultStore struct {
	*runtimeStore
	commit func(context.Context, Mutation) (pa.Receipt, error)
}

func (s *steerFaultStore) Commit(ctx context.Context, m Mutation) (pa.Receipt, error) {
	return s.commit(ctx, m)
}

func steerFaultFixture(t *testing.T, outcome SteerOutcome, commit func(*runtimeStore, context.Context, Mutation) (pa.Receipt, error)) (*runtimeFixture, string, string, *atomic.Int32) {
	t.Helper()
	f := newRuntimeFixture(t)
	f.r.o.Repository = &steerFaultStore{runtimeStore: f.store, commit: func(ctx context.Context, m Mutation) (pa.Receipt, error) {
		return commit(f.store, ctx, m)
	}}
	f.r.o.Limits.CleanupRetryDelay = 10 * time.Millisecond
	native := &atomic.Int32{}
	f.provider.wrap = func(s *runtimeSession) ProviderSession {
		return &steerSession{runtimeSession: s, outcome: outcome, native: native}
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
	return f, first.ResourceID, second.ResourceID, native
}

func TestSendNowOriginalKeyRecoversDeliveredDuringReply(t *testing.T) {
	injected := errors.New("failed to save first delivered receipt")
	var attempts atomic.Int32
	f, running, queued, native := steerFaultFixture(t, SteerJoined, func(store *runtimeStore, ctx context.Context, m Mutation) (pa.Receipt, error) {
		if m.Command.Operation == pa.SendNowOperation && m.Command.IdempotencyKey == "now" && attempts.Add(1) == 1 {
			return pa.Receipt{}, injected
		}
		return store.Commit(ctx, m)
	})
	if _, err := f.sendNow("now", f.fence(), queued); !errors.Is(err, injected) {
		t.Fatalf("first Send now error = %v, want the injected write failure", err)
	}
	receipt, err := f.sendNow("now", f.fence(), queued)
	if err != nil || receipt.State != pa.EffectDelivered || receipt.ResourceID != queued || native.Load() != 1 {
		t.Fatalf("Send now replay = %+v, %v; native calls = %d", receipt, err, native.Load())
	}
	if turn := f.turn(t, queued); turn.JoinedTurnID != running || turn.Steering || turn.State != pa.TurnSucceeded {
		t.Fatalf("delivered turn = %+v", turn)
	}
	if turn := f.turn(t, running); turn.State != pa.TurnRunning {
		t.Fatalf("reply ended before retry: %+v", turn)
	}
}

func TestSendNowLostStartCommitResponseNeverCallsNativeAndReleasesQueue(t *testing.T) {
	injected := errors.New("commit succeeded but its response was lost")
	var failed atomic.Bool
	f, running, queued, native := steerFaultFixture(t, SteerJoined, func(store *runtimeStore, ctx context.Context, m Mutation) (pa.Receipt, error) {
		receipt, err := store.Commit(ctx, m)
		if err == nil && m.Command.Operation == pa.SendNowOperation && strings.HasPrefix(m.Command.IdempotencyKey, "runtime-steer-start-") && failed.CompareAndSwap(false, true) {
			return pa.Receipt{}, injected
		}
		return receipt, err
	})
	if _, err := f.sendNow("now", f.fence(), queued); !errors.Is(err, injected) {
		t.Fatalf("Send now error = %v, want lost commit response", err)
	}
	f.provider.session().reply <- PromptResult{FinalText: "first done"}
	awaitTurn(t, f, running, pa.TurnSucceeded)
	if next := receivePrompt(t, f.provider); next.Turn.ID != queued || native.Load() != 0 {
		t.Fatalf("next prompt = %s, native steer calls = %d, want %s and zero", next.Turn.ID, native.Load(), queued)
	}
}

func TestSteeringSettlementSurvivesFailedWorkerCompletion(t *testing.T) {
	injected := errors.New("settlement, finish and finish repair writes failed")
	var settleAttempts, finishAttempts atomic.Int32
	f, running, queued, native := steerFaultFixture(t, SteerJoined, func(store *runtimeStore, ctx context.Context, m Mutation) (pa.Receipt, error) {
		if m.Command.Operation == pa.SendNowOperation && m.Command.IdempotencyKey == "now" && settleAttempts.Add(1) <= 5 ||
			m.Command.Operation == pa.SendOperation && strings.HasPrefix(m.Command.IdempotencyKey, "runtime-finish-") && finishAttempts.Add(1) <= 2 {
			return pa.Receipt{}, injected
		}
		return store.Commit(ctx, m)
	})
	if _, err := f.sendNow("now", f.fence(), queued); !errors.Is(err, injected) {
		t.Fatalf("Send now error = %v, want the injected write failure", err)
	}
	f.provider.session().reply <- PromptResult{FinalText: "first done"}
	eventually(t, func() bool { return f.turn(t, running).State == pa.TurnUnknown && f.r.Usage().ActiveActors == 0 })
	turn := f.turn(t, queued)
	if turn.State != pa.TurnSucceeded || turn.Steering || native.Load() != 1 {
		t.Fatalf("worker exited with unsettled delivery: %+v; native calls = %d", turn, native.Load())
	}
	if lost := f.turn(t, running); lost.State != pa.TurnUnknown || lost.Failure == nil || lost.Failure.Field != WorkerLostField {
		t.Fatalf("the worker's interrupted reply should be available for review: %+v", lost)
	}
	receipt, err := f.sendNow("now", f.fence(), queued)
	if err != nil || receipt.State != pa.EffectDelivered || native.Load() != 1 {
		t.Fatalf("Send now replay = %+v, %v; native calls = %d", receipt, err, native.Load())
	}
}

func TestSteeringQueueResumesAfterSettlementStorageRecovers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome SteerOutcome
		effect  pa.EffectState
	}{
		{name: "joined", outcome: SteerJoined, effect: pa.EffectDelivered},
		{name: "needs its own prompt", outcome: SteerNext, effect: pa.EffectAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			injected := errors.New("settlement storage temporarily unavailable")
			var attempts atomic.Int32
			f, running, queued, native := steerFaultFixture(t, tc.outcome, func(store *runtimeStore, ctx context.Context, m Mutation) (pa.Receipt, error) {
				if m.Command.Operation == pa.SendNowOperation && m.Command.IdempotencyKey == "now" && attempts.Add(1) <= 5 {
					return pa.Receipt{}, injected
				}
				return store.Commit(ctx, m)
			})
			later, err := f.submit(t, "three", "three")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.sendNow("now", f.fence(), queued); !errors.Is(err, injected) {
				t.Fatalf("Send now error = %v, want the injected write failure", err)
			}
			if turn := f.turn(t, queued); turn.State != pa.TurnQueued || !turn.Steering {
				t.Fatalf("unsettled input must stay held: %+v", turn)
			}
			f.provider.session().reply <- PromptResult{FinalText: "first done"}
			awaitTurn(t, f, running, pa.TurnSucceeded)

			next := receivePrompt(t, f.provider)
			if tc.outcome == SteerNext {
				if next.Turn.ID != queued || next.Text != "two" {
					t.Fatalf("the deferred input must be the next complete prompt: %+v", next)
				}
				f.provider.session().reply <- PromptResult{FinalText: "second done"}
				next = receivePrompt(t, f.provider)
			}
			if next.Turn.ID != later.ResourceID || next.Text != "three" || native.Load() != 1 {
				t.Fatalf("later prompt = %q with %d native steering calls, want the third message and one call", next.Text, native.Load())
			}
			command := pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "now", ContentHash: strings.Repeat("b", 64)}
			receipt, err := f.store.Receipt(t.Context(), command)
			if err != nil || receipt == nil || receipt.State != tc.effect || receipt.ResourceID != queued || attempts.Load() != 6 {
				t.Fatalf("settled receipt = %+v, %v; writes = %d, want %s after six writes", receipt, err, attempts.Load(), tc.effect)
			}
			if turn := f.turn(t, queued); turn.Steering || tc.outcome == SteerJoined && turn.JoinedTurnID != running {
				t.Fatalf("queue state after settlement: %+v", turn)
			}
		})
	}
}

func TestSteeringSettlementRetryReleasesActorWhenStorageStaysDown(t *testing.T) {
	injected := errors.New("settlement storage down")
	var down atomic.Bool
	down.Store(true)
	f, running, queued, native := steerFaultFixture(t, SteerJoined, func(store *runtimeStore, ctx context.Context, m Mutation) (pa.Receipt, error) {
		if m.Command.Operation == pa.SendNowOperation && m.Command.IdempotencyKey == "now" && down.Load() {
			return pa.Receipt{}, injected
		}
		return store.Commit(ctx, m)
	})
	later, err := f.submit(t, "three", "three")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.sendNow("now", f.fence(), queued); !errors.Is(err, injected) {
		t.Fatalf("Send now error = %v, want the injected write failure", err)
	}
	f.provider.session().reply <- PromptResult{FinalText: "first done"}
	awaitTurn(t, f, running, pa.TurnSucceeded)
	eventually(t, func() bool { return f.r.Usage().ActiveActors == 0 })
	if turn := f.turn(t, queued); turn.State != pa.TurnQueued || !turn.Steering || native.Load() != 1 {
		t.Fatalf("parked settlement = %+v, native steering calls = %d", turn, native.Load())
	}
	down.Store(false)
	receipt, err := f.sendNow("now", f.fence(), queued)
	if err != nil || receipt.State != pa.EffectDelivered || native.Load() != 1 {
		t.Fatalf("Send now replay = %+v, %v; native calls = %d", receipt, err, native.Load())
	}
	if next := receivePrompt(t, f.provider); next.Turn.ID != later.ResourceID {
		t.Fatalf("next prompt after recovery = %s, want %s", next.Turn.ID, later.ResourceID)
	}
}

func (s *steerSettlementStore) Commit(ctx context.Context, m Mutation) (pa.Receipt, error) {
	if m.Command.Operation == pa.SendNowOperation && strings.HasPrefix(m.Command.IdempotencyKey, s.prefix) && s.failures.Add(-1) >= 0 {
		return pa.Receipt{}, runtimeFailure(pa.OutcomeUnknown, "injected_settlement_write")
	}
	return s.runtimeStore.Commit(ctx, m)
}

func personFollowUp(f *runtimeFixture, id, words string) Submission {
	return Submission{
		Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: id, ContentHash: strings.Repeat("e", 64)},
		Message: pa.SendMessage{Fence: f.fence(), Text: words}, Feature: pa.FeatureState{Enabled: true}, Source: f.source,
		AuthorityCheck: func(context.Context) error { return nil },
	}
}

func TestSteeringSettlementRecoversWithoutAnotherNativeRequest(t *testing.T) {
	for _, tc := range []struct {
		name, prefix string
		refusal      error
		outcome      SteerOutcome
		reason       pa.SteerFallback
		nativeCalls  int32
	}{
		{name: "refused before write", prefix: "runtime-steer-refused-", refusal: SteerRefused(errors.New("before write")), reason: pa.SteerFallbackNotSent},
		{name: "adapter requires a new prompt", prefix: "runtime-auto-steer-", outcome: SteerNext, reason: pa.SteerFallbackTurnEnded, nativeCalls: 1},
		{name: "already joined", prefix: "runtime-auto-steer-", outcome: SteerJoined, nativeCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			store := &steerSettlementStore{runtimeStore: f.store, prefix: tc.prefix}
			store.failures.Store(2)
			f.r.o.Repository = store
			f.r.o.Limits.CleanupRetryDelay = time.Millisecond
			native := &atomic.Int32{}
			f.provider.wrap = func(s *runtimeSession) ProviderSession {
				return &steerSession{runtimeSession: s, native: native, refuse: tc.refusal, outcome: tc.outcome}
			}
			first, err := f.submit(t, "first", "first")
			if err != nil {
				t.Fatal(err)
			}
			receivePrompt(t, f.provider)
			followUp := personFollowUp(f, "second", "second")
			receipt, err := f.r.Submit(t.Context(), followUp)
			if err != nil || receipt.State != pa.EffectAccepted || store.failures.Load() > 1 {
				t.Fatalf("expected accepted send and a settlement write failure: %+v, %v", receipt, err)
			}
			if replay, err := f.r.Submit(t.Context(), followUp); err != nil || replay != receipt {
				t.Fatalf("send replay = %+v, %v, want %+v", replay, err, receipt)
			}
			third, err := f.r.Submit(t.Context(), personFollowUp(f, "third", "third"))
			if err != nil {
				t.Fatal(err)
			}
			f.provider.session().reply <- PromptResult{FinalText: "first done"}
			awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)
			want := receipt.ResourceID
			if tc.outcome == SteerJoined {
				want = third.ResourceID
			}
			if input := receivePrompt(t, f.provider); input.Turn.ID != want {
				t.Fatalf("next standalone prompt = %s, want %s", input.Turn.ID, want)
			}
			turn := f.turn(t, receipt.ResourceID)
			if turn.Steering {
				t.Fatalf("steering intent survived settlement: %+v", turn)
			}
			if tc.outcome == SteerJoined {
				if turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID {
					t.Fatalf("confirmed injection was lost: %+v", turn)
				}
			} else {
				f.store.mu.Lock()
				events := clone(f.store.events)
				f.store.mu.Unlock()
				if !slices.ContainsFunc(events, func(event pa.Event) bool {
					t := event.Turn
					return t != nil && t.ID == turn.ID && t.State == pa.TurnQueued && !t.Steering && t.SteerFallback == tc.reason
				}) {
					t.Fatalf("missing queued update with fallback %q", tc.reason)
				}
				f.provider.session().reply <- PromptResult{FinalText: "second done"}
				if input := receivePrompt(t, f.provider); input.Turn.ID != third.ResourceID {
					t.Fatalf("third prompt = %s, want %s", input.Turn.ID, third.ResourceID)
				}
			}
			if got := native.Load(); got != tc.nativeCalls {
				t.Fatalf("native steer calls = %d, want %d", got, tc.nativeCalls)
			}
		})
	}
}

type steerTestCharter struct{}

func (steerTestCharter) CurrentCharter(context.Context, pa.ProjectScope) (int64, string, error) {
	return 2, "Current charter body", nil
}
func (steerTestCharter) DeliveredCharter(context.Context, pa.Bot) (int64, string, error) {
	return 0, "", nil
}
func (steerTestCharter) CharterDelivered(context.Context, pa.Bot, string, int64) error { return nil }

func TestCharterRequestsKeepTheirStructuredContextInAFullTurn(t *testing.T) {
	fix := pa.CharterFix{ProjectID: "project", ReportID: "report", Version: 1,
		Source: pa.ConflictInWorkspaceFile, Path: "guides/policy.md",
		BotSentence: "old wording", CharterSentence: "new wording", Suggested: "suggested wording"}
	for _, tc := range []struct {
		name       string
		preference pa.ReplyInput
		edit       *pa.CharterEdit
		fix        *pa.CharterFix
		want       []string
	}{
		{name: "automatic charter edit", edit: &pa.CharterEdit{ProjectID: "project", Target: pa.CharterEditText}, want: []string{"Current charter body"}},
		{name: "automatic charter fix", fix: &fix, want: []string{fix.Path, fix.CharterSentence, fix.Suggested}},
		{name: "manual charter edit", preference: pa.ReplyInputQueue, edit: &pa.CharterEdit{ProjectID: "project", Target: pa.CharterEditText}, want: []string{"Current charter body"}},
		{name: "manual charter fix", preference: pa.ReplyInputQueue, fix: &fix, want: []string{fix.Path, fix.CharterSentence, fix.Suggested}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.store.bot.Lead, f.store.bot.ReplyInput = true, tc.preference
			f.r.o.Charter = steerTestCharter{}
			native := &atomic.Int32{}
			f.provider.wrap = func(s *runtimeSession) ProviderSession {
				return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
			}
			if _, err := f.submit(t, "first", "first"); err != nil {
				t.Fatal(err)
			}
			receivePrompt(t, f.provider)
			submission := personFollowUp(f, "charter", "Please update the wording")
			submission.CharterEdit, submission.CharterFix = tc.edit, tc.fix
			receipt, err := f.r.Submit(t.Context(), submission)
			if err != nil {
				t.Fatal(err)
			}
			if tc.preference == pa.ReplyInputQueue {
				if result, err := f.sendNow("now", f.fence(), receipt.ResourceID); err != nil || result.State != pa.EffectAccepted {
					t.Fatalf("structured request should stay accepted for the next turn: state=%s, err=%v", result.State, err)
				}
			}
			if turn := f.turn(t, receipt.ResourceID); turn.State != pa.TurnQueued || turn.JoinedTurnID != "" || native.Load() != 0 {
				t.Fatalf("structured request left the queue: state=%s, joined=%q, native calls=%d", turn.State, turn.JoinedTurnID, native.Load())
			}
			f.provider.session().reply <- PromptResult{FinalText: "first done"}
			input := receivePrompt(t, f.provider)
			for _, word := range tc.want {
				if !strings.Contains(input.Text, word) {
					t.Fatalf("standalone prompt missing %q: %q", word, input.Text)
				}
			}
			if input.Turn.ID != receipt.ResourceID || !strings.Contains(input.Text, submission.Message.Text) {
				t.Fatalf("wrong standalone prompt: %+v", input)
			}
		})
	}
}

// An agent that refuses before anything reaches it leaves the message in the
// queue: no unknown outcome, no halted worker, and the page is told the agent
// cannot steer.
func TestSendNowRefusedBeforeTheAgentKeepsTheMessageQueued(t *testing.T) {
	f, running, queued, native, _ := steerFixture(t, SteerRefused(runtimeFailure(pa.Unsupported, "steering")), "")
	_, err := f.sendNow("now", f.fence(), queued)
	if code, field := failureField(err); code != pa.Unsupported || field != SteeringField {
		t.Fatalf("a refused steer answered %v", err)
	}
	if turn := f.turn(t, queued); turn.State != pa.TurnQueued || turn.Steering || turn.Failure != nil {
		t.Fatalf("the refused message left the queue: %+v", turn)
	}
	if native.Load() != 0 {
		t.Fatal("the agent received the refused message")
	}
	// The worker carries on: the message runs in its own turn.
	f.provider.session().reply <- PromptResult{FinalText: "first"}
	awaitTurn(t, f, running, pa.TurnSucceeded)
	if q := receivePrompt(t, f.provider); q.Turn.ID != queued || q.Text != "two" {
		t.Fatalf("the queued message did not run next: %+v", q)
	}
	// The same press can come again without colliding with its first records.
	f.provider.session().reply <- PromptResult{FinalText: "second"}
	awaitTurn(t, f, queued, pa.TurnSucceeded)
}

// A press that arrives after its message started answers that it is running.
func TestSendNowOnAMessageAlreadyRunningSucceeds(t *testing.T) {
	f, running, _, native, _ := steerFixture(t, nil, SteerJoined)
	receipt, err := f.sendNow("now", f.fence(), running)
	if err != nil || receipt.State != pa.EffectAccepted || receipt.ResourceID != running {
		t.Fatalf("Send now on a running message: %+v %v", receipt, err)
	}
	if native.Load() != 0 {
		t.Fatal("a running message was steered into itself")
	}
}

// A press that arrives as the running turn ends answers that the message runs
// next, not that Send now is unsupported.
func TestSendNowAsTheRunningTurnEndsSaysTheMessageRunsNext(t *testing.T) {
	f, _, queued, native, _ := steerFixture(t, nil, SteerJoined)
	f.store.mu.Lock()
	f.store.c.ActiveTurnID = ""
	f.store.mu.Unlock()
	receipt, err := f.sendNow("now", f.fence(), queued)
	if err != nil || receipt.State != pa.EffectAccepted || receipt.ResourceID != queued {
		t.Fatalf("Send now as the turn ended: %+v %v", receipt, err)
	}
	if turn := f.turn(t, queued); turn.State != pa.TurnQueued || turn.Steering || native.Load() != 0 {
		t.Fatalf("the message did not stay queued untouched: %+v", turn)
	}
}

// Every turn start mints a generation, so a phone that read the queue before
// the running turn started still names the same chat; that is enough.
func TestSendNowAcceptsAFenceFromBeforeTheRunningTurnStarted(t *testing.T) {
	f, running, queued, native, before := steerFixture(t, nil, SteerJoined)
	if before.Generation == f.fence().Generation {
		t.Fatal("the fixture did not mint a generation")
	}
	receipt, err := f.sendNow("now", before, queued)
	if err != nil || receipt.State != pa.EffectDelivered {
		t.Fatalf("Send now with an earlier generation: %+v %v", receipt, err)
	}
	if turn := f.turn(t, queued); turn.State != pa.TurnSucceeded || turn.JoinedTurnID != running || native.Load() != 1 {
		t.Fatalf("the message did not join the running turn: %+v", turn)
	}
	other := before
	other.ConversationID = "another-chat"
	if _, err = f.sendNow("elsewhere", other, queued); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("a fence naming another chat answered %v", err)
	}
}

// A press while an earlier Agent process could not be confirmed stopped was
// never accepted; it says busy, not that its effect is unknown.
func TestSendNowAndQueueEditBehindARetainedCleanupAreNotAccepted(t *testing.T) {
	f, p := lifecycleFixture(t)
	p.closeUnknown.Store(true)
	first, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	f.provider.session().reply <- PromptResult{FinalText: "done"}
	awaitTurn(t, f, first.ResourceID, pa.TurnUnknown)
	eventually(t, func() bool { return !f.r.Usage().Known })
	if _, err = f.sendNow("now", f.fence(), first.ResourceID); pa.Code(err) != pa.CapacityFull {
		t.Fatalf("Send now behind a retained cleanup answered %v", err)
	}
	if _, err = f.editQueue("begin", f.fence(), first.ResourceID, "", "begin", ""); pa.Code(err) != pa.CapacityFull {
		t.Fatalf("a queue edit behind a retained cleanup answered %v", err)
	}
}

// A decision card asked in this chat steers like the person's follow-up; one
// answering another Bot's exchange stays queued (and manual SendNow records
// scope fallback) so forwardDecision delivers its reply back to the requester.
func TestOwnChatDecisionReplySteersWhilePeerDecisionQueues(t *testing.T) {
	makeDecision := func(f *runtimeFixture, id, exchangeID string) *pa.PermissionOffer {
		return &pa.PermissionOffer{
			ID:               id,
			Fence:            f.fence(),
			State:            pa.PermissionResolved,
			SelectedOptionID: "reply-1",
			Kind:             pa.DecisionOfferKind,
			Decision: &pa.DecisionRequest{
				Question:   "Proceed with the cleanup?",
				AnswerText: "Yes, clean it up",
				ExchangeID: exchangeID,
			},
		}
	}

	t.Run("own chat decision steers automatically", func(t *testing.T) {
		f := newRuntimeFixture(t)
		native := &atomic.Int32{}
		var got PromptRequest
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			return &recordingSteer{steerSession: steerSession{runtimeSession: s, native: native, outcome: SteerJoined}, got: &got}
		}
		first, err := f.submit(t, "first", "first")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		sub := personFollowUp(f, "decision-own", "Yes, clean it up")
		sub.Decision = makeDecision(f, "decision-1", "")
		receipt, err := f.r.Submit(t.Context(), sub)
		if err != nil {
			t.Fatal(err)
		}
		turn := f.turn(t, receipt.ResourceID)
		if native.Load() != 1 || turn.State != pa.TurnSucceeded || turn.JoinedTurnID != first.ResourceID {
			t.Fatalf("own-chat decision did not steer: state=%s joined=%q native=%d", turn.State, turn.JoinedTurnID, native.Load())
		}
		if got.Text != "Yes, clean it up" || got.Turn.ID != first.ResourceID {
			t.Fatalf("steered prompt mismatch: %+v", got)
		}
	})

	t.Run("peer exchange decision queues and refuses manual steer with scope fallback", func(t *testing.T) {
		f := newRuntimeFixture(t)
		native := &atomic.Int32{}
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
		}
		if _, err := f.submit(t, "first", "first"); err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		sub := personFollowUp(f, "decision-peer", "Approved for peer")
		sub.Decision = makeDecision(f, "decision-2", "exchange-1")
		receipt, err := f.r.Submit(t.Context(), sub)
		if err != nil {
			t.Fatal(err)
		}
		turn := f.turn(t, receipt.ResourceID)
		if native.Load() != 0 || turn.State != pa.TurnQueued || turn.JoinedTurnID != "" {
			t.Fatalf("peer decision steered unexpectedly: %+v native=%d", turn, native.Load())
		}
		nowReceipt, err := f.sendNow("now-peer", f.fence(), receipt.ResourceID)
		if err != nil || nowReceipt.State != pa.EffectAccepted {
			t.Fatalf("manual SendNow on peer decision: %+v %v", nowReceipt, err)
		}
		turn = f.turn(t, receipt.ResourceID)
		if native.Load() != 0 || turn.State != pa.TurnQueued || turn.SteerFallback != pa.SteerFallbackScope {
			t.Fatalf("peer decision after manual SendNow = %+v native=%d, want queued/scope", turn, native.Load())
		}
	})

	t.Run("secret handoff reply stays queued", func(t *testing.T) {
		f := newRuntimeFixture(t)
		native := &atomic.Int32{}
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
		}
		if _, err := f.submit(t, "first", "first"); err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		sub := personFollowUp(f, "secret-handoff-reply", "Secret delivered")
		sub.Decision = &pa.PermissionOffer{
			ID:    "secret-1",
			Fence: f.fence(),
			State: pa.PermissionResolved,
			Kind:  pa.SecretHandoffOfferKind,
		}
		receipt, err := f.r.Submit(t.Context(), sub)
		if err != nil {
			t.Fatal(err)
		}
		turn := f.turn(t, receipt.ResourceID)
		if native.Load() != 0 || turn.State != pa.TurnQueued || turn.JoinedTurnID != "" {
			t.Fatalf("secret handoff reply steered unexpectedly: %+v native=%d", turn, native.Load())
		}
	})
}

// When a manual SendNow press cannot steer into the running turn, it persists
// the fallback reason and emits a TurnUpdated event so the console explains
// why the bubble stayed queued instead of appearing unresponsive.
func TestManualSendNowRecordsFallbackReasonWhenStaysQueued(t *testing.T) {
	f, _, queued, native, _ := steerFixture(t, nil, SteerJoined)
	f.store.mu.Lock()
	f.store.c.ActiveTurnID = ""
	beforeEvents := len(f.store.events)
	f.store.mu.Unlock()

	receipt, err := f.sendNow("now-1", f.fence(), queued)
	if err != nil || receipt.State != pa.EffectAccepted || receipt.ResourceID != queued {
		t.Fatalf("manual SendNow fallback receipt = %+v err=%v", receipt, err)
	}
	turn := f.turn(t, queued)
	if turn.State != pa.TurnQueued || turn.Steering || turn.SteerFallback != pa.SteerFallbackTurnEnded || native.Load() != 0 {
		t.Fatalf("turn after manual SendNow = %+v native=%d, want queued/%s", turn, native.Load(), pa.SteerFallbackTurnEnded)
	}
	f.store.mu.Lock()
	emitted := slices.ContainsFunc(f.store.events[beforeEvents:], func(e pa.Event) bool {
		return e.Kind == pa.TurnUpdated && e.Turn != nil && e.Turn.ID == queued && e.Turn.SteerFallback == pa.SteerFallbackTurnEnded
	})
	eventsAfterFirst := len(f.store.events)
	f.store.mu.Unlock()
	if !emitted {
		t.Fatal("manual SendNow fallback emitted no TurnUpdated event with steer_fallback")
	}
	// Replaying the same manual SendNow key returns the original receipt
	// without writing a duplicate turn update.
	replayed, err := f.sendNow("now-1", f.fence(), queued)
	if err != nil || replayed != receipt {
		t.Fatalf("replayed manual SendNow = %+v want %+v err=%v", replayed, receipt, err)
	}
	f.store.mu.Lock()
	eventsAfterReplay := len(f.store.events)
	f.store.mu.Unlock()
	if eventsAfterReplay != eventsAfterFirst {
		t.Fatalf("replayed manual SendNow emitted %d extra events", eventsAfterReplay-eventsAfterFirst)
	}
	// A second manual press with a fresh command key still returns EffectAccepted.
	second, err := f.sendNow("now-2", f.fence(), queued)
	if err != nil || second.State != pa.EffectAccepted || second.ResourceID != queued {
		t.Fatalf("repeated manual SendNow = %+v err=%v", second, err)
	}
}

type failingReceiptRepository struct {
	Repository
	failReceipt atomic.Bool
}

func (r *failingReceiptRepository) Receipt(ctx context.Context, c pa.Command) (*pa.Receipt, error) {
	if r.failReceipt.Load() {
		return nil, errors.New("synthetic sqlite read error")
	}
	return r.Repository.Receipt(ctx, c)
}

// A request cancelled before Submit commits anything (after replayCommand
// confirmed no prior receipt) is provably NotSent, not pa_outcome_unknown.
// Unexpected store errors and unreadable receipt lookups keep their uncertain
// outcome instead of being disguised as offline refusals.
func TestSubmitPreCommitCancellationReturnsNotSentNotOutcomeUnknown(t *testing.T) {
	f := newRuntimeFixture(t)
	receiptRepo := &failingReceiptRepository{Repository: f.store}
	f.r.o.Repository = receiptRepo
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.provider.onCapabilities = func() {
		cancel()
		f.provider.capsErr = context.Canceled
	}
	sub := personFollowUp(f, "cancelled-decision", "Answer text")
	sub.Decision = &pa.PermissionOffer{
		ID:               "decision-cancel",
		Fence:            f.fence(),
		State:            pa.PermissionResolved,
		SelectedOptionID: "reply-1",
		Kind:             pa.DecisionOfferKind,
		Decision:         &pa.DecisionRequest{Question: "Continue?", AnswerText: "Answer text"},
	}
	_, err := f.r.Submit(ctx, sub)
	if code, field := failureField(err); code != pa.Offline || field != "submit_admit" {
		t.Fatalf("pre-commit cancellation returned code=%s field=%q err=%v, want %s/submit_admit", code, field, err, pa.Offline)
	}
	f.store.mu.Lock()
	turns := len(f.store.turns)
	f.store.mu.Unlock()
	if turns != 0 {
		t.Fatalf("cancelled Submit wrote %d turns, want 0", turns)
	}
	// Non-cancellation untyped errors during admission are not disguised as Offline.
	f.provider.onCapabilities = nil
	f.provider.capsErr = errors.New("unexpected local io failure")
	if _, err := f.r.Submit(t.Context(), sub); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatalf("unexpected untyped admission error returned code=%s err=%v, want %s", pa.Code(err), err, pa.OutcomeUnknown)
	}
	// Retrying once capabilities succeed admits cleanly.
	f.provider.capsErr = nil
	receipt, err := f.r.Submit(t.Context(), sub)
	if err != nil || receipt.State != pa.EffectAccepted {
		t.Fatalf("retry after pre-commit cancellation failed: %+v %v", receipt, err)
	}
	// If a later replay cannot read receipts, keep pa_outcome_unknown (not NotSent),
	// then replay the original receipt once storage recovers.
	receiptRepo.failReceipt.Store(true)
	if _, err := f.r.Submit(t.Context(), sub); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatalf("unreadable prior receipt returned code=%s err=%v, want %s", pa.Code(err), err, pa.OutcomeUnknown)
	}
	receiptRepo.failReceipt.Store(false)
	replayed, err := f.r.Submit(t.Context(), sub)
	if err != nil || replayed != receipt {
		t.Fatalf("replay after receipt read recovery = %+v want %+v err=%v", replayed, receipt, err)
	}
}

func TestSteerDuringManualResumeAndRoutines(t *testing.T) {
	startManualResume := func(t *testing.T, replyInput pa.ReplyInput) (*runtimeFixture, *Engine, *atomic.Int32, PromptRequest) {
		t.Helper()
		f := newRuntimeFixture(t)
		f.store.mu.Lock()
		f.store.bot.ReplyInput = replyInput
		f.store.mu.Unlock()
		native := &atomic.Int32{}
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
		}
		orig, err := f.submit(t, "original work", "orig-1")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		closeWithLegacyRestart(t, f, orig.ResourceID, RestartConfirmedField)

		restarted, err := NewRuntime(f.r.o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = restarted.Close(context.Background()) })
		cmd := runtimeCommand(f.key, pa.SendOperation, pa.RestartContinuationPrefix+orig.ResourceID, orig.ResourceID)
		manualReceipt, err := restarted.Submit(t.Context(), Submission{
			Command:        cmd,
			Message:        pa.SendMessage{Fence: f.fence(), Text: resumePrompt},
			Feature:        pa.FeatureState{Enabled: true},
			Source:         f.source,
			Notice:         true,
			RestartSource:  orig.ResourceID,
			AuthorityCheck: func(context.Context) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		manual := receivePrompt(t, f.provider)
		if manual.Turn.ID != manualReceipt.ResourceID || !manual.Turn.ManualResume || pa.RestartReadOnlyTurn(manual.Turn) {
			t.Fatalf("expected real ManualResume turn, got %+v", manual.Turn)
		}
		return f, restarted, native, manual
	}

	t.Run("real manual resume allows automatic steering", func(t *testing.T) {
		f, restarted, native, manual := startManualResume(t, pa.ReplyInputSteer)
		second, err := restarted.Submit(t.Context(), personFollowUp(f, "second", "new instruction during manual resume"))
		if err != nil {
			t.Fatal(err)
		}
		turn := f.turn(t, second.ResourceID)
		if native.Load() != 1 || turn.State != pa.TurnSucceeded || turn.JoinedTurnID != manual.Turn.ID {
			t.Fatalf("steer during manual resume = state:%s joined:%q fallback:%q native=%d", turn.State, turn.JoinedTurnID, turn.SteerFallback, native.Load())
		}
		f.provider.session().reply <- PromptResult{FinalText: "done"}
	})

	t.Run("real manual resume allows queue-mode manual SendNow", func(t *testing.T) {
		f, restarted, native, manual := startManualResume(t, pa.ReplyInputQueue)
		second, err := restarted.Submit(t.Context(), personFollowUp(f, "second-q", "manual send now during manual resume"))
		if err != nil {
			t.Fatal(err)
		}
		if turn := f.turn(t, second.ResourceID); turn.State != pa.TurnQueued || native.Load() != 0 {
			t.Fatalf("queue-mode follow-up should start queued, got %+v native=%d", turn, native.Load())
		}
		rec, err := restarted.SendNow(t.Context(), SendNowRequest{
			Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "now-manual", ContentHash: strings.Repeat("c", 64)},
			Fence:   f.fence(),
			TurnID:  second.ResourceID,
		})
		if err != nil || rec.State != pa.EffectDelivered {
			t.Fatalf("manual SendNow during manual resume = %+v %v", rec, err)
		}
		turn := f.turn(t, second.ResourceID)
		if native.Load() != 1 || turn.State != pa.TurnSucceeded || turn.JoinedTurnID != manual.Turn.ID {
			t.Fatalf("turn after manual SendNow = state:%s joined:%q fallback:%q native=%d", turn.State, turn.JoinedTurnID, turn.SteerFallback, native.Load())
		}
		f.provider.session().reply <- PromptResult{FinalText: "done"}
	})

	t.Run("real automatic read-only restart continuation refuses steering", func(t *testing.T) {
		f := newRuntimeFixture(t)
		native := &atomic.Int32{}
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
		}
		orig, err := f.submit(t, "original work", "orig-ro")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		closeWithLegacyRestart(t, f, orig.ResourceID, RestartConfirmedField)

		restarted, err := NewRuntime(f.r.o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = restarted.Close(context.Background()) })
		if err := restarted.ResumeInterrupted(t.Context(), f.key); err != nil {
			t.Fatal(err)
		}
		resumed := receivePrompt(t, f.provider)
		if !pa.RestartReadOnlyTurn(resumed.Turn) {
			t.Fatalf("expected automatic read-only restart continuation, got %+v", resumed.Turn)
		}

		second, err := restarted.Submit(t.Context(), personFollowUp(f, "second-ro", "blocked during readonly recovery"))
		if err != nil {
			t.Fatal(err)
		}
		turn := f.turn(t, second.ResourceID)
		if native.Load() != 0 || turn.State != pa.TurnQueued || turn.SteerFallback != pa.SteerFallbackScope {
			t.Fatalf("auto steer during read-only restart = %+v native=%d, want queued/scope", turn, native.Load())
		}
		_, err = restarted.SendNow(t.Context(), SendNowRequest{
			Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "now-ro", ContentHash: strings.Repeat("d", 64)},
			Fence:   f.fence(),
			TurnID:  second.ResourceID,
		})
		if pa.Code(err) != pa.ReadOnly {
			t.Fatalf("manual SendNow during read-only restart = %v, want pa.ReadOnly", err)
		}
		f.provider.session().reply <- PromptResult{FinalText: "inspected"}
		receivePrompt(t, f.provider)
		f.provider.session().reply <- PromptResult{FinalText: "handled queued"}
	})

	t.Run("activeTurnIsolatedRoutineLocked fails closed on empty or missing binding", func(t *testing.T) {
		f := newRuntimeFixture(t)
		sc := f.r.steer
		if iso, err := sc.activeTurnIsolatedRoutineLocked(t.Context(), f.key, pa.Turn{ID: "t1"}); err != nil || iso {
			t.Fatalf("non-routine turn = (%v, %v), want (false, nil)", iso, err)
		}
		if iso, err := sc.activeTurnIsolatedRoutineLocked(t.Context(), f.key, pa.Turn{ID: "t2", RoutineRunID: "r1"}); err != nil || !iso {
			t.Fatalf("empty BindingID routine = (%v, %v), want (true, nil)", iso, err)
		}
		missingFence := f.fence()
		missingFence.BindingID = "missing-binding"
		if iso, err := sc.activeTurnIsolatedRoutineLocked(t.Context(), f.key, pa.Turn{ID: "t3", RoutineRunID: "r2", Fence: missingFence}); err != nil || !iso {
			t.Fatalf("missing binding routine = (%v, %v), want (true, nil)", iso, err)
		}
		f.store.mu.Lock()
		f.store.bindings["b-main"] = pa.ExecutionBinding{Fence: pa.Fence{Key: f.key, BindingID: "b-main"}, SessionSlot: ""}
		f.store.bindings["b-iso"] = pa.ExecutionBinding{Fence: pa.Fence{Key: f.key, BindingID: "b-iso"}, SessionSlot: "routine-r3"}
		f.store.mu.Unlock()
		mainFence := f.fence()
		mainFence.BindingID = "b-main"
		if iso, err := sc.activeTurnIsolatedRoutineLocked(t.Context(), f.key, pa.Turn{ID: "t4", RoutineRunID: "r3", Fence: mainFence}); err != nil || iso {
			t.Fatalf("main-session routine = (%v, %v), want (false, nil)", iso, err)
		}
		isoFence := f.fence()
		isoFence.BindingID = "b-iso"
		if iso, err := sc.activeTurnIsolatedRoutineLocked(t.Context(), f.key, pa.Turn{ID: "t5", RoutineRunID: "r3", Fence: isoFence}); err != nil || !iso {
			t.Fatalf("isolated routine = (%v, %v), want (true, nil)", iso, err)
		}
	})

	t.Run("queued network turn is refused on manual SendNow", func(t *testing.T) {
		f := newRuntimeFixture(t)
		native := &atomic.Int32{}
		f.provider.wrap = func(s *runtimeSession) ProviderSession {
			return &steerSession{runtimeSession: s, native: native, outcome: SteerJoined}
		}
		if _, err := f.submit(t, "first", "first"); err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)

		netSub := Submission{
			Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "net-1", ContentHash: strings.Repeat("e", 64)},
			Message: pa.SendMessage{Fence: f.fence(), Text: "remote bot request"},
			Feature: pa.FeatureState{Enabled: true},
			Source:  f.source,
			Notice:  true,
			Network: &pa.NetworkWork{},
		}
		netRec, err := f.r.Submit(t.Context(), netSub)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.r.SendNow(t.Context(), SendNowRequest{
			Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "now-net", ContentHash: strings.Repeat("f", 64)},
			Fence:   f.fence(),
			TurnID:  netRec.ResourceID,
		})
		if code, field := failureField(err); code != pa.ScopeDenied || field != "send_now_scope" {
			t.Fatalf("manual SendNow on queued network turn = code:%s field:%q err:%v, want scope_denied/send_now_scope", code, field, err)
		}
		if turn := f.turn(t, netRec.ResourceID); native.Load() != 0 || turn.State != pa.TurnQueued {
			t.Fatalf("queued network turn = %+v native=%d, want queued/0", turn, native.Load())
		}
		if _, err := f.r.Stop(t.Context(), StopRequest{
			Command: pa.Command{Key: f.key, Operation: pa.StopOperation, IdempotencyKey: "unqueue-net", ContentHash: strings.Repeat("9", 64)},
			Fence:   f.fence(),
			TurnID:  netRec.ResourceID,
		}); err != nil {
			t.Fatal(err)
		}
		f.provider.session().reply <- PromptResult{FinalText: "first done"}
	})

	t.Run("secret handoff reply stays standalone on auto-steer and manual SendNow", func(t *testing.T) {
		f, restarted, native, _ := startManualResume(t, pa.ReplyInputSteer)
		sub := personFollowUp(f, "secret-handoff-offer-1", "Secret delivered for claim")
		sub.Decision = &pa.PermissionOffer{
			ID:            "secret-offer-1",
			Fence:         f.fence(),
			State:         pa.PermissionResolved,
			Kind:          pa.SecretHandoffOfferKind,
			SecretHandoff: &pa.SecretHandoffRequest{Label: "API Key", Reason: "Deploy", Status: pa.SecretHandoffStatusReceived},
		}
		secRec, err := restarted.Submit(t.Context(), sub)
		if err != nil {
			t.Fatal(err)
		}
		if turn := f.turn(t, secRec.ResourceID); native.Load() != 0 || turn.State != pa.TurnQueued || turn.JoinedTurnID != "" {
			t.Fatalf("secret handoff auto-steered unexpectedly: %+v native=%d", turn, native.Load())
		}
		nowRec, err := restarted.SendNow(t.Context(), SendNowRequest{
			Command: pa.Command{Key: f.key, Operation: pa.SendNowOperation, IdempotencyKey: "now-secret", ContentHash: strings.Repeat("a", 64)},
			Fence:   f.fence(),
			TurnID:  secRec.ResourceID,
		})
		if err != nil || nowRec.State != pa.EffectAccepted {
			t.Fatalf("manual SendNow on secret handoff = %+v %v", nowRec, err)
		}
		if turn := f.turn(t, secRec.ResourceID); native.Load() != 0 || turn.State != pa.TurnQueued || turn.SteerFallback != pa.SteerFallbackScope {
			t.Fatalf("secret handoff after manual SendNow = %+v native=%d, want queued/scope", turn, native.Load())
		}
		f.provider.session().reply <- PromptResult{FinalText: "manual done"}
		receivePrompt(t, f.provider)
		f.provider.session().reply <- PromptResult{FinalText: "secret claimed"}
	})
}
