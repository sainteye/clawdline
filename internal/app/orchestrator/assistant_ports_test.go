package orchestrator

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func testBridge(b *Broker) *AssistantBridgeFuncs {
	if f, ok := b.Bots.AssistantBridge.(*AssistantBridgeFuncs); ok && f != nil {
		return f
	}
	f := &AssistantBridgeFuncs{}
	if b.Bots.AssistantBridge != nil {
		base := b.Bots.AssistantBridge
		f.OnWorkChanged = base.WorkChanged
		f.OnWorkCompleted = base.WorkCompleted
		f.OnWorkCloseBlocked = base.WorkCloseBlocked
		f.OnWorkReminded = base.WorkReminded
		f.OnRootChanged = base.RootChanged
		f.OnRootDelivered = base.RootDelivered
		f.OnRootReminded = base.RootReminded
		f.OnRootClosed = base.RootClosed
		f.OnLegacyRootOpener = base.LegacyRootOpener
		f.OnIsPeerOriginTurn = base.IsPeerOriginTurn
	}
	b.Bots.AssistantBridge = f
	return f
}

func testBotHost(b *Broker) *BotLifecycleHostFuncs {
	if f, ok := b.Bots.BotHost.(*BotLifecycleHostFuncs); ok && f != nil {
		return f
	}
	f := &BotLifecycleHostFuncs{}
	if b.Bots.BotHost != nil {
		base := b.Bots.BotHost
		f.OnBotAgent = base.BotAgent
		f.OnCloseBotRoot = base.CloseBotRoot
		f.OnCancelBotRoot = base.CancelBotRoot
		f.OnCloseBotChild = base.CloseBotChild
	}
	b.Bots.BotHost = f
	return f
}

type customTypedNilBridge struct{}

func (*customTypedNilBridge) WorkChanged(context.Context, AssistantWorkSnapshot) error   { return nil }
func (*customTypedNilBridge) WorkCompleted(context.Context, AssistantWorkSnapshot) error { return nil }
func (*customTypedNilBridge) WorkCloseBlocked(context.Context, WorkCloseBlocked) error   { return nil }
func (*customTypedNilBridge) WorkReminded(context.Context, WorkerReminder, AssistantOwner) error {
	return nil
}
func (*customTypedNilBridge) RootChanged(context.Context, string) error                  { return nil }
func (*customTypedNilBridge) RootDelivered(context.Context, AssistantRootDelivery) error { return nil }
func (*customTypedNilBridge) RootReminded(context.Context, RootReminder, RootBotOwner) error {
	return nil
}
func (*customTypedNilBridge) RootClosed(context.Context, AssistantRootClosure) error { return nil }
func (*customTypedNilBridge) LegacyRootOpener(context.Context, RootBotOwner) (pa.Turn, error) {
	return pa.Turn{}, nil
}
func (*customTypedNilBridge) IsPeerOriginTurn(context.Context, pa.BotKey, string) bool { return true }

type customTypedNilBotHost struct{}

func (*customTypedNilBotHost) BotAgent(context.Context, string) (BotCaller, bool) {
	return BotCaller{}, true
}
func (*customTypedNilBotHost) CloseBotRoot(context.Context, RootAssignment) error { return nil }
func (*customTypedNilBotHost) CancelBotRoot(context.Context, RootAssignment, string) error {
	return nil
}
func (*customTypedNilBotHost) CloseBotChild(context.Context, Record) error { return nil }

func TestBrokerAssistantPortsFailClosedWhenUnwiredOrTypedNil(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		broker *Broker
	}{
		{name: "nil broker", broker: nil},
		{name: "nil ports", broker: New(Config{})},
		{name: "empty funcs structs", broker: New(Config{
			Bots: &BotService{AssistantBridge: AssistantBridgeFuncs{}, BotHost: BotLifecycleHostFuncs{}},
		})},
		{name: "typed nil funcs pointers", broker: New(Config{
			Bots: &BotService{AssistantBridge: (*AssistantBridgeFuncs)(nil), BotHost: (*BotLifecycleHostFuncs)(nil)},
		})},
		{name: "arbitrary typed nil port pointers", broker: New(Config{
			Bots: &BotService{AssistantBridge: (*customTypedNilBridge)(nil), BotHost: (*customTypedNilBotHost)(nil)},
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.broker
			if b.workChangedSink() != nil || b.workCompletedSink() != nil ||
				b.workCloseBlockedSink() != nil || b.workRemindedSink() != nil ||
				b.RootChangedSink() != nil || b.RootDeliveredSink() != nil ||
				b.rootRemindedSink() != nil || b.RootClosedSink() != nil ||
				b.legacyRootOpenerFn() != nil {
				t.Fatal("unwired AssistantBridge exposed a non-nil sink")
			}
			if b.isPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "turn-1") {
				t.Fatal("unwired AssistantBridge reported peer origin = true")
			}
			if b.botAgentFn() != nil || b.closeBotRootFn() != nil || b.CancelBotRootFn() != nil || b.closeBotChildFn() != nil {
				t.Fatal("unwired BotHost exposed a non-nil lifecycle callback")
			}
		})
	}
}

type overridingBridgeWrapper struct {
	AssistantBridgeFuncs
	completedCalls int
}

func (w *overridingBridgeWrapper) WorkCompleted(context.Context, AssistantWorkSnapshot) error {
	w.completedCalls++
	return nil
}

type overridingBotHostWrapper struct {
	BotLifecycleHostFuncs
	cancelCalls int
}

func (w *overridingBotHostWrapper) CancelBotRoot(context.Context, RootAssignment, string) error {
	w.cancelCalls++
	return nil
}

func TestEmbeddedFuncsWrapperOverridesAreDispatched(t *testing.T) {
	ctx := context.Background()
	bw := &overridingBridgeWrapper{}
	hw := &overridingBotHostWrapper{}
	b := New(Config{
		Bots: &BotService{AssistantBridge: bw, BotHost: hw},
	})

	sink := b.workCompletedSink()
	if sink == nil {
		t.Fatal("overridingBridgeWrapper returned nil workCompletedSink")
	}
	if err := sink(ctx, AssistantWorkSnapshot{}); err != nil {
		t.Fatalf("overriding WorkCompleted failed: %v", err)
	}
	if bw.completedCalls != 1 {
		t.Fatalf("overriding WorkCompleted calls = %d, want 1", bw.completedCalls)
	}

	cancelFn := b.CancelBotRootFn()
	if cancelFn == nil {
		t.Fatal("overridingBotHostWrapper returned nil cancelBotRootFn")
	}
	if err := cancelFn(ctx, RootAssignment{}, "stop"); err != nil {
		t.Fatalf("overriding CancelBotRoot failed: %v", err)
	}
	if hw.cancelCalls != 1 {
		t.Fatalf("overriding CancelBotRoot calls = %d, want 1", hw.cancelCalls)
	}
}

func TestAssistantBridgeFuncsUnsetSlotsReturnExplicitErrors(t *testing.T) {
	ctx := context.Background()
	var empty AssistantBridgeFuncs
	if !errors.Is(empty.WorkChanged(ctx, AssistantWorkSnapshot{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkChanged did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.WorkCompleted(ctx, AssistantWorkSnapshot{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkCompleted did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.WorkCloseBlocked(ctx, WorkCloseBlocked{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkCloseBlocked did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.WorkReminded(ctx, WorkerReminder{}, AssistantOwner{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkReminded did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootChanged(ctx, "a"), ErrAssistantBridgeUnavailable) {
		t.Fatal("RootChanged did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootDelivered(ctx, AssistantRootDelivery{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("RootDelivered did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootReminded(ctx, RootReminder{}, RootBotOwner{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("RootReminded did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootClosed(ctx, AssistantRootClosure{}), ErrAssistantBridgeUnavailable) {
		t.Fatal("RootClosed did not return ErrAssistantBridgeUnavailable")
	}
	if _, err := empty.LegacyRootOpener(ctx, RootBotOwner{}); !errors.Is(err, errRootOpenerUnknown) {
		t.Fatalf("LegacyRootOpener = %v, want errRootOpenerUnknown", err)
	}
	if empty.IsPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "t") {
		t.Fatal("IsPeerOriginTurn = true, want false")
	}

	var emptyHost BotLifecycleHostFuncs
	if _, ok := emptyHost.BotAgent(ctx, "conv"); ok {
		t.Fatal("BotAgent admitted caller on empty host")
	}
	if !errors.Is(emptyHost.CloseBotRoot(ctx, RootAssignment{}), ErrBotHostUnavailable) {
		t.Fatal("CloseBotRoot did not return ErrBotHostUnavailable")
	}
	if !errors.Is(emptyHost.CancelBotRoot(ctx, RootAssignment{}, "r"), ErrBotHostUnavailable) {
		t.Fatal("CancelBotRoot did not return ErrBotHostUnavailable")
	}
	if !errors.Is(emptyHost.CloseBotChild(ctx, Record{}), ErrBotHostUnavailable) {
		t.Fatal("CloseBotChild did not return ErrBotHostUnavailable")
	}
}

func TestWorkChangedOnlyBridgeFallbackForNonContinuingTask(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Now().UTC()
	id := "b0a10001-0000-4000-8000-000000000099"
	r := Record{
		Protocol:       Protocol,
		ID:             id,
		Assistant:      "claude",
		Title:          "no-review child",
		State:          StateSuccess,
		CreatedAt:      now,
		FinishedAt:     now,
		Claims:         []string{},
		TimeoutMinutes: 60,
		RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &AssistantOwner{
			Fence:                pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}},
			TurnID:               "turn",
			ContinueOnCompletion: false,
		}},
	}
	if err := b.Save(ctx, r, HashSecret("s"), "task.finished"); err != nil {
		t.Fatal(err)
	}
	var changedCalls atomic.Int32
	b.Bots.AssistantBridge = &AssistantBridgeFuncs{
		OnWorkChanged: func(context.Context, AssistantWorkSnapshot) error {
			changedCalls.Add(1)
			return nil
		},
	}
	res := runAssistantWorkCompleted(ctx, b, ledger.Effect{Kind: EffectAssistantWorkCompleted, Subject: id})
	if res.State != ledger.EffectDone || changedCalls.Load() != 1 {
		t.Fatalf("fallback result = %+v, changedCalls = %d; want done, 1", res, changedCalls.Load())
	}
}

type stubKillLauncher struct {
	ports.Launcher
	closed []string
}

func (l *stubKillLauncher) CloseTmuxSession(_ context.Context, pane, _ string) (bool, error) {
	l.closed = append(l.closed, pane)
	return true, nil
}

func TestCancelRootLaunchFallsBackToTmuxLauncherWithoutCancelBotRoot(t *testing.T) {
	launcher := &stubKillLauncher{}
	b := New(Config{
		Host: SessionHost{
			Launcher: launcher,
		},
		Bots: &BotService{BotHost: &BotLifecycleHostFuncs{}},
	})
	b.CloseCancelledRootSession(context.Background(), RootAssignment{ID: "r1"}, openedSession{Backend: "tmux", TerminalID: "%42"})
	if len(launcher.closed) != 1 || launcher.closed[0] != "%42" {
		t.Fatalf("tmux fallback closed = %v, want [%%42]", launcher.closed)
	}
}

func TestAttachAssistantHostIsRaceFreeUnderConcurrentBrokerReads(t *testing.T) {
	b, ctx := newTestBroker(t)
	auth, err := NewAssistantAuthority(AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (AssistantCurrent, error) {
			return AssistantCurrent{}, &pa.Failure{Code: pa.NotFound, Field: "bot"}
		},
		Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	var changed atomic.Int64
	bridge := &AssistantBridgeFuncs{
		OnWorkChanged: func(context.Context, AssistantWorkSnapshot) error {
			changed.Add(1)
			return nil
		},
	}
	ordinary := Record{ID: "ord-1", Assistant: "claude", State: StateBriefed}
	botOwned := Record{
		ID:              "bot-1",
		Assistant:       "claude",
		State:           StateBriefed,
		RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}}, TurnID: "t1"}},
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 50 {
			b.PublishAssistantWork(ctx, ordinary)
			b.PublishAssistantWork(ctx, botOwned)
			_ = b.isPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "t1")
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			b.RecoverEffects(ctx)
			_ = b.CurrentAssistantAuthority()
			_ = b.CurrentAssistantBridge()
		}
	}()
	go func() {
		defer wg.Done()
		if err := b.AttachAssistantHost(auth, bridge, nil); err != nil {
			t.Errorf("AttachAssistantHost failed: %v", err)
		}
		if err := b.AttachAssistantHost(auth, bridge, nil); err != nil {
			t.Errorf("idempotent AttachAssistantHost failed: %v", err)
		}
		if err := b.AttachAssistantHost(auth, &AssistantBridgeFuncs{}, nil); !errors.Is(err, ErrAssistantHostOwned) {
			t.Errorf("foreign AttachAssistantHost = %v, want ErrAssistantHostOwned", err)
		}
	}()
	wg.Wait()

	if b.CurrentAssistantAuthority() != auth || b.CurrentAssistantBridge() != bridge {
		t.Fatal("attached host wiring did not persist")
	}
	// Ordinary tasks must remain completely unaffected by Bot host attachment.
	_ = session.StateIdle
}

func TestAttachAssistantHostDoesNotPanicOnValueBridgeAndResetIsRaceFree(t *testing.T) {
	b, ctx := newTestBroker(t)
	auth, err := NewAssistantAuthority(AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (AssistantCurrent, error) {
			return AssistantCurrent{}, &pa.Failure{Code: pa.NotFound, Field: "bot"}
		},
		Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Value-type AssistantBridgeFuncs contains func fields (uncomparable in Go);
	// repeat attachment must return ErrAssistantHostOwned rather than panicking.
	valBridge := AssistantBridgeFuncs{
		OnWorkChanged: func(context.Context, AssistantWorkSnapshot) error { return nil },
	}
	if err := b.AttachAssistantHost(auth, valBridge, nil); err != nil {
		t.Fatalf("initial AttachAssistantHost(value bridge) failed: %v", err)
	}
	if err := b.AttachAssistantHost(auth, valBridge, nil); !errors.Is(err, ErrAssistantHostOwned) {
		t.Fatalf("repeat AttachAssistantHost(value bridge) = %v, want ErrAssistantHostOwned", err)
	}

	// ResetAssistantHost must not race with lock-free fallback readers and must
	// allow subsequent re-attachment on the same Broker instance.
	b2 := New(Config{
		Bots: &BotService{AssistantAuthority: auth, AssistantBridge: &AssistantBridgeFuncs{}},
	})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			_ = b2.CurrentAssistantAuthority()
			_ = b2.CurrentAssistantBridge()
			_ = b2.isPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "t1")
		}
	}()
	go func() {
		defer wg.Done()
		ptrBridge := &AssistantBridgeFuncs{}
		for range 50 {
			b2.ResetAssistantHost()
			_ = b2.AttachAssistantHost(auth, ptrBridge, nil)
		}
	}()
	wg.Wait()
	b2.ResetAssistantHost()
	if b2.CurrentAssistantAuthority() != nil || b2.CurrentAssistantBridge() != nil {
		t.Fatal("ResetAssistantHost did not clear attached host wiring")
	}
	ptrBridge := &AssistantBridgeFuncs{}
	if err := b2.AttachAssistantHost(auth, ptrBridge, nil); err != nil {
		t.Fatalf("AttachAssistantHost after ResetAssistantHost failed: %v", err)
	}
}
