package projectassistant

import (
	"context"
	"errors"
	"strings"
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
