package projectassistant

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/work"
)

type ActorOperation string

const (
	DispatchWork   ActorOperation = "dispatch_work"
	ReadWork       ActorOperation = "read_work"
	ProposeWork    ActorOperation = "propose_work"
	PublishMessage ActorOperation = "publish_message"
)

// AssistantExecutionActor is resolved from a host-issued capability, never
// decoded from model arguments. It has no terminal, user run or master token.
// PA-05 verifies token authenticity and resolves revocation on every operation.
type AssistantExecutionActor struct {
	CapabilityID string
	Fence        Fence
	Operations   []ActorOperation
	ExpiresAt    time.Time
	Revoked      bool

	turn *assistantActorTurn
}

type assistantActorTurn struct {
	id       string
	instance string
	lifetime context.Context
}

// NewTurnExecutionActor prepares an unsigned actor for one native execution.
// Its lifetime and instance are private and cannot be replaced on a signed copy.
func NewTurnExecutionActor(fence Fence, operations []ActorOperation, id string, lifetime context.Context) AssistantExecutionActor {
	return AssistantExecutionActor{
		Fence: fence, Operations: slices.Clone(operations),
		turn: &assistantActorTurn{id: id, instance: rand.Text(), lifetime: lifetime},
	}
}

// TurnBinding identifies the durable turn and this particular native execution
// in the signature, even if another execution opens for the same turn.
func (a AssistantExecutionActor) TurnBinding() (id, instance string) {
	if a.turn == nil {
		return "", ""
	}
	return a.turn.id, a.turn.instance
}

// WorkContext keeps broker IO under the signed execution's cancellation tree
// while carrying the calling request's deadline, cancellation and metadata.
func (a AssistantExecutionActor) WorkContext(request context.Context) (context.Context, context.CancelFunc) {
	if a.turn == nil {
		return request, func() {}
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if deadline, ok := request.Deadline(); ok {
		ctx, cancel = context.WithDeadline(a.turn.lifetime, deadline)
	} else {
		ctx, cancel = context.WithCancel(a.turn.lifetime)
	}
	stop := context.AfterFunc(request, cancel)
	if request.Err() != nil {
		cancel()
	}
	return turnWorkContext{Context: ctx, request: request}, func() { stop(); cancel() }
}

type turnWorkContext struct {
	context.Context
	request context.Context
}

func (c turnWorkContext) Value(key any) any {
	// Preserve the cancellation parent's identity for derived contexts.
	if value := c.Context.Value(key); value != nil {
		return value
	}
	return c.request.Value(key)
}

func CheckActor(actor AssistantExecutionActor, current Fence, operation ActorOperation, now time.Time) error {
	if actor.CapabilityID == "" {
		return fail(ScopeDenied, "capability")
	}
	if actor.Revoked {
		return fail(Revoked, "capability")
	}
	if actor.turn != nil {
		if actor.turn.id == "" || actor.turn.lifetime == nil || actor.turn.lifetime.Done() == nil {
			return fail(ScopeDenied, "capability")
		}
		if actor.turn.lifetime.Err() != nil {
			return fail(Revoked, "native_work_lifetime")
		}
	} else if !now.Before(actor.ExpiresAt) {
		return fail(Expired, "capability")
	}
	if err := CheckFence(actor.Fence, current); err != nil {
		return err
	}
	// Even a malformed issuer cannot turn a Bot into a human approval actor.
	switch operation {
	case DispatchWork, ReadWork, ProposeWork, PublishMessage:
	default:
		return fail(ScopeDenied, "actor_operation")
	}
	if !slices.Contains(actor.Operations, operation) {
		return fail(ScopeDenied, "actor_operation")
	}
	return nil
}

type WorkRequest struct {
	Actor         AssistantExecutionActor
	Command       Command
	TurnID        string
	Title         string
	Brief         string
	Claims        []string
	TargetProject ProjectScope
	BoardItemID   string
	// ContinueOnCompletion asks the host to queue one turn after the worker settles.
	ContinueOnCompletion bool
	// Persona is an optional Session persona id. The broker admits it with
	// the same rule as every other dispatch; empty keeps the default Session.
	Persona string
	// Choice holds the optional kind, agent, model and effort arguments.
	// The broker resolves them against the machine's dispatch rules.
	Choice DispatchChoice
	// RequireKind is set for a Bot's own dispatch_work call: with the
	// person's rules in force it must name a kind or an agent. It is not
	// part of the request hash.
	RequireKind bool `json:"-"`
	// OwnerFence and OwnerTurnID, set only by the host, name the main chat
	// that owns work a Bot's thread worker dispatched at another Bot's
	// request: the turn is the host notice written there for it. Zero means
	// the actor's own conversation and turn own the work. For a Root these
	// fields prove peer dispatch authority but never select its conversation.
	OwnerFence   Fence
	OwnerTurnID  string
	PeerDispatch PeerDispatchAttribution
	// PeerOrigin is set only by the host when the dispatch originates from a
	// peer-request turn (main chat or private thread worker). It is excluded
	// from the request hash and scopes broker read/message access to that Bot.
	PeerOrigin bool `json:"-"`
}

// Owner is the conversation and turn that own the requested work.
func (q WorkRequest) Owner() (Fence, string) {
	if q.Choice.Mode != DispatchModeRoot && q.OwnerTurnID != "" {
		return q.OwnerFence, q.OwnerTurnID
	}
	return q.Actor.Fence, q.TurnID
}

// ValidateWorkTitle applies the broker's task title rules before an effect
// receipt is written. Titles are displayed independently of the full brief.
func ValidateWorkTitle(title string) error {
	if !utf8.ValidString(title) || strings.IndexFunc(title, unicode.IsControl) >= 0 ||
		strings.ContainsAny(title, "\u2028\u2029") || work.OutcomeTitleRefusal(title) != "" {
		return fail(Invalid, "work_title")
	}
	return nil
}

// CheckWorkRequest validates the actor and work declaration. Its callers
// verify the active turn and the broker validates the destination and claims.
func CheckWorkRequest(request WorkRequest, current Fence, now time.Time) error {
	if err := CheckActor(request.Actor, current, DispatchWork, now); err != nil {
		return err
	}
	if request.Command.Key != current.Key {
		return fail(ScopeDenied, "work_command")
	}
	if request.Command.Operation != DispatchOperation {
		return fail(Invalid, "work_operation")
	}
	if _, err := DecideReplay(request.Command, nil); err != nil {
		return err
	}
	if request.TurnID == "" || request.Brief == "" || request.Claims == nil {
		return fail(Invalid, "work")
	}
	if target := request.TargetProject; target != (ProjectScope{}) {
		if err := ValidateScope(target); err != nil {
			return err
		}
		if target.Kind != RepositoryProject || target.MachineID != current.Key.MachineID {
			return fail(ScopeDenied, "dispatch_project")
		}
	}
	if request.Title != "" {
		if err := ValidateWorkTitle(request.Title); err != nil {
			return err
		}
	}
	for _, claim := range request.Claims {
		if claim == "" {
			return fail(Invalid, "claims")
		}
	}
	return nil
}
