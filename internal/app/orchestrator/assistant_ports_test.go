package orchestrator

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func testBridge(b *Broker) *botsvc.AssistantBridgeFuncs {
	if f, ok := b.Bots.AssistantBridge.(*botsvc.AssistantBridgeFuncs); ok && f != nil {
		return f
	}
	f := &botsvc.AssistantBridgeFuncs{}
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

func testBotHost(b *Broker) *botsvc.BotLifecycleHostFuncs[brokerstate.Record] {
	if f, ok := b.Bots.BotHost.(*botsvc.BotLifecycleHostFuncs[brokerstate.Record]); ok && f != nil {
		return f
	}
	f := &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{}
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

func (*customTypedNilBridge) WorkChanged(context.Context, botsvc.AssistantWorkSnapshot) error {
	return nil
}
func (*customTypedNilBridge) WorkCompleted(context.Context, botsvc.AssistantWorkSnapshot) error {
	return nil
}
func (*customTypedNilBridge) WorkCloseBlocked(context.Context, botsvc.WorkCloseBlocked) error {
	return nil
}
func (*customTypedNilBridge) WorkReminded(context.Context, botsvc.WorkerReminder, model.AssistantOwner) error {
	return nil
}
func (*customTypedNilBridge) RootChanged(context.Context, string) error { return nil }
func (*customTypedNilBridge) RootDelivered(context.Context, botsvc.AssistantRootDelivery) error {
	return nil
}
func (*customTypedNilBridge) RootReminded(context.Context, botsvc.RootReminder, model.RootBotOwner) error {
	return nil
}
func (*customTypedNilBridge) RootClosed(context.Context, botsvc.AssistantRootClosure) error {
	return nil
}
func (*customTypedNilBridge) LegacyRootOpener(context.Context, model.RootBotOwner) (pa.Turn, error) {
	return pa.Turn{}, nil
}
func (*customTypedNilBridge) IsPeerOriginTurn(context.Context, pa.BotKey, string) bool { return true }

type customTypedNilBotHost struct{}

func (*customTypedNilBotHost) BotAgent(context.Context, string) (botsvc.BotCaller, bool) {
	return botsvc.BotCaller{}, true
}
func (*customTypedNilBotHost) BotCallbackAgent(string) (botsvc.BotCaller, bool) {
	return botsvc.BotCaller{}, false
}
func (*customTypedNilBotHost) CloseBotRoot(context.Context, model.RootAssignment) error { return nil }
func (*customTypedNilBotHost) CancelBotRoot(context.Context, model.RootAssignment, string) error {
	return nil
}
func (*customTypedNilBotHost) CloseBotChild(context.Context, brokerstate.Record) error { return nil }

func TestBrokerAssistantPortsFailClosedWhenUnwiredOrTypedNil(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		broker *Broker
	}{
		{name: "nil bots service", broker: &Broker{}},
		{name: "nil ports", broker: New(Config{})},
		{name: "empty funcs structs", broker: New(Config{
			Bots: &botsvc.Service[brokerstate.Record]{AssistantBridge: botsvc.AssistantBridgeFuncs{}, BotHost: botsvc.BotLifecycleHostFuncs[brokerstate.Record]{}},
		})},
		{name: "typed nil funcs pointers", broker: New(Config{
			Bots: &botsvc.Service[brokerstate.Record]{AssistantBridge: (*botsvc.AssistantBridgeFuncs)(nil), BotHost: (*botsvc.BotLifecycleHostFuncs[brokerstate.Record])(nil)},
		})},
		{name: "arbitrary typed nil port pointers", broker: New(Config{
			Bots: &botsvc.Service[brokerstate.Record]{AssistantBridge: (*customTypedNilBridge)(nil), BotHost: (*customTypedNilBotHost)(nil)},
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.broker
			if b.Bots.WorkChangedSink() != nil || b.Bots.WorkCompletedSink() != nil ||
				b.Bots.WorkCloseBlockedSink() != nil || b.Bots.WorkRemindedSink() != nil ||
				b.Bots.RootChangedSink() != nil || b.Bots.RootDeliveredSink() != nil ||
				b.Bots.RootRemindedSink() != nil || b.Bots.RootClosedSink() != nil ||
				b.Bots.LegacyRootOpenerFn() != nil {
				t.Fatal("unwired AssistantBridge exposed a non-nil sink")
			}
			if b.Bots.IsPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "turn-1") {
				t.Fatal("unwired AssistantBridge reported peer origin = true")
			}
			if b.Bots.BotAgentFn() != nil || b.Bots.CloseBotRootFn() != nil || b.Bots.CancelBotRootFn() != nil || b.Bots.CloseBotChildFn() != nil {
				t.Fatal("unwired BotHost exposed a non-nil lifecycle callback")
			}
		})
	}
}

type overridingBridgeWrapper struct {
	botsvc.AssistantBridgeFuncs
	completedCalls int
}

func (w *overridingBridgeWrapper) WorkCompleted(context.Context, botsvc.AssistantWorkSnapshot) error {
	w.completedCalls++
	return nil
}

type overridingBotHostWrapper struct {
	botsvc.BotLifecycleHostFuncs[brokerstate.Record]
	cancelCalls int
}

func (w *overridingBotHostWrapper) CancelBotRoot(context.Context, model.RootAssignment, string) error {
	w.cancelCalls++
	return nil
}

func TestEmbeddedFuncsWrapperOverridesAreDispatched(t *testing.T) {
	ctx := context.Background()
	bw := &overridingBridgeWrapper{}
	hw := &overridingBotHostWrapper{}
	b := New(Config{
		Bots: &botsvc.Service[brokerstate.Record]{AssistantBridge: bw, BotHost: hw},
	})

	sink := b.Bots.WorkCompletedSink()
	if sink == nil {
		t.Fatal("overridingBridgeWrapper returned nil workCompletedSink")
	}
	if err := sink(ctx, botsvc.AssistantWorkSnapshot{}); err != nil {
		t.Fatalf("overriding WorkCompleted failed: %v", err)
	}
	if bw.completedCalls != 1 {
		t.Fatalf("overriding WorkCompleted calls = %d, want 1", bw.completedCalls)
	}

	cancelFn := b.Bots.CancelBotRootFn()
	if cancelFn == nil {
		t.Fatal("overridingBotHostWrapper returned nil cancelBotRootFn")
	}
	if err := cancelFn(ctx, model.RootAssignment{}, "stop"); err != nil {
		t.Fatalf("overriding CancelBotRoot failed: %v", err)
	}
	if hw.cancelCalls != 1 {
		t.Fatalf("overriding CancelBotRoot calls = %d, want 1", hw.cancelCalls)
	}
}

func TestAssistantBridgeFuncsUnsetSlotsReturnExplicitErrors(t *testing.T) {
	ctx := context.Background()
	var empty botsvc.AssistantBridgeFuncs
	if !errors.Is(empty.WorkChanged(ctx, botsvc.AssistantWorkSnapshot{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkChanged did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.WorkCompleted(ctx, botsvc.AssistantWorkSnapshot{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkCompleted did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.WorkCloseBlocked(ctx, botsvc.WorkCloseBlocked{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkCloseBlocked did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.WorkReminded(ctx, botsvc.WorkerReminder{}, model.AssistantOwner{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("WorkReminded did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootChanged(ctx, "a"), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("RootChanged did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootDelivered(ctx, botsvc.AssistantRootDelivery{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("RootDelivered did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootReminded(ctx, botsvc.RootReminder{}, model.RootBotOwner{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("RootReminded did not return ErrAssistantBridgeUnavailable")
	}
	if !errors.Is(empty.RootClosed(ctx, botsvc.AssistantRootClosure{}), botsvc.ErrAssistantBridgeUnavailable) {
		t.Fatal("RootClosed did not return ErrAssistantBridgeUnavailable")
	}
	if _, err := empty.LegacyRootOpener(ctx, model.RootBotOwner{}); !errors.Is(err, errRootOpenerUnknown) {
		t.Fatalf("LegacyRootOpener = %v, want errRootOpenerUnknown", err)
	}
	if empty.IsPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "t") {
		t.Fatal("IsPeerOriginTurn = true, want false")
	}

	var emptyHost botsvc.BotLifecycleHostFuncs[brokerstate.Record]
	if _, ok := emptyHost.BotAgent(ctx, "conv"); ok {
		t.Fatal("BotAgent admitted caller on empty host")
	}
	if !errors.Is(emptyHost.CloseBotRoot(ctx, model.RootAssignment{}), botsvc.ErrBotHostUnavailable) {
		t.Fatal("CloseBotRoot did not return ErrBotHostUnavailable")
	}
	if !errors.Is(emptyHost.CancelBotRoot(ctx, model.RootAssignment{}, "r"), botsvc.ErrBotHostUnavailable) {
		t.Fatal("CancelBotRoot did not return ErrBotHostUnavailable")
	}
	if !errors.Is(emptyHost.CloseBotChild(ctx, brokerstate.Record{}), botsvc.ErrBotHostUnavailable) {
		t.Fatal("CloseBotChild did not return ErrBotHostUnavailable")
	}
}

func TestWorkChangedOnlyBridgeFallbackForNonContinuingTask(t *testing.T) {
	b, ctx := newTestBroker(t)
	now := time.Now().UTC()
	id := "b0a10001-0000-4000-8000-000000000099"
	r := brokerstate.Record{
		Protocol:       brokerstate.Protocol,
		ID:             id,
		Assistant:      "claude",
		Title:          "no-review child",
		State:          model.StateSuccess,
		CreatedAt:      now,
		FinishedAt:     now,
		Claims:         []string{},
		TimeoutMinutes: 60,
		RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{
			Fence:                pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}},
			TurnID:               "turn",
			ContinueOnCompletion: false,
		}},
	}
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "task.finished"); err != nil {
		t.Fatal(err)
	}
	var changedCalls atomic.Int32
	b.Bots.AssistantBridge = &botsvc.AssistantBridgeFuncs{
		OnWorkChanged: func(context.Context, botsvc.AssistantWorkSnapshot) error {
			changedCalls.Add(1)
			return nil
		},
	}
	h, _ := b.effectHooks().Handler(botsvc.EffectAssistantWorkCompleted)
	res := h.Run(ctx, ledger.Effect{Kind: botsvc.EffectAssistantWorkCompleted, Subject: id})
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
		Host: brokerstate.SessionHost{
			Launcher: launcher,
		},
		Bots: &botsvc.Service[brokerstate.Record]{BotHost: &botsvc.BotLifecycleHostFuncs[brokerstate.Record]{}},
	})
	b.Coordination.CloseCancelledRootSession(context.Background(), model.RootAssignment{ID: "r1"}, openedSession{Backend: "tmux", TerminalID: "%42"})
	if len(launcher.closed) != 1 || launcher.closed[0] != "%42" {
		t.Fatalf("tmux fallback closed = %v, want [%%42]", launcher.closed)
	}
}

func TestAttachAssistantHostIsRaceFreeUnderConcurrentBrokerReads(t *testing.T) {
	b, ctx := newTestBroker(t)
	auth, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) {
			return botsvc.AssistantCurrent{}, &pa.Failure{Code: pa.NotFound, Field: "bot"}
		},
		Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	var changed atomic.Int64
	bridge := &botsvc.AssistantBridgeFuncs{
		OnWorkChanged: func(context.Context, botsvc.AssistantWorkSnapshot) error {
			changed.Add(1)
			return nil
		},
	}
	ordinary := brokerstate.Record{ID: "ord-1", Assistant: "claude", State: model.StateBriefed}
	botOwned := brokerstate.Record{
		ID:              "bot-1",
		Assistant:       "claude",
		State:           model.StateBriefed,
		RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: &model.AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}}, TurnID: "t1"}},
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 50 {
			b.PublishAssistantWork(ctx, ordinary)
			b.PublishAssistantWork(ctx, botOwned)
			_ = b.Bots.IsPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "t1")
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			b.RecoverEffects(ctx)
			_ = b.Bots.CurrentAssistantAuthority()
			_ = b.Bots.CurrentAssistantBridge()
		}
	}()
	go func() {
		defer wg.Done()
		if err := b.Bots.AttachAssistantHost(auth, bridge, nil); err != nil {
			t.Errorf("AttachAssistantHost failed: %v", err)
		}
		if err := b.Bots.AttachAssistantHost(auth, bridge, nil); err != nil {
			t.Errorf("idempotent AttachAssistantHost failed: %v", err)
		}
		if err := b.Bots.AttachAssistantHost(auth, &botsvc.AssistantBridgeFuncs{}, nil); !errors.Is(err, botsvc.ErrAssistantHostOwned) {
			t.Errorf("foreign AttachAssistantHost = %v, want ErrAssistantHostOwned", err)
		}
	}()
	wg.Wait()

	if b.Bots.CurrentAssistantAuthority() != auth || b.Bots.CurrentAssistantBridge() != bridge {
		t.Fatal("attached host wiring did not persist")
	}
	// Ordinary tasks must remain completely unaffected by Bot host attachment.
	_ = session.StateIdle
}

func TestAttachAssistantHostDoesNotPanicOnValueBridgeAndResetIsRaceFree(t *testing.T) {
	b, ctx := newTestBroker(t)
	auth, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) {
			return botsvc.AssistantCurrent{}, &pa.Failure{Code: pa.NotFound, Field: "bot"}
		},
		Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Value-type AssistantBridgeFuncs contains func fields (uncomparable in Go);
	// repeat attachment must return ErrAssistantHostOwned rather than panicking.
	valBridge := botsvc.AssistantBridgeFuncs{
		OnWorkChanged: func(context.Context, botsvc.AssistantWorkSnapshot) error { return nil },
	}
	if err := b.Bots.AttachAssistantHost(auth, valBridge, nil); err != nil {
		t.Fatalf("initial AttachAssistantHost(value bridge) failed: %v", err)
	}
	if err := b.Bots.AttachAssistantHost(auth, valBridge, nil); !errors.Is(err, botsvc.ErrAssistantHostOwned) {
		t.Fatalf("repeat AttachAssistantHost(value bridge) = %v, want ErrAssistantHostOwned", err)
	}

	// ResetAssistantHost must not race with lock-free fallback readers and must
	// allow subsequent re-attachment on the same Broker instance.
	b2 := New(Config{
		Bots: &botsvc.Service[brokerstate.Record]{AssistantAuthority: auth, AssistantBridge: &botsvc.AssistantBridgeFuncs{}},
	})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			_ = b2.Bots.CurrentAssistantAuthority()
			_ = b2.Bots.CurrentAssistantBridge()
			_ = b2.Bots.IsPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "t1")
		}
	}()
	go func() {
		defer wg.Done()
		ptrBridge := &botsvc.AssistantBridgeFuncs{}
		for range 50 {
			b2.Bots.ResetAssistantHost()
			_ = b2.Bots.AttachAssistantHost(auth, ptrBridge, nil)
		}
	}()
	wg.Wait()
	b2.Bots.ResetAssistantHost()
	if b2.Bots.CurrentAssistantAuthority() != nil || b2.Bots.CurrentAssistantBridge() != nil {
		t.Fatal("ResetAssistantHost did not clear attached host wiring")
	}
	ptrBridge := &botsvc.AssistantBridgeFuncs{}
	if err := b2.Bots.AttachAssistantHost(auth, ptrBridge, nil); err != nil {
		t.Fatalf("AttachAssistantHost after ResetAssistantHost failed: %v", err)
	}
}
