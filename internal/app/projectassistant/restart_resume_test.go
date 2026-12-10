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

func TestRestartResumesTheOriginalLeadCall(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "native session"
		if missing {
			name = "missing native session"
		}
		t.Run(name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.store.bot.Lead = true
			receipt, err := f.r.Submit(t.Context(), Submission{
				Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: pa.LeadCallKeyPrefix + "a0000000-0000-4000-8000-000000000001", ContentHash: strings.Repeat("a", 64)},
				Message: pa.SendMessage{Fence: f.fence(), Text: pa.LeadCallGreeting},
				Feature: pa.FeatureState{Enabled: true}, Source: f.source,
				Notice: true, LeadCall: true, AuthorityCheck: func(context.Context) error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			first := receivePrompt(t, f.provider)
			r := restartEngine(t, f.r, f.key, func() { f.provider.refuseResume = missing })
			continued := receivePrompt(t, f.provider)
			opened := f.provider.session().q
			if continued.Turn.ID != receipt.ResourceID || continued.Turn.MessageID != first.Turn.MessageID || !pa.IsLeadCallTurn(continued.Turn) ||
				opened.Resume == missing || !opened.RestartReadOnly || !strings.Contains(continued.Text, "Do not repeat") {
				t.Fatalf("continuation: turn=%+v resume=%v restricted=%v text=%q", continued.Turn, opened.Resume, opened.RestartReadOnly, continued.Text)
			}
			f.provider.mu.Lock()
			requested := f.provider.opens[1]
			f.provider.mu.Unlock()
			if !requested.Resume || requested.Binding.NativeSessionID != "native-session" {
				t.Fatalf("resume requested for %q (resume=%v)", requested.Binding.NativeSessionID, requested.Resume)
			}
			_ = restartEngine(t, r, f.key, nil)
			awaitTurn(t, f, receipt.ResourceID, pa.TurnUnknown)
			if last := f.turn(t, receipt.ResourceID); last.Failure == nil || last.Failure.Field != RestartField || last.Failure.Code != pa.ExecutionEffectUnknown {
				t.Fatalf("exhausted interruption: %+v", last)
			}
			want := 2
			if missing {
				want++ // a rejected load followed by one fresh Open
			}
			if got := f.provider.count(); got != want {
				t.Fatalf("provider opened %d times, want %d", got, want)
			}
		})
	}
}

func TestRestartRequeuesATurnWithNoSavedNativeSession(t *testing.T) {
	f := newRuntimeFixture(t)
	opening := make(chan OpenRequest, 1)
	f.r.o.Provider = interruptedOpen{Provider: f.provider, opening: opening}
	rec, err := f.submit(t, "Inspect the fixture", "no-session")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case q := <-opening:
		if q.Binding.NativeSessionID != "" {
			t.Fatal("initial Open unexpectedly had a native ID")
		}
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not enter Open")
	}
	r := restartEngine(t, f.r, f.key, func() { f.r.o.Provider = f.provider })
	q := receivePrompt(t, f.provider)
	if q.Turn.ID != rec.ResourceID || q.Turn.RestartAttempts != 1 || f.provider.session().q.Resume || !f.provider.session().q.RestartReadOnly {
		t.Fatalf("the original turn did not start a restricted fresh session: %+v", q.Turn)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Verified"}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	_ = restartEngine(t, r, f.key, nil)
	if f.provider.count() != 1 {
		t.Fatal("a delivered turn reopened")
	}
}

func TestRestartSurvivesARejectedRecoveryCommit(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "Inspect the fixture", "retry-recovery-commit")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	offer := pa.PermissionOffer{ID: "old-permission", Fence: q.Turn.Fence, TurnID: q.Turn.ID, NativeRequestID: "old-request",
		Options: []pa.PermissionOption{{ID: "reject", Kind: pa.RejectOnce}}}
	if err = f.provider.session().sink(t.Context(), ProtocolEvent{ID: "permission-event", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	if err = f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	o := f.r.o
	reject := true
	o.Repository = &steerFaultStore{runtimeStore: f.store, commit: func(ctx context.Context, m Mutation) (pa.Receipt, error) {
		if reject && m.Turn != nil && pa.RestartRecoveryQueued(*m.Turn) {
			return pa.Receipt{}, errInjectedWrite
		}
		return f.store.Commit(ctx, m)
	}}
	r, err := NewRuntime(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	if err = r.Recover(t.Context(), f.key); !errors.Is(err, errInjectedWrite) {
		t.Fatalf("recovery error = %v", err)
	}
	if held := f.turn(t, rec.ResourceID); held.State != pa.TurnWaitingPermission || held.RestartAttempts != 0 || f.provider.count() != 1 {
		t.Fatalf("the failed commit changed the turn or opened the provider: %+v", held)
	}
	reject = false
	if err = r.Recover(t.Context(), f.key); err != nil {
		t.Fatal(err)
	}
	if resumed := receivePrompt(t, f.provider); resumed.Turn.ID != rec.ResourceID || resumed.Turn.RestartAttempts != 1 {
		t.Fatalf("retry did not recover the existing turn: %+v", resumed.Turn)
	}
	stored, err := f.store.Permission(t.Context(), f.key, offer.ID)
	if err != nil || stored.State != pa.PermissionUnknown {
		t.Fatalf("the old permission remained live: %+v, %v", stored, err)
	}
}

func TestRestartKeepsAnExplicitStop(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "Inspect the fixture", "stop-before-restart")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	if _, err = f.r.Stop(t.Context(), StopRequest{Command: pa.Command{Key: f.key, Operation: pa.StopOperation,
		IdempotencyKey: "stop-turn", ContentHash: strings.Repeat("a", 64)}, Fence: q.Turn.Fence, TurnID: q.Turn.ID}); err != nil {
		t.Fatal(err)
	}
	r := restartEngine(t, f.r, f.key, nil)
	eventually(t, func() bool { return r.Usage().ActiveActors == 0 })
	if got := f.turn(t, rec.ResourceID); got.State != pa.TurnUnknown || got.RestartAttempts != 0 || f.provider.count() != 1 {
		t.Fatalf("restart revived the stopped turn: %+v", got)
	}
}

type interruptedOpen struct {
	Provider
	opening chan<- OpenRequest
}

func (p interruptedOpen) Open(ctx context.Context, q OpenRequest, _ func(context.Context, ProtocolEvent) error) (ProviderSession, error) {
	p.opening <- q
	<-ctx.Done()
	return nil, &OpenNotStarted{Cause: ctx.Err()}
}

func restartEngine(t *testing.T, old *Engine, key pa.BotKey, beforeStart func()) *Engine {
	t.Helper()
	if err := old.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	if beforeStart != nil {
		beforeStart()
	}
	r, err := NewRuntime(old.o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	if err = r.Recover(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	return r
}

// An older daemon could leave a terminal restart marker before the new
// daemon opens the same database. Keep exercising that read path too.
func closeWithLegacyRestart(t *testing.T, f *runtimeFixture, id, field string) {
	t.Helper()
	ctx := t.Context()
	x, err := f.store.Export(ctx, f.key)
	if err != nil {
		t.Fatal(err)
	}
	if err = quiesceTurn(ctx, f.store, f.r.o.Clock, f.r.o.ID, f.key, x, f.turn(t, id), field); err != nil {
		t.Fatal(err)
	}
	if err = f.r.CloseForRestart(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestManualRestartContinuationReusesNativeChatAndReceipt(t *testing.T) {
	f := newRuntimeFixture(t)
	original, err := f.submit(t, "Finish the original work", "original-work")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	next, err := f.submit(t, "Next work", "next-work")
	if err != nil {
		t.Fatal(err)
	}
	closeWithLegacyRestart(t, f, original.ResourceID, RestartConfirmedField)
	r, err := NewRuntime(f.r.o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })

	before, err := f.store.PendingTurns(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	command := runtimeCommand(f.key, pa.SendOperation, pa.RestartContinuationPrefix+original.ResourceID, original.ResourceID)
	request := Submission{Command: command, Message: pa.SendMessage{Fence: f.fence(), Text: resumePrompt},
		Feature: pa.FeatureState{Enabled: true}, Source: f.source, Notice: true, RestartSource: original.ResourceID,
		AuthorityCheck: func(context.Context) error { return nil }}
	first, err := r.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Submit(t.Context(), request)
	if err != nil || second != first {
		t.Fatalf("replay = %+v, %v; want %+v", second, err, first)
	}
	continued := receivePrompt(t, f.provider)
	open := f.provider.session().q
	if continued.Turn.ID != first.ResourceID || continued.Turn.Origin != pa.HostNoticeOrigin ||
		pa.RestartSourceTurn(continued.Turn) != original.ResourceID || !open.Resume ||
		open.Binding.NativeSessionID != "native-session" || open.RestartReadOnly || continued.Text != resumePrompt {
		t.Fatalf("wrong continuation (turn=%+v, open=%+v)", continued.Turn, open)
	}
	if released, err := r.restart.releaseDeclinedRestart(t.Context(), f.key, before); released || err != nil {
		t.Fatalf("a stale declined decision attempted to release an active continuation: %v, %v", released, err)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Finished the original work"}
	waiting := receivePrompt(t, f.provider)
	if waiting.Turn.ID != next.ResourceID || waiting.Text != "Next work" {
		t.Fatalf("unexpected queued input: %+v", waiting)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Finished the next work"}
	awaitTurn(t, f, next.ResourceID, pa.TurnSucceeded)
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)
	eventually(t, func() bool {
		old := f.turn(t, original.ResourceID)
		return old.State == pa.TurnFailed && old.Failure.Field == pa.RestartResumedField
	})
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	var users int
	for _, message := range f.store.messages {
		if message.Kind == pa.UserMessage {
			users++
		}
	}
	if users != 2 || f.provider.count() != 3 {
		t.Fatalf("got %d user messages and %d prompts", users, f.provider.count())
	}
}

func TestRestartContinuationDeniesNativePermissionAndSucceeds(t *testing.T) {
	f := newRuntimeFixture(t)
	f.store.mu.Lock()
	f.store.bot.PermissionPolicy = pa.Approve
	f.store.mu.Unlock()
	rec, err := f.submit(t, "Inspect durable state and report", "restart-permission-deny")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	_ = restartEngine(t, f.r, f.key, nil)
	continued := receivePrompt(t, f.provider)
	if continued.Turn.ID != rec.ResourceID || continued.Turn.RestartAttempts != 1 {
		t.Fatalf("unexpected continuation turn: %+v", continued.Turn)
	}
	s := f.provider.session()
	// Normal read/tool trace during inspection.
	if err := s.sink(t.Context(), ProtocolEvent{
		ID: "trace-1", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID,
		Trace: &pa.Trace{ID: "tool-1", TurnID: continued.Turn.ID, Category: "tool_call", Text: "Read status", Complete: true},
	}); err != nil {
		t.Fatalf("tool trace failed: %v", err)
	}
	// A native permission request (such as Bash or ExitPlanMode in plan mode)
	// must be denied in place without aborting the continuation, even for an
	// Approve Bot.
	offer := pa.PermissionOffer{
		ID: "perm-1", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID, NativeRequestID: "req-1",
		ExpiresAt: time.Now().Add(time.Minute),
		Options: []pa.PermissionOption{
			{ID: "allow-once", Kind: pa.AllowOnce, Allow: true},
			{ID: "allow-always", Kind: pa.AllowAlways, Allow: true},
			{ID: "reject-once", Kind: pa.RejectOnce},
		},
	}
	if err := s.sink(t.Context(), ProtocolEvent{ID: "perm-event-1", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID, Permission: &offer}); err != nil {
		t.Fatalf("permission during restart continuation failed: %v", err)
	}
	select {
	case opt := <-s.answered:
		if opt != "reject-once" {
			t.Fatalf("restart continuation answered %q, want reject-once", opt)
		}
	case <-time.After(time.Second):
		t.Fatal("restart continuation did not answer the native permission request")
	}
	// A second permission request after ToolActivity is already true is also
	// denied cleanly.
	offer2 := offer
	offer2.ID, offer2.NativeRequestID = "perm-2", "req-2"
	if err := s.sink(t.Context(), ProtocolEvent{ID: "perm-event-2", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID, Permission: &offer2}); err != nil {
		t.Fatalf("second permission during restart continuation failed: %v", err)
	}
	select {
	case opt := <-s.answered:
		if opt != "reject-once" {
			t.Fatalf("second restart continuation answer = %q, want reject-once", opt)
		}
	case <-time.After(time.Second):
		t.Fatal("restart continuation did not answer the second native permission request")
	}
	// A permission offer with no reject option is still refused as read-only
	// and never approved.
	allowOnly := offer
	allowOnly.ID, allowOnly.NativeRequestID = "perm-allow-only", "req-allow-only"
	allowOnly.Options = []pa.PermissionOption{{ID: "allow-once", Kind: pa.AllowOnce, Allow: true}}
	if err := s.sink(t.Context(), ProtocolEvent{ID: "perm-event-allow-only", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID, Permission: &allowOnly}); pa.Code(err) != pa.ReadOnly {
		t.Fatalf("allow-only permission error = %v, want pa_read_only", err)
	}
	// Explicit send_message publication remains refused so recovery cannot
	// duplicate external publications.
	if err := s.sink(t.Context(), ProtocolEvent{ID: "msg-repeat", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID, Message: "Duplicate note"}); pa.Code(err) != pa.ReadOnly {
		t.Fatalf("explicit message during restart continuation error = %v, want pa_read_only", err)
	}
	// The continuation still finishes cleanly with its final reply.
	s.reply <- PromptResult{FinalText: "Verified without repeating."}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	done := f.turn(t, rec.ResourceID)
	if len(done.Attempts) == 0 {
		t.Fatal("missing attempt ledger on restart continuation")
	}
	last := done.Attempts[len(done.Attempts)-1]
	if !last.Restart || last.Stage != pa.AttemptClosed || !last.AnswerObserved || !last.CleanupConfirmed || !last.NativeActivity || !last.ToolActivity {
		t.Fatalf("unexpected final attempt: %+v", last)
	}
	x, err := f.store.Export(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Permissions) != 0 {
		t.Fatalf("restart continuation left permission offers behind: %+v", x.Permissions)
	}
	replies := 0
	for _, m := range x.Messages {
		if m.TurnID == rec.ResourceID && m.Kind == pa.AssistantMessage {
			replies++
			if m.Text != "Verified without repeating." {
				t.Fatalf("unexpected reply text: %q", m.Text)
			}
		}
	}
	if replies != 1 {
		t.Fatalf("assistant replies = %d, want 1", replies)
	}
}

func TestRestartContinuationSurvivesAggregateConflictOnAnswer(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "Inspect durable state", "restart-answer-conflict")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	if err := f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	var conflicted atomic.Bool
	o := f.r.o
	o.Repository = &steerFaultStore{runtimeStore: f.store, commit: func(ctx context.Context, m Mutation) (pa.Receipt, error) {
		if m.Turn != nil && len(m.Turn.Attempts) > 0 && m.Turn.Attempts[len(m.Turn.Attempts)-1].Stage == pa.AttemptAnswered && conflicted.CompareAndSwap(false, true) {
			return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "bot")
		}
		return f.store.Commit(ctx, m)
	}}
	r, err := NewRuntime(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	if err := r.Recover(t.Context(), f.key); err != nil {
		t.Fatal(err)
	}
	continued := receivePrompt(t, f.provider)
	if continued.Turn.ID != rec.ResourceID || continued.Turn.RestartAttempts != 1 {
		t.Fatalf("unexpected continuation: %+v", continued.Turn)
	}
	s := f.provider.session()
	if err := s.sink(t.Context(), ProtocolEvent{
		ID: "trace-1", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID,
		Trace: &pa.Trace{ID: "tool-1", TurnID: continued.Turn.ID, Category: "tool_call", Text: "work_status", Complete: true},
	}); err != nil {
		t.Fatal(err)
	}
	s.reply <- PromptResult{FinalText: "Verified after version conflict."}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	if !conflicted.Load() {
		t.Fatal("injected aggregate conflict was never exercised")
	}
	done := f.turn(t, rec.ResourceID)
	last := done.Attempts[len(done.Attempts)-1]
	if !last.Restart || last.Stage != pa.AttemptClosed || !last.AnswerObserved || !last.CleanupConfirmed {
		t.Fatalf("unexpected final attempt after conflict retry: %+v", last)
	}
}

func TestRestartContinuationSurvivesMidContinuationDecisionAnswer(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "Continue task after restart", "restart-decision-mid")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	r := restartEngine(t, f.r, f.key, nil)
	continued := receivePrompt(t, f.provider)
	if continued.Turn.ID != rec.ResourceID || continued.Turn.RestartAttempts != 1 {
		t.Fatalf("unexpected continuation: %+v", continued.Turn)
	}
	s := f.provider.session()
	if err := s.sink(t.Context(), ProtocolEvent{
		ID: "trace-1", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID,
		Trace: &pa.Trace{ID: "tool-1", TurnID: continued.Turn.ID, Category: "tool_call", Text: "Read", Complete: true},
	}); err != nil {
		t.Fatal(err)
	}
	// Seed and answer a decision card while the continuation is running.
	offer := pa.PermissionOffer{
		ID: "decision-mid", NativeRequestID: "decision-mid", Kind: pa.DecisionOfferKind,
		Fence: continued.Turn.Fence, State: pa.PermissionPending, ExpiresAt: time.Now().Add(time.Hour),
		Decision: &pa.DecisionRequest{Question: "Proceed with option A?"},
		Options:  []pa.PermissionOption{{ID: "decision-1", Label: "Option A", Kind: pa.AllowOnce}},
	}
	f.store.mu.Lock()
	f.store.permissions[offer.ID] = offer
	f.store.mu.Unlock()
	resolved := offer
	resolved.State, resolved.SelectedOptionID = pa.PermissionResolved, "decision-1"
	d := *offer.Decision
	d.AnswerText = "Option A"
	resolved.Decision = &d
	decisionRec, err := r.Submit(t.Context(), Submission{
		Command:  pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "decision-" + offer.ID, ContentHash: strings.Repeat("b", 64)},
		Message:  pa.SendMessage{Fence: continued.Turn.Fence, Text: pa.DecisionPrompt(offer, "Option A")},
		Decision: &resolved, Feature: pa.FeatureState{Enabled: true}, Source: f.source,
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("decision submit mid-continuation failed: %v", err)
	}
	// The continuation still finishes cleanly, then the decision answer runs next.
	s.reply <- PromptResult{FinalText: "Continuation verified."}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	done := f.turn(t, rec.ResourceID)
	last := done.Attempts[len(done.Attempts)-1]
	if !last.Restart || last.Stage != pa.AttemptClosed || !last.AnswerObserved || !last.CleanupConfirmed {
		t.Fatalf("unexpected continuation attempt: %+v", last)
	}
	next := receivePrompt(t, f.provider)
	if next.Turn.ID != decisionRec.ResourceID {
		t.Fatalf("next turn = %s, want decision answer %s", next.Turn.ID, decisionRec.ResourceID)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Decision handled."}
	awaitTurn(t, f, decisionRec.ResourceID, pa.TurnSucceeded)
}

func TestRestartContinuationSecondInterruptionRequiresManualResume(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "Long running inspection", "restart-second-interruption")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	r := restartEngine(t, f.r, f.key, nil)
	continued := receivePrompt(t, f.provider)
	if continued.Turn.ID != rec.ResourceID || continued.Turn.RestartAttempts != 1 {
		t.Fatalf("unexpected continuation: %+v", continued.Turn)
	}
	if err := f.provider.session().sink(t.Context(), ProtocolEvent{
		ID: "trace-1", Fence: continued.Turn.Fence, TurnID: continued.Turn.ID,
		Trace: &pa.Trace{ID: "tool-1", TurnID: continued.Turn.ID, Category: "tool_call", Text: "Read", Complete: true},
	}); err != nil {
		t.Fatal(err)
	}
	r = restartEngine(t, r, f.key, nil)
	awaitTurn(t, f, rec.ResourceID, pa.TurnUnknown)
	got := f.turn(t, rec.ResourceID)
	if got.Failure == nil || got.Failure.Code != pa.ExecutionEffectUnknown || got.Failure.Field != RestartField {
		t.Fatalf("second interruption failure = %+v, want execution_effect_unknown:restart", got.Failure)
	}
	last := got.Attempts[len(got.Attempts)-1]
	if !last.Restart || last.Stage != pa.AttemptHeld || last.AnswerObserved || !last.CleanupConfirmed {
		t.Fatalf("unexpected second interruption attempt: %+v", last)
	}
	if f.provider.count() != 2 {
		t.Fatalf("the daemon attempted another automatic continuation")
	}
	command := runtimeCommand(f.key, pa.SendOperation, pa.RestartContinuationPrefix+got.ID, got.ID)
	receipt, err := r.Submit(t.Context(), Submission{Command: command,
		Message: pa.SendMessage{Fence: f.fence(), Text: resumePrompt}, Feature: pa.FeatureState{Enabled: true},
		Source: f.source, Notice: true, RestartSource: got.ID, AuthorityCheck: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	manual := receivePrompt(t, f.provider)
	if manual.Turn.ID != receipt.ResourceID || pa.RestartSourceTurn(manual.Turn) != got.ID || !f.provider.session().q.Resume || !manual.Turn.ManualResume {
		t.Fatalf("the button did not resume the interrupted native conversation: %+v", manual.Turn)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Finished the work"}
	awaitTurn(t, f, manual.Turn.ID, pa.TurnSucceeded)
	awaitTurn(t, f, got.ID, pa.TurnFailed)
	settled := f.turn(t, got.ID)
	if settled.Failure.Field != pa.RestartResumedField || settled.Failure.Code != pa.ExecutionEffectUnknown {
		t.Fatalf("original execution outcome changed: %+v", settled.Failure)
	}
}

func TestRuntimeResumeContinuationRefusesMutatingEventsAndPermissions(t *testing.T) {
	f := newRuntimeFixture(t)
	// Approve policy must still never auto-approve permissions during a
	// runtime-resume-* host-notice continuation.
	f.store.mu.Lock()
	f.store.bot.PermissionPolicy = pa.Approve
	f.store.mu.Unlock()

	rec, err := f.submit(t, "Inspect before restart", "runtime-resume-readonly-orig")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	closeWithLegacyRestart(t, f, rec.ResourceID, RestartConfirmedField)

	restarted, err := NewRuntime(f.r.o)
	if err != nil {
		t.Fatal(err)
	}
	if err = restarted.ResumeInterrupted(t.Context(), f.key); err != nil {
		t.Fatal(err)
	}
	resumed := receivePrompt(t, f.provider)
	if resumed.Turn.Origin != pa.HostNoticeOrigin || resumed.Turn.RestartAttempts != 0 || pa.RestartSourceTurn(resumed.Turn) != rec.ResourceID {
		t.Fatalf("expected runtime-resume-* host-notice turn with RestartAttempts==0, got %+v", resumed.Turn)
	}
	if !pa.RestartReadOnlyTurn(resumed.Turn) {
		t.Fatalf("expected RestartReadOnlyTurn to be true for %+v", resumed.Turn)
	}
	s := f.provider.session()
	if !s.q.RestartReadOnly {
		t.Fatal("runtime-resume-* continuation did not open with RestartReadOnly")
	}

	// Publish / incomingOnce must refuse send_message (Message != "") as ReadOnly.
	err = restarted.Publish(t.Context(), ProtocolEvent{
		ID: "explicit-msg-1", Fence: resumed.Turn.Fence, TurnID: resumed.Turn.ID, Message: "mutating chat message",
	})
	if pa.Code(err) != pa.ReadOnly {
		t.Fatalf("Publish(Message) during runtime-resume-* = %v, want pa.ReadOnly", err)
	}

	// Provider sink must refuse Output-only mutating events as ReadOnly too.
	err = s.sink(t.Context(), ProtocolEvent{
		ID: "explicit-out-1", Fence: resumed.Turn.Fence, TurnID: resumed.Turn.ID,
		Output: &pa.Output{ID: "out-1", Name: "out.txt", Bytes: 12, SHA256: strings.Repeat("a", 64)},
	})
	if pa.Code(err) != pa.ReadOnly {
		t.Fatalf("sink(Output) during runtime-resume-* = %v, want pa.ReadOnly", err)
	}

	// Native permission offers must be rejected rather than persisted or auto-approved.
	offer := pa.PermissionOffer{
		ID: "perm-resume-1", Fence: resumed.Turn.Fence, TurnID: resumed.Turn.ID,
		NativeRequestID: "native-perm-resume-1", ExpiresAt: time.Now().Add(time.Minute),
		Options: []pa.PermissionOption{
			{ID: "allow-once", Kind: pa.AllowOnce, Allow: true},
			{ID: "reject-once", Kind: pa.RejectOnce},
		},
	}
	if err := s.sink(t.Context(), ProtocolEvent{
		ID: "perm-event-1", Fence: resumed.Turn.Fence, TurnID: resumed.Turn.ID, Permission: &offer,
	}); err != nil {
		t.Fatalf("sink(Permission) during runtime-resume-* failed: %v", err)
	}
	select {
	case option := <-s.answered:
		if option != "reject-once" {
			t.Fatalf("permission answered with %q, want reject-once", option)
		}
	default:
		t.Fatal("permission offer during runtime-resume-* was not rejected")
	}
	if got := f.turn(t, resumed.Turn.ID); got.State != pa.TurnRunning {
		t.Fatalf("turn state after rejected permission = %s, want running", got.State)
	}

	// Read-only trace events are still accepted.
	if err := s.sink(t.Context(), ProtocolEvent{
		ID: "trace-resume-1", Fence: resumed.Turn.Fence, TurnID: resumed.Turn.ID,
		Trace: &pa.Trace{ID: "tool-read", TurnID: resumed.Turn.ID, Category: "tool_call", Text: "Read", Complete: true},
	}); err != nil {
		t.Fatalf("sink(Trace) during runtime-resume-* failed: %v", err)
	}

	// Finish cleanly and verify no explicit chat message was written.
	s.reply <- PromptResult{FinalText: "Inspection complete."}
	awaitTurn(t, f, resumed.Turn.ID, pa.TurnSucceeded)
	exp, err := f.store.Export(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range exp.Messages {
		if m.Text == "mutating chat message" {
			t.Fatal("mutating send_message was persisted during runtime-resume-* continuation")
		}
	}
}
