package botsvc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AssistantCurrent is resolved by the source host from its canonical registry,
// Bot aggregate, binding and dispatch policy on EVERY operation. No value here
// may come from model arguments or an HTTP request. DispatchAllowed is distinct
// from native read-only permissions and from any human approval of Board work.
type AssistantCurrent struct {
	Fence         pa.Fence
	Source        pa.SourceStatus
	Feature       pa.FeatureState
	BotName       string
	BotAppearance pa.Appearance
	// BotAgent is the Bot's own assistant, the sender a work Session sees
	// on a message_work envelope. It authorizes nothing.
	BotAgent               string
	ActiveTurnID           string
	BindingRevoked         bool
	Project                pa.ProjectResolution
	DispatchAllowed        bool
	ProjectDispatchAllowed bool
	// ProjectDispatchAskable marks a direct user turn of a Bot that may ask
	// the person, on a permission card, to dispatch into another Project.
	// It grants nothing by itself: only ApprovedProjects admits a target.
	ProjectDispatchAskable bool
	// ApprovedProjects are destination Project IDs the person allowed for
	// this active turn, once on a card or by a saved Bot-to-Project rule.
	ApprovedProjects []string
	AllowedClaims    []string
	// AnyProjectFile admits any exact relative file inside the Project, as
	// CodyNC lets a Bot work anywhere in its workspace. Path, symlink and
	// directory checks still apply to every claim.
	AnyProjectFile bool
	Assistant      string
	// SharedSettings and DispatchAgents come from the source machine; the
	// request's Choice is resolved against them (explicit > rule > Assistant).
	SharedSettings pa.SharedSettings
	DispatchAgents []pa.DispatchAgentOption
	Resolved       pa.ResolvedDispatch
	// WorkOwner is the Bot conversation a private thread worker dispatches
	// for: the host resolves it to the durable owner of that worker, so the
	// work and its notice belong to the owner's main chat. It is zero for a
	// Bot's own chat and never comes from a model.
	WorkOwner pa.Fence
	// PeerRootAllowed is proven by the host from the local exchange's direct user turn.
	PeerRootAllowed bool
	// RoomPersonAuthority is rechecked by the source host against the room
	// entry that assigned this member turn.
	RoomTurn            bool
	RoomPersonAuthority bool
	// CallbackAllowed reports whether the Bot's Project, dispatch policy, and
	// permission mode grant starting daemon-owned callbacks in its Project.
	CallbackAllowed      bool
	CallbackGrantRefusal string
	// CallbackPersonChain reports whether the active turn has a verified
	// provenance chain to the person and is not a peer-Bot request, routine,
	// or restart-recovery turn.
	CallbackPersonChain   bool
	CallbackOriginRefusal string
}

type AssistantAuthorityOptions struct {
	Current        func(context.Context, pa.BotKey) (AssistantCurrent, error)
	Clock          func() time.Time
	ResolveProject func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error)
}

// AssistantAuthority signs private, process-local capabilities. Native actors
// end with their execution; historical readers have an explicit expiry.
// Restart invalidates credentials; accepted work remains durable.
type AssistantAuthority struct {
	o   AssistantAuthorityOptions
	key [32]byte
}

func assistantFailure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

func NewAssistantAuthority(o AssistantAuthorityOptions) (*AssistantAuthority, error) {
	if o.Current == nil || o.Clock == nil {
		return nil, assistantFailure(pa.Invalid, "assistant_authority")
	}
	a := &AssistantAuthority{o: o}
	if _, err := rand.Read(a.key[:]); err != nil {
		return nil, err
	}
	return a, nil
}

// Issue is a host-only API. Never expose it as an operation accepting client
// identities. CapabilityID is a credential, not the public ownership reference.
func (a *AssistantAuthority) Issue(ctx context.Context, fence pa.Fence, operations []pa.ActorOperation, expires time.Time) (pa.AssistantExecutionActor, error) {
	return a.issue(ctx, pa.AssistantExecutionActor{Fence: fence, Operations: slices.Clone(operations), ExpiresAt: expires})
}

// IssueForTurn signs the active turn and a particular provider execution.
func (a *AssistantAuthority) IssueForTurn(ctx context.Context, fence pa.Fence, operations []pa.ActorOperation, turnID string, lifetime context.Context) (pa.AssistantExecutionActor, error) {
	return a.issue(ctx, pa.NewTurnExecutionActor(fence, operations, turnID, lifetime))
}

func (a *AssistantAuthority) issue(ctx context.Context, actor pa.AssistantExecutionActor) (pa.AssistantExecutionActor, error) {
	if a == nil || a.o.Current == nil || a.o.Clock == nil {
		return pa.AssistantExecutionActor{}, assistantFailure(pa.ScopeDenied, "assistant_authority")
	}
	actor.CapabilityID = "issuing"
	if len(actor.Operations) == 0 {
		return pa.AssistantExecutionActor{}, assistantFailure(pa.ScopeDenied, "actor_operation")
	}
	var current AssistantCurrent
	for _, op := range actor.Operations {
		var err error
		if current, err = a.checkCurrent(ctx, actor, op); err != nil {
			return pa.AssistantExecutionActor{}, err
		}
	}
	actor.CapabilityID = a.signature(actor, current.ActiveTurnID)
	return actor, nil
}

func (a *AssistantAuthority) signature(actor pa.AssistantExecutionActor, turnID string) string {
	actor.CapabilityID = ""
	boundTurn, instance := actor.TurnBinding()
	if boundTurn != "" {
		turnID = boundTurn
	} else if !slices.Contains(actor.Operations, pa.DispatchWork) {
		turnID = ""
	}
	body, _ := json.Marshal(struct {
		Actor    pa.AssistantExecutionActor
		TurnID   string
		Instance string
	}{actor, turnID, instance})
	m := hmac.New(sha256.New, a.key[:])
	_, _ = m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// Verify checks the capability against the source host’s current authority.
func (a *AssistantAuthority) Verify(ctx context.Context, actor pa.AssistantExecutionActor, op pa.ActorOperation) (AssistantCurrent, error) {
	if a == nil || a.o.Current == nil || a.o.Clock == nil || len(actor.CapabilityID) != sha256.Size*2 {
		return AssistantCurrent{}, assistantFailure(pa.ScopeDenied, "assistant_capability")
	}
	c, err := a.checkCurrent(ctx, actor, op)
	if err != nil {
		return c, err
	}
	if !hmac.Equal([]byte(actor.CapabilityID), []byte(a.signature(actor, c.ActiveTurnID))) {
		return AssistantCurrent{}, assistantFailure(pa.ScopeDenied, "assistant_capability")
	}
	return c, nil
}

func (a *AssistantAuthority) checkCurrent(ctx context.Context, actor pa.AssistantExecutionActor, op pa.ActorOperation) (AssistantCurrent, error) {
	c, err := a.o.Current(ctx, actor.Fence.Key)
	if err != nil {
		return c, err
	}
	if err = pa.CheckActor(actor, c.Fence, op, a.o.Clock()); err != nil {
		return c, err
	}
	// Execution revocation does not revoke an independently issued historical
	// reader. A mixed dispatch/read credential retains execution checks and
	// cannot silently downgrade itself after revocation or feature disable.
	if err := checkCurrentState(c, op == pa.DispatchWork || slices.Contains(actor.Operations, pa.DispatchWork)); err != nil {
		return c, err
	}
	if turnID, _ := actor.TurnBinding(); turnID != "" && turnID != c.ActiveTurnID {
		return c, assistantFailure(pa.StaleVersion, "active_turn")
	}
	return c, nil
}

// CurrentWriter is the source's current view of a Bot that starts work now,
// under the same checks a dispatch credential is held to, for a caller the
// daemon itself resolved to that Bot (a running Bot agent's CLI command).
func (a *AssistantAuthority) CurrentWriter(ctx context.Context, key pa.BotKey) (AssistantCurrent, error) {
	if a == nil || a.o.Current == nil {
		return AssistantCurrent{}, assistantFailure(pa.Disabled, "assistant_authority")
	}
	c, err := a.o.Current(ctx, key)
	if err != nil {
		return c, err
	}
	if c.Fence.Key != key {
		return c, assistantFailure(pa.ScopeDenied, "bot")
	}
	return c, checkCurrentState(c, true)
}

func checkCurrentState(c AssistantCurrent, write bool) error {
	var err error
	if c.BindingRevoked && write {
		return assistantFailure(pa.Revoked, "binding")
	}
	if c.Source.MachineID != c.Fence.Key.MachineID {
		return assistantFailure(pa.ScopeDenied, "source")
	}
	if err = pa.CheckSource(c.Source, write); err != nil {
		return err
	}
	if err = pa.ValidateTarget(pa.ProjectSelection{MachineID: c.Fence.Project.MachineID, ProjectID: c.Fence.Project.ProjectID}, c.Project); err != nil {
		return err
	}
	if c.Project.Scope != c.Fence.Project {
		return assistantFailure(pa.ScopeDenied, "canonical_project")
	}
	if write {
		if err = c.Feature.CheckWrite(); err != nil {
			return err
		}
		// Whether this turn may start work is decided at dispatch admission
		// (checkAssistantRequest). Reading, messaging and closing work the
		// Bot already dispatched need no worktree ability.
		if c.ActiveTurnID == "" {
			return assistantFailure(pa.StaleVersion, "active_turn")
		}
	}
	return nil
}

// AssistantTaskID derives an opaque stable UUID from the command identity,
// excluding content hash: reusing a key for different content must conflict.
// Call this only with a server-authenticated command. It grants no access.
func AssistantTaskID(command pa.Command) string {
	body, _ := json.Marshal([]string{command.Key.MachineID, command.Key.BotID, string(command.Operation), command.IdempotencyKey})
	digest := sha256.Sum256(body)
	digest[6] = (digest[6] & 0x0f) | 0x50
	digest[8] = (digest[8] & 0x3f) | 0x80
	s := hex.EncodeToString(digest[:16])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

// AssistantRequestHash covers effect-bearing arguments independently from a
// caller's claimed ContentHash; credentials and expiry are not persisted.
func AssistantRequestHash(q pa.WorkRequest) string {
	body, _ := json.Marshal(struct {
		Command       pa.Command
		Fence         pa.Fence
		TurnID, Brief string
		Claims        []string
		Title         string          `json:",omitempty"`
		TargetProject pa.ProjectScope `json:"target_project,omitzero"`
		// Omitted when empty so receipts written before personas keep their hash.
		Persona              string `json:",omitempty"`
		BoardItemID          string `json:"board_item_id,omitempty"`
		ContinueOnCompletion bool   `json:"continue_on_completion,omitempty"`
		// Omitted when empty so receipts written before dispatch rules keep their hash.
		Choice pa.DispatchChoice `json:"choice,omitzero"`
		// Omitted when the actor owns the work, so earlier receipts keep their hash.
		OwnerFence  pa.Fence `json:"owner_fence,omitzero"`
		OwnerTurnID string   `json:"owner_turn_id,omitempty"`
	}{q.Command, q.Actor.Fence, q.TurnID, q.Brief, q.Claims, q.Title, q.TargetProject, q.Persona, q.BoardItemID, q.ContinueOnCompletion, q.Choice, q.OwnerFence, q.OwnerTurnID})
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}
