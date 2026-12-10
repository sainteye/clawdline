package botsvc

import (
	"context"
	"errors"
	"reflect"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ErrRootOpenerUnknown means the original dispatch turn is unavailable.
var ErrRootOpenerUnknown = errors.New("original Bot Root dispatch turn is unavailable")

// ErrAssistantBridgeUnavailable is returned when an AssistantBridge callback is
// invoked without a wired implementation.
var ErrAssistantBridgeUnavailable = errors.New("bot assistant bridge is unavailable")

// ErrBotHostUnavailable is returned when a BotLifecycleHost[R] operation is
// invoked without a wired implementation.
var ErrBotHostUnavailable = errors.New("bot lifecycle host is unavailable")

// ErrAssistantHostOwned is returned by AttachAssistantHost when another host
// has already wired this Broker's Bot authority or bridge.
var ErrAssistantHostOwned = errors.New("broker assistant host is already owned")

type assistantHostWiring struct {
	authority *AssistantAuthority
	bridge    AssistantBridge
	discovery func(context.Context, work.DiscoveryHandoff) (string, error)
}

// AssistantBridge is the project-assistant host's event and provenance port.
// Leaving Broker's bridge unset keeps the Bot door closed: outbound event
// deliveries report unavailable/retry (or skip optional reconciliation), and
// provenance queries fail closed.
type AssistantBridge interface {
	WorkChanged(ctx context.Context, snap AssistantWorkSnapshot) error
	WorkCompleted(ctx context.Context, snap AssistantWorkSnapshot) error
	WorkCloseBlocked(ctx context.Context, blocked WorkCloseBlocked) error
	WorkReminded(ctx context.Context, reminder WorkerReminder, owner model.AssistantOwner) error
	RootChanged(ctx context.Context, assignmentID string) error
	RootDelivered(ctx context.Context, delivery AssistantRootDelivery) error
	RootReminded(ctx context.Context, reminder RootReminder, owner model.RootBotOwner) error
	RootClosed(ctx context.Context, closure AssistantRootClosure) error
	LegacyRootOpener(ctx context.Context, owner model.RootBotOwner) (pa.Turn, error)
	IsPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool
}

// AssistantBridgeFuncs adapts individual callbacks into an AssistantBridge.
// Unset slots fail closed: event sinks return ErrAssistantBridgeUnavailable,
// LegacyRootOpener returns ErrRootOpenerUnknown, and IsPeerOriginTurn returns
// false.
type AssistantBridgeFuncs struct {
	OnWorkChanged      func(context.Context, AssistantWorkSnapshot) error
	OnWorkCompleted    func(context.Context, AssistantWorkSnapshot) error
	OnWorkCloseBlocked func(context.Context, WorkCloseBlocked) error
	OnWorkReminded     func(context.Context, WorkerReminder, model.AssistantOwner) error
	OnRootChanged      func(context.Context, string) error
	OnRootDelivered    func(context.Context, AssistantRootDelivery) error
	OnRootReminded     func(context.Context, RootReminder, model.RootBotOwner) error
	OnRootClosed       func(context.Context, AssistantRootClosure) error
	OnLegacyRootOpener func(context.Context, model.RootBotOwner) (pa.Turn, error)
	OnIsPeerOriginTurn func(context.Context, pa.BotKey, string) bool
}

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

func (f AssistantBridgeFuncs) WorkReminded(ctx context.Context, reminder WorkerReminder, owner model.AssistantOwner) error {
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

func (f AssistantBridgeFuncs) RootReminded(ctx context.Context, reminder RootReminder, owner model.RootBotOwner) error {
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

func (f AssistantBridgeFuncs) LegacyRootOpener(ctx context.Context, owner model.RootBotOwner) (pa.Turn, error) {
	if f.OnLegacyRootOpener == nil {
		return pa.Turn{}, ErrRootOpenerUnknown
	}
	return f.OnLegacyRootOpener(ctx, owner)
}

func (f AssistantBridgeFuncs) IsPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool {
	if f.OnIsPeerOriginTurn == nil {
		return false
	}
	return f.OnIsPeerOriginTurn(ctx, bot, turnID)
}

// BotLifecycleHost[R] is the daemon/HTTP host's Bot caller identity and
// session-closure port. Leaving Broker.BotHost nil admits no Bot caller and
// refuses Bot-initiated Root/Child close or cancel (fail-closed).
type BotLifecycleHost[R any] interface {
	BotAgent(ctx context.Context, conversationID string) (BotCaller, bool)
	BotCallbackAgent(bindingID string) (BotCaller, bool)
	CloseBotRoot(ctx context.Context, a model.RootAssignment) error
	CancelBotRoot(ctx context.Context, a model.RootAssignment, reason string) error
	CloseBotChild(ctx context.Context, r R) error
}

// BotLifecycleHostFuncs[R] adapts individual callbacks into a BotLifecycleHost[R].
// Unset slots fail closed: BotAgent admits no caller, and close/cancel methods
// return ErrBotHostUnavailable.
type BotLifecycleHostFuncs[R any] struct {
	OnBotAgent         func(context.Context, string) (BotCaller, bool)
	OnBotCallbackAgent func(string) (BotCaller, bool)
	OnCloseBotRoot     func(context.Context, model.RootAssignment) error
	OnCancelBotRoot    func(context.Context, model.RootAssignment, string) error
	OnCloseBotChild    func(context.Context, R) error
}

func (f BotLifecycleHostFuncs[R]) BotAgent(ctx context.Context, conversationID string) (BotCaller, bool) {
	if f.OnBotAgent == nil {
		return BotCaller{}, false
	}
	return f.OnBotAgent(ctx, conversationID)
}

func (f BotLifecycleHostFuncs[R]) BotCallbackAgent(bindingID string) (BotCaller, bool) {
	if f.OnBotCallbackAgent == nil {
		return BotCaller{}, false
	}
	return f.OnBotCallbackAgent(bindingID)
}

func (f BotLifecycleHostFuncs[R]) CloseBotRoot(ctx context.Context, a model.RootAssignment) error {
	if f.OnCloseBotRoot == nil {
		return ErrBotHostUnavailable
	}
	return f.OnCloseBotRoot(ctx, a)
}

func (f BotLifecycleHostFuncs[R]) CancelBotRoot(ctx context.Context, a model.RootAssignment, reason string) error {
	if f.OnCancelBotRoot == nil {
		return ErrBotHostUnavailable
	}
	return f.OnCancelBotRoot(ctx, a, reason)
}

func (f BotLifecycleHostFuncs[R]) CloseBotChild(ctx context.Context, r R) error {
	if f.OnCloseBotChild == nil {
		return ErrBotHostUnavailable
	}
	return f.OnCloseBotChild(ctx, r)
}

func isNilPort(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func samePort(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

// AttachAssistantHost atomically publishes the Bot host's authority, bridge,
// and optional discovery handoff on a live Broker without racing concurrent
// readers. Repeating the call with the same comparable authority and bridge
// succeeds; a foreign or non-comparable existing owner is refused with
// ErrAssistantHostOwned.
func (b *Service[R]) AttachAssistantHost(authority *AssistantAuthority, bridge AssistantBridge, discovery func(context.Context, work.DiscoveryHandoff) (string, error)) error {
	if isNilPort(bridge) {
		bridge = nil
	}
	if authority == nil || bridge == nil {
		return ErrAssistantBridgeUnavailable
	}
	b.assistantHostMu.Lock()
	defer b.assistantHostMu.Unlock()
	if cur := b.assistantHost.Load(); cur != nil {
		if cur.authority != nil || !isNilPort(cur.bridge) {
			if cur.authority == authority && samePort(cur.bridge, bridge) {
				return nil
			}
			return ErrAssistantHostOwned
		}
		b.assistantHost.Store(&assistantHostWiring{authority: authority, bridge: bridge, discovery: discovery})
		return nil
	}
	if b.AssistantAuthority != nil || !isNilPort(b.AssistantBridge) {
		if b.AssistantAuthority == authority && samePort(b.AssistantBridge, bridge) {
			b.assistantHost.Store(&assistantHostWiring{authority: authority, bridge: bridge, discovery: discovery})
			return nil
		}
		return ErrAssistantHostOwned
	}
	b.assistantHost.Store(&assistantHostWiring{authority: authority, bridge: bridge, discovery: discovery})
	return nil
}

// SetAssistantBridge updates the Broker's AssistantBridge atomically while
// preserving any attached AssistantAuthority and DiscoveryHandoff.
func (b *Service[R]) SetAssistantBridge(bridge AssistantBridge) {
	if isNilPort(bridge) {
		bridge = nil
	}
	b.assistantHostMu.Lock()
	defer b.assistantHostMu.Unlock()
	cur := b.assistantHost.Load()
	next := &assistantHostWiring{bridge: bridge}
	if cur != nil {
		next.authority = cur.authority
		next.discovery = cur.discovery
	} else {
		next.authority = b.AssistantAuthority
		next.discovery = b.DiscoveryHandoff
	}
	b.assistantHost.Store(next)
}

// ResetAssistantHost atomically clears any attached Bot host wiring without
// mutating legacy plain struct fields read by lock-free fallback readers. Used
// when tests simulate a daemon restart on an existing Broker instance.
func (b *Service[R]) ResetAssistantHost() {
	b.assistantHostMu.Lock()
	defer b.assistantHostMu.Unlock()
	b.assistantHost.Store(&assistantHostWiring{})
}

// CurrentAssistantAuthority returns the currently attached authority.
func (b *Service[R]) CurrentAssistantAuthority() *AssistantAuthority {
	if b == nil {
		return nil
	}
	if cur := b.assistantHost.Load(); cur != nil {
		return cur.authority
	}
	return b.AssistantAuthority
}

// CurrentAssistantBridge returns the attached bridge, or nil.
func (b *Service[R]) CurrentAssistantBridge() AssistantBridge {
	if b == nil {
		return nil
	}
	var bridge AssistantBridge
	if cur := b.assistantHost.Load(); cur != nil {
		bridge = cur.bridge
	} else {
		bridge = b.AssistantBridge
	}
	if isNilPort(bridge) {
		return nil
	}
	return bridge
}

func (b *Service[R]) DiscoveryHandoffFn() func(context.Context, work.DiscoveryHandoff) (string, error) {
	if b == nil {
		return nil
	}
	if cur := b.assistantHost.Load(); cur != nil {
		return cur.discovery
	}
	return b.DiscoveryHandoff
}

func (b *Service[R]) assistantBridgePartial() (AssistantBridge, AssistantBridgeFuncs, bool) {
	bridge := b.CurrentAssistantBridge()
	if bridge == nil {
		return nil, AssistantBridgeFuncs{}, true
	}
	switch v := bridge.(type) {
	case AssistantBridgeFuncs:
		return bridge, v, true
	case *AssistantBridgeFuncs:
		return bridge, *v, true
	default:
		return bridge, AssistantBridgeFuncs{}, false
	}
}

func (b *Service[R]) WorkChangedSink() func(context.Context, AssistantWorkSnapshot) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnWorkChanged
	}
	return bridge.WorkChanged
}

func (b *Service[R]) WorkCompletedSink() func(context.Context, AssistantWorkSnapshot) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnWorkCompleted
	}
	return bridge.WorkCompleted
}

func (b *Service[R]) WorkCloseBlockedSink() func(context.Context, WorkCloseBlocked) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnWorkCloseBlocked
	}
	return bridge.WorkCloseBlocked
}

func (b *Service[R]) WorkRemindedSink() func(context.Context, WorkerReminder, model.AssistantOwner) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnWorkReminded
	}
	return bridge.WorkReminded
}

func (b *Service[R]) RootChangedSink() func(context.Context, string) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnRootChanged
	}
	return bridge.RootChanged
}

func (b *Service[R]) RootDeliveredSink() func(context.Context, AssistantRootDelivery) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnRootDelivered
	}
	return bridge.RootDelivered
}

func (b *Service[R]) RootRemindedSink() func(context.Context, RootReminder, model.RootBotOwner) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnRootReminded
	}
	return bridge.RootReminded
}

func (b *Service[R]) RootClosedSink() func(context.Context, AssistantRootClosure) error {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnRootClosed
	}
	return bridge.RootClosed
}

func (b *Service[R]) LegacyRootOpenerFn() func(context.Context, model.RootBotOwner) (pa.Turn, error) {
	bridge, slots, partial := b.assistantBridgePartial()
	if partial {
		return slots.OnLegacyRootOpener
	}
	return bridge.LegacyRootOpener
}

func (b *Service[R]) IsPeerOriginTurn(ctx context.Context, bot pa.BotKey, turnID string) bool {
	bridge := b.CurrentAssistantBridge()
	if bridge == nil {
		return false
	}
	return bridge.IsPeerOriginTurn(ctx, bot, turnID)
}

func (b *Service[R]) botHostPartial() (BotLifecycleHost[R], BotLifecycleHostFuncs[R], bool) {
	if b == nil || isNilPort(b.BotHost) {
		return nil, BotLifecycleHostFuncs[R]{}, true
	}
	switch v := b.BotHost.(type) {
	case BotLifecycleHostFuncs[R]:
		return b.BotHost, v, true
	case *BotLifecycleHostFuncs[R]:
		return b.BotHost, *v, true
	default:
		return b.BotHost, BotLifecycleHostFuncs[R]{}, false
	}
}

func (b *Service[R]) BotAgentFn() func(context.Context, string) (BotCaller, bool) {
	host, slots, partial := b.botHostPartial()
	if partial {
		return slots.OnBotAgent
	}
	return host.BotAgent
}

func (b *Service[R]) BotAgent(ctx context.Context, conversationID string) (BotCaller, bool) {
	fn := b.BotAgentFn()
	if fn == nil {
		return BotCaller{}, false
	}
	return fn(ctx, conversationID)
}

func (b *Service[R]) BotCallbackAgent(bindingID string) (BotCaller, bool) {
	host, slots, partial := b.botHostPartial()
	if partial {
		return slots.BotCallbackAgent(bindingID)
	}
	return host.BotCallbackAgent(bindingID)
}

func (b *Service[R]) CloseBotRootFn() func(context.Context, model.RootAssignment) error {
	host, slots, partial := b.botHostPartial()
	if partial {
		return slots.OnCloseBotRoot
	}
	return host.CloseBotRoot
}

func (b *Service[R]) CancelBotRootFn() func(context.Context, model.RootAssignment, string) error {
	host, slots, partial := b.botHostPartial()
	if partial {
		return slots.OnCancelBotRoot
	}
	return host.CancelBotRoot
}

func (b *Service[R]) CloseBotChildFn() func(context.Context, R) error {
	host, slots, partial := b.botHostPartial()
	if partial {
		return slots.OnCloseBotChild
	}
	return host.CloseBotChild
}
