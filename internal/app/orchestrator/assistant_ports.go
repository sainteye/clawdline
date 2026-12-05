package orchestrator

import (
	"context"
	"errors"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ErrAssistantBridgeUnavailable is returned when an AssistantBridge callback is
// invoked without a wired implementation.
var ErrAssistantBridgeUnavailable = errors.New("bot assistant bridge is unavailable")

// ErrBotHostUnavailable is returned when a BotLifecycleHost operation is
// invoked without a wired implementation.
var ErrBotHostUnavailable = errors.New("bot lifecycle host is unavailable")

// AssistantBridge is the project-assistant host's event and provenance port.
// Leaving Broker.AssistantBridge nil keeps the Bot door closed: outbound event
// deliveries report unavailable/retry (or skip optional reconciliation), and
// provenance queries fail closed.
type AssistantBridge interface {
	WorkChanged(ctx context.Context, snap AssistantWorkSnapshot) error
	WorkCompleted(ctx context.Context, snap AssistantWorkSnapshot) error
	WorkCloseBlocked(ctx context.Context, blocked WorkCloseBlocked) error
	WorkReminded(ctx context.Context, reminder WorkerReminder, owner AssistantOwner) error
	RootChanged(ctx context.Context, assignmentID string) error
	RootDelivered(ctx context.Context, delivery AssistantRootDelivery) error
	RootReminded(ctx context.Context, reminder RootReminder, owner RootBotOwner) error
	RootClosed(ctx context.Context, closure AssistantRootClosure) error
	LegacyRootOpener(ctx context.Context, owner RootBotOwner) (pa.Turn, error)
	IsPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool
}

// AssistantBridgeFuncs adapts individual callbacks into an AssistantBridge.
// Unset slots fail closed: event sinks return ErrAssistantBridgeUnavailable,
// LegacyRootOpener returns errRootOpenerUnknown, and IsPeerOriginTurn returns
// false.
type AssistantBridgeFuncs struct {
	OnWorkChanged      func(context.Context, AssistantWorkSnapshot) error
	OnWorkCompleted    func(context.Context, AssistantWorkSnapshot) error
	OnWorkCloseBlocked func(context.Context, WorkCloseBlocked) error
	OnWorkReminded     func(context.Context, WorkerReminder, AssistantOwner) error
	OnRootChanged      func(context.Context, string) error
	OnRootDelivered    func(context.Context, AssistantRootDelivery) error
	OnRootReminded     func(context.Context, RootReminder, RootBotOwner) error
	OnRootClosed       func(context.Context, AssistantRootClosure) error
	OnLegacyRootOpener func(context.Context, RootBotOwner) (pa.Turn, error)
	OnIsPeerOriginTurn func(context.Context, pa.BotKey, string) bool
}

type assistantBridgeSlots interface {
	assistantBridgeFuncs() AssistantBridgeFuncs
}

func (f AssistantBridgeFuncs) assistantBridgeFuncs() AssistantBridgeFuncs { return f }

func (f AssistantBridgeFuncs) WorkChanged(ctx context.Context, snap AssistantWorkSnapshot) error {
	if f.OnWorkChanged == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnWorkChanged(ctx, snap)
}

func (f AssistantBridgeFuncs) WorkCompleted(ctx context.Context, snap AssistantWorkSnapshot) error {
	if f.OnWorkCompleted == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnWorkCompleted(ctx, snap)
}

func (f AssistantBridgeFuncs) WorkCloseBlocked(ctx context.Context, blocked WorkCloseBlocked) error {
	if f.OnWorkCloseBlocked == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnWorkCloseBlocked(ctx, blocked)
}

func (f AssistantBridgeFuncs) WorkReminded(ctx context.Context, reminder WorkerReminder, owner AssistantOwner) error {
	if f.OnWorkReminded == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnWorkReminded(ctx, reminder, owner)
}

func (f AssistantBridgeFuncs) RootChanged(ctx context.Context, assignmentID string) error {
	if f.OnRootChanged == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnRootChanged(ctx, assignmentID)
}

func (f AssistantBridgeFuncs) RootDelivered(ctx context.Context, delivery AssistantRootDelivery) error {
	if f.OnRootDelivered == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnRootDelivered(ctx, delivery)
}

func (f AssistantBridgeFuncs) RootReminded(ctx context.Context, reminder RootReminder, owner RootBotOwner) error {
	if f.OnRootReminded == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnRootReminded(ctx, reminder, owner)
}

func (f AssistantBridgeFuncs) RootClosed(ctx context.Context, closure AssistantRootClosure) error {
	if f.OnRootClosed == nil {
		return ErrAssistantBridgeUnavailable
	}
	return f.OnRootClosed(ctx, closure)
}

func (f AssistantBridgeFuncs) LegacyRootOpener(ctx context.Context, owner RootBotOwner) (pa.Turn, error) {
	if f.OnLegacyRootOpener == nil {
		return pa.Turn{}, errRootOpenerUnknown
	}
	return f.OnLegacyRootOpener(ctx, owner)
}

func (f AssistantBridgeFuncs) IsPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool {
	if f.OnIsPeerOriginTurn == nil {
		return false
	}
	return f.OnIsPeerOriginTurn(ctx, bot, turnID)
}

// BotLifecycleHost is the daemon/HTTP host's Bot caller identity and
// session-closure port. Leaving Broker.BotHost nil admits no Bot caller and
// refuses Bot-initiated Root/Child close or cancel (fail-closed).
type BotLifecycleHost interface {
	BotAgent(ctx context.Context, conversationID string) (BotCaller, bool)
	CloseBotRoot(ctx context.Context, a RootAssignment) error
	CancelBotRoot(ctx context.Context, a RootAssignment, reason string) error
	CloseBotChild(ctx context.Context, r Record) error
}

// BotLifecycleHostFuncs adapts individual callbacks into a BotLifecycleHost.
// Unset slots fail closed: BotAgent admits no caller, and close/cancel methods
// return ErrBotHostUnavailable.
type BotLifecycleHostFuncs struct {
	OnBotAgent      func(context.Context, string) (BotCaller, bool)
	OnCloseBotRoot  func(context.Context, RootAssignment) error
	OnCancelBotRoot func(context.Context, RootAssignment, string) error
	OnCloseBotChild func(context.Context, Record) error
}

type botLifecycleHostSlots interface {
	botLifecycleHostFuncs() BotLifecycleHostFuncs
}

func (f BotLifecycleHostFuncs) botLifecycleHostFuncs() BotLifecycleHostFuncs { return f }

func (f BotLifecycleHostFuncs) BotAgent(ctx context.Context, conversationID string) (BotCaller, bool) {
	if f.OnBotAgent == nil {
		return BotCaller{}, false
	}
	return f.OnBotAgent(ctx, conversationID)
}

func (f BotLifecycleHostFuncs) CloseBotRoot(ctx context.Context, a RootAssignment) error {
	if f.OnCloseBotRoot == nil {
		return ErrBotHostUnavailable
	}
	return f.OnCloseBotRoot(ctx, a)
}

func (f BotLifecycleHostFuncs) CancelBotRoot(ctx context.Context, a RootAssignment, reason string) error {
	if f.OnCancelBotRoot == nil {
		return ErrBotHostUnavailable
	}
	return f.OnCancelBotRoot(ctx, a, reason)
}

func (f BotLifecycleHostFuncs) CloseBotChild(ctx context.Context, r Record) error {
	if f.OnCloseBotChild == nil {
		return ErrBotHostUnavailable
	}
	return f.OnCloseBotChild(ctx, r)
}

func (b *Broker) assistantBridgePartial() (AssistantBridgeFuncs, bool) {
	if b == nil || b.AssistantBridge == nil {
		return AssistantBridgeFuncs{}, true
	}
	if p, ok := b.AssistantBridge.(*AssistantBridgeFuncs); ok {
		if p == nil {
			return AssistantBridgeFuncs{}, true
		}
		return *p, true
	}
	if s, ok := b.AssistantBridge.(assistantBridgeSlots); ok {
		return s.assistantBridgeFuncs(), true
	}
	return AssistantBridgeFuncs{}, false
}

func (b *Broker) workChangedSink() func(context.Context, AssistantWorkSnapshot) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnWorkChanged
	}
	return b.AssistantBridge.WorkChanged
}

func (b *Broker) workCompletedSink() func(context.Context, AssistantWorkSnapshot) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnWorkCompleted
	}
	return b.AssistantBridge.WorkCompleted
}

func (b *Broker) workCloseBlockedSink() func(context.Context, WorkCloseBlocked) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnWorkCloseBlocked
	}
	return b.AssistantBridge.WorkCloseBlocked
}

func (b *Broker) workRemindedSink() func(context.Context, WorkerReminder, AssistantOwner) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnWorkReminded
	}
	return b.AssistantBridge.WorkReminded
}

func (b *Broker) rootChangedSink() func(context.Context, string) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnRootChanged
	}
	return b.AssistantBridge.RootChanged
}

func (b *Broker) rootDeliveredSink() func(context.Context, AssistantRootDelivery) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnRootDelivered
	}
	return b.AssistantBridge.RootDelivered
}

func (b *Broker) rootRemindedSink() func(context.Context, RootReminder, RootBotOwner) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnRootReminded
	}
	return b.AssistantBridge.RootReminded
}

func (b *Broker) rootClosedSink() func(context.Context, AssistantRootClosure) error {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnRootClosed
	}
	return b.AssistantBridge.RootClosed
}

func (b *Broker) legacyRootOpenerFn() func(context.Context, RootBotOwner) (pa.Turn, error) {
	if slots, partial := b.assistantBridgePartial(); partial {
		return slots.OnLegacyRootOpener
	}
	return b.AssistantBridge.LegacyRootOpener
}

func (b *Broker) isPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool {
	if b == nil || b.AssistantBridge == nil {
		return false
	}
	if p, ok := b.AssistantBridge.(*AssistantBridgeFuncs); ok && p == nil {
		return false
	}
	return b.AssistantBridge.IsPeerOriginTurn(ctx, bot, turnID)
}

func (b *Broker) botHostPartial() (BotLifecycleHostFuncs, bool) {
	if b == nil || b.BotHost == nil {
		return BotLifecycleHostFuncs{}, true
	}
	if p, ok := b.BotHost.(*BotLifecycleHostFuncs); ok {
		if p == nil {
			return BotLifecycleHostFuncs{}, true
		}
		return *p, true
	}
	if s, ok := b.BotHost.(botLifecycleHostSlots); ok {
		return s.botLifecycleHostFuncs(), true
	}
	return BotLifecycleHostFuncs{}, false
}

func (b *Broker) botAgentFn() func(context.Context, string) (BotCaller, bool) {
	if slots, partial := b.botHostPartial(); partial {
		return slots.OnBotAgent
	}
	return b.BotHost.BotAgent
}

func (b *Broker) botAgent(ctx context.Context, conversationID string) (BotCaller, bool) {
	fn := b.botAgentFn()
	if fn == nil {
		return BotCaller{}, false
	}
	return fn(ctx, conversationID)
}

func (b *Broker) closeBotRootFn() func(context.Context, RootAssignment) error {
	if slots, partial := b.botHostPartial(); partial {
		return slots.OnCloseBotRoot
	}
	return b.BotHost.CloseBotRoot
}

func (b *Broker) cancelBotRootFn() func(context.Context, RootAssignment, string) error {
	if slots, partial := b.botHostPartial(); partial {
		return slots.OnCancelBotRoot
	}
	return b.BotHost.CancelBotRoot
}

func (b *Broker) closeBotChildFn() func(context.Context, Record) error {
	if slots, partial := b.botHostPartial(); partial {
		return slots.OnCloseBotChild
	}
	return b.BotHost.CloseBotChild
}
