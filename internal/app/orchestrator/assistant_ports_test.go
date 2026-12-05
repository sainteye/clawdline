package orchestrator

import (
	"context"
	"errors"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func testBridge(b *Broker) *AssistantBridgeFuncs {
	if f, ok := b.AssistantBridge.(*AssistantBridgeFuncs); ok && f != nil {
		return f
	}
	f := &AssistantBridgeFuncs{}
	if b.AssistantBridge != nil {
		base := b.AssistantBridge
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
	b.AssistantBridge = f
	return f
}

func testBotHost(b *Broker) *BotLifecycleHostFuncs {
	if f, ok := b.BotHost.(*BotLifecycleHostFuncs); ok && f != nil {
		return f
	}
	f := &BotLifecycleHostFuncs{}
	if b.BotHost != nil {
		base := b.BotHost
		f.OnBotAgent = base.BotAgent
		f.OnCloseBotRoot = base.CloseBotRoot
		f.OnCancelBotRoot = base.CancelBotRoot
		f.OnCloseBotChild = base.CloseBotChild
	}
	b.BotHost = f
	return f
}

func TestBrokerAssistantPortsFailClosedWhenUnwiredOrTypedNil(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		broker *Broker
	}{
		{name: "nil broker", broker: nil},
		{name: "nil ports", broker: &Broker{}},
		{name: "empty funcs structs", broker: &Broker{AssistantBridge: AssistantBridgeFuncs{}, BotHost: BotLifecycleHostFuncs{}}},
		{name: "typed nil funcs pointers", broker: &Broker{AssistantBridge: (*AssistantBridgeFuncs)(nil), BotHost: (*BotLifecycleHostFuncs)(nil)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.broker
			if b.workChangedSink() != nil || b.workCompletedSink() != nil ||
				b.workCloseBlockedSink() != nil || b.workRemindedSink() != nil ||
				b.rootChangedSink() != nil || b.rootDeliveredSink() != nil ||
				b.rootRemindedSink() != nil || b.rootClosedSink() != nil ||
				b.legacyRootOpenerFn() != nil {
				t.Fatal("unwired AssistantBridge exposed a non-nil sink")
			}
			if b.isPeerOriginTurn(ctx, pa.BotKey{MachineID: "m", BotID: "b"}, "turn-1") {
				t.Fatal("unwired AssistantBridge reported peer origin = true")
			}
			if b.botAgentFn() != nil || b.closeBotRootFn() != nil || b.cancelBotRootFn() != nil || b.closeBotChildFn() != nil {
				t.Fatal("unwired BotHost exposed a non-nil lifecycle callback")
			}
		})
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
