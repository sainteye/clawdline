package orchestrator

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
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
	// PeerRootAllowed is proven by the host from the active worker turn's local exchange chain.
	PeerRootAllowed bool
	// RoomPersonAuthority is rechecked by the source host against the room
	// entry that assigned this member turn.
	RoomTurn            bool
	RoomPersonAuthority bool
}

// ownsAssistantWork reports whether the verified actor may read, message or
// close work this owner dispatched. Ordinary work is reachable by any Bot in
// the same Project on the same machine; peer-origin work is scoped strictly to
// the Bot that dispatched it (its main chat and, when dispatched from a private
// thread worker, that worker). Another Project or another machine never may.
func ownsAssistantWork(owner *AssistantOwner, actor pa.AssistantExecutionActor) bool {
	if owner == nil {
		return false
	}
	o, a := owner.Fence, actor.Fence
	if o.Key.MachineID == "" || o.Key.MachineID != a.Key.MachineID || o.Project != a.Project {
		return false
	}
	if owner.isPeerOrigin() {
		return a.Key == o.Key || (owner.Command.Key.BotID != "" && a.Key == owner.Command.Key)
	}
	return true
}

func (o *AssistantOwner) isPeerOrigin() bool {
	if o == nil {
		return false
	}
	return o.PeerOrigin || o.PeerDispatch != (pa.PeerDispatchAttribution{}) ||
		strings.HasPrefix(o.TurnID, "peer-dispatch-") ||
		(o.Command.Key.BotID != "" && o.Command.Key != o.Fence.Key)
}

func rootAssistantOwner(owner *RootBotOwner) *AssistantOwner {
	if owner == nil {
		return nil
	}
	return &AssistantOwner{
		Fence:        owner.Fence,
		BotName:      owner.BotName,
		TurnID:       owner.TurnID,
		Command:      owner.Command,
		PeerDispatch: owner.PeerDispatch,
		PeerOrigin:   owner.PeerOrigin,
	}
}

// ownsAssistantCancel restricts destructive work cancellation to the exact
// owning BotKey on the same machine and Project (matching CLI cancel rules).
func ownsAssistantCancel(owner *AssistantOwner, actor pa.AssistantExecutionActor) bool {
	if owner == nil {
		return false
	}
	o, a := owner.Fence, actor.Fence
	return o.Key.MachineID != "" && o.Key == a.Key && o.Project == a.Project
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

func (a *AssistantAuthority) verify(ctx context.Context, actor pa.AssistantExecutionActor, op pa.ActorOperation) (AssistantCurrent, error) {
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

// currentWriter is the source's current view of a Bot that starts work now,
// under the same checks a dispatch credential is held to, for a caller the
// daemon itself resolved to that Bot (a running Bot agent's CLI command).
func (a *AssistantAuthority) currentWriter(ctx context.Context, key pa.BotKey) (AssistantCurrent, error) {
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

// AssistantOwner contains only public provenance. It grants no execution or
// Board authority. The credential is deliberately absent from Record and Brief.
type AssistantOwner struct {
	Fence                pa.Fence                   `json:"fence"`
	BotName              string                     `json:"bot_name,omitempty"`
	BotAppearance        pa.Appearance              `json:"bot_appearance,omitzero"`
	TurnID               string                     `json:"turn_id"`
	Command              pa.Command                 `json:"command"`
	RequestHash          string                     `json:"request_hash"`
	TargetProject        pa.ProjectScope            `json:"target_project,omitzero"`
	Persona              string                     `json:"persona,omitempty"`
	ContinueOnCompletion bool                       `json:"continue_on_completion,omitempty"`
	AutoClose            *bool                      `json:"auto_close,omitempty"`
	PeerDispatch         pa.PeerDispatchAttribution `json:"peer_dispatch,omitzero"`
	PeerOrigin           bool                       `json:"peer_origin,omitempty"`
}

type assistantAdmission struct {
	record             Record
	actor              pa.AssistantExecutionActor
	request            pa.WorkRequest
	returnOnAcceptance bool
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

// recheckAssistantTurn verifies live ownership at the durable write boundary.
func (b *Broker) recheckAssistantTurn(ctx context.Context, actor pa.AssistantExecutionActor) error {
	if id, _ := actor.TurnBinding(); id == "" {
		return nil
	}
	_, err := b.AssistantAuthority.verify(ctx, actor, pa.DispatchWork)
	return err
}

func (b *Broker) checkAssistantRequest(ctx context.Context, q pa.WorkRequest) (AssistantCurrent, error) {
	c, err := b.AssistantAuthority.verify(ctx, q.Actor, pa.DispatchWork)
	if err != nil {
		return c, err
	}
	if err = pa.CheckWorkRequest(q, c.Fence, b.AssistantAuthority.o.Clock()); err != nil {
		return c, err
	}
	if q.TurnID != c.ActiveTurnID {
		return c, assistantFailure(pa.StaleVersion, "work_turn")
	}
	if q.OwnerTurnID != "" || q.OwnerFence != (pa.Fence{}) {
		// Only a private thread worker hands its work to the main chat the
		// host resolved for it, and only inside that Project: another
		// Project still needs the person's own turn and its card.
		owner := c.WorkOwner
		if owner.Key.BotID == "" || q.OwnerTurnID == "" || q.OwnerFence.Key != owner.Key || q.OwnerFence.Project != owner.Project ||
			q.OwnerFence.ConversationID != owner.ConversationID || q.TargetProject != (pa.ProjectScope{}) {
			return c, assistantFailure(pa.ScopeDenied, "work_owner")
		}
	}
	if _, err = admitPersona(assistantPersona(q)); err != nil {
		return c, assistantFailure(pa.Invalid, "persona")
	}
	// The source fence owns the receipt. Resolve the destination separately
	// for each admission check, including the check before durable creation.
	if target := q.TargetProject; target != (pa.ProjectScope{}) {
		if !c.ProjectDispatchAllowed && !(c.ProjectDispatchAskable && slices.Contains(c.ApprovedProjects, target.ProjectID)) || b.AssistantAuthority.o.ResolveProject == nil {
			return c, assistantFailure(pa.ScopeDenied, "dispatch_project")
		}
		selection := pa.ProjectSelection{MachineID: target.MachineID, ProjectID: target.ProjectID}
		destination, err := b.AssistantAuthority.o.ResolveProject(ctx, selection)
		if err != nil {
			return c, err
		}
		if err = pa.ValidateTarget(selection, destination); err != nil {
			return c, err
		}
		if destination.Scope != target {
			return c, assistantFailure(pa.StaleVersion, "dispatch_project")
		}
		c.Project = destination
	} else if !c.DispatchAllowed || c.Fence.Project.Kind != pa.RepositoryProject {
		return c, assistantFailure(pa.ScopeDenied, "dispatch_policy")
	}
	if q.RequireKind {
		if err := pa.RequireDispatchKind(c.SharedSettings, c.Project.Scope.ProjectID, q.Choice); err != nil {
			return c, err
		}
	}
	resolved, err := pa.ResolveDispatch(c.SharedSettings, c.DispatchAgents, c.Project.Scope.ProjectID, c.Assistant, q.Choice)
	if err != nil {
		return c, err
	}
	c.Resolved = resolved
	c.Assistant = resolved.Assistant
	// Refused before the Bridge writes its preparation receipt, naming what
	// the assistant offers, so the Bot can correct the choice in one step.
	if available, refused := b.modelNotOffered(c.Assistant, resolved.Model); refused {
		return c, &pa.Failure{Code: pa.Invalid, Field: "model_not_offered", Allowed: strings.Join(available, ", ")}
	}
	if q.BoardItemID != "" {
		if !IsTaskID(q.BoardItemID) {
			return c, assistantFailure(pa.Invalid, "board_item_id")
		}
		item, err := b.Store.WorkV2Item(ctx, q.BoardItemID)
		if err != nil || item.ProjectID != c.Project.Scope.ProjectID || item.ProjectPath != c.Project.Directory {
			return c, assistantFailure(pa.ScopeDenied, "board_item_id")
		}
	}
	claims, err := admitClaims(q.Claims)
	if err != nil {
		return c, assistantFailure(pa.ScopeDenied, "claims")
	}
	for _, claim := range claims {
		// Exact relative files only. Ordinary broker callers retain their
		// existing path contract; a Bot cannot request directories or globs.
		if claim != filepath.ToSlash(filepath.Clean(claim)) || claim == "." || strings.ContainsAny(claim, "\\*?[]:") || filepath.IsAbs(claim) || !c.AnyProjectFile && !slices.Contains(c.AllowedClaims, claim) {
			return c, assistantFailure(pa.ScopeDenied, "claims")
		}
		// Reject existing symlink components, including symlinked directories.
		// New files are allowed only beneath a real in-repository ancestor.
		root, e := filepath.EvalSymlinks(c.Project.Directory)
		if e != nil {
			return c, assistantFailure(pa.ScopeDenied, "project_directory")
		}
		info, e := os.Stat(filepath.Join(root, filepath.FromSlash(claim)))
		if e == nil && info.IsDir() || e != nil && !errors.Is(e, os.ErrNotExist) {
			return c, assistantFailure(pa.ScopeDenied, "claims_file")
		}
		for path := filepath.Join(root, filepath.FromSlash(claim)); path != root; path = filepath.Dir(path) {
			resolved, e := filepath.EvalSymlinks(path)
			if e == nil && resolved != path {
				return c, assistantFailure(pa.ScopeDenied, "claims_symlink")
			}
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				return c, assistantFailure(pa.ScopeDenied, "claims_symlink")
			}
		}
	}
	return c, b.recheckAssistantTurn(ctx, q.Actor)
}

// assistantPersona hands a Bot's persona to the same admitPersona every other
// dispatch uses, so the broker's catalog is the only list of valid ids.
func assistantPersona(q pa.WorkRequest) json.RawMessage {
	if q.Persona == "" {
		return nil
	}
	raw, _ := json.Marshal(q.Persona)
	return raw
}

func assistantTaskTitle(q pa.WorkRequest) string {
	if q.Title != "" {
		return strings.TrimSpace(q.Title)
	}

	// Older callers supplied only a brief. Use its opening line when it can
	// serve as a task title, and keep the full brief in the worker instructions.
	line, _, _ := strings.Cut(strings.TrimSpace(q.Brief), "\n")
	title := strings.TrimSpace(truncate(strings.TrimSpace(line), titleLimit))
	if pa.ValidateWorkTitle(title) == nil {
		return title
	}
	return "Complete the scoped Bot request"
}

// DispatchAssistant is the only Bot dispatch door. It prepares an in-memory
// validated draft, then enters Dispatch's existing claims/capacity/quota/
// worktree/durable-before-spawn pipeline. No Session or user run is fabricated.
func (b *Broker) DispatchAssistant(ctx context.Context, q pa.WorkRequest) (Dispatched, error) {
	return b.dispatchAssistant(ctx, q, false)
}

// AcceptAssistant returns after the Bot task and its checkout intent are durable.
func (b *Broker) AcceptAssistant(ctx context.Context, q pa.WorkRequest) (Dispatched, error) {
	return b.dispatchAssistant(ctx, q, true)
}

func (b *Broker) dispatchAssistant(ctx context.Context, q pa.WorkRequest, returnOnAcceptance bool) (Dispatched, error) {
	if q.Choice.Mode != "" {
		// A Root never silently becomes a child: DispatchAssistantRoot owns it.
		return Dispatched{}, assistantFailure(pa.Invalid, "dispatch_mode")
	}
	c, err := b.checkAssistantRequest(ctx, q)
	if err != nil {
		return Dispatched{}, err
	}
	ctx, done := q.Actor.WorkContext(ctx)
	defer done()
	if b.AssistantWorkChanged == nil || q.ContinueOnCompletion && b.AssistantWorkCompleted == nil {
		return Dispatched{}, assistantFailure(pa.Disabled, "work_result_sink")
	}
	id := AssistantTaskID(q.Command)
	protocol := Protocol
	d := draft{Protocol: &protocol, TaskID: id, Kind: "implementation", Assistant: c.Assistant, ProjectDir: c.Project.Directory,
		Title: assistantTaskTitle(q), Instructions: q.Brief, Claims: &q.Claims, Isolation: IsolationWorktree, Persona: assistantPersona(q), Model: c.Resolved.Model}
	if c.Resolved.Effort != "" {
		d.ReasoningEffort, _ = json.Marshal(c.Resolved.Effort)
	}
	r, err := b.admitAssistant(id, d)
	if err != nil {
		return Dispatched{}, err
	}
	r.WorkID = q.BoardItemID
	ownerFence, ownerTurn := q.Owner()
	r.AssistantOwner = &AssistantOwner{Fence: ownerFence, BotName: c.BotName, TurnID: ownerTurn, Command: q.Command, RequestHash: AssistantRequestHash(q), TargetProject: q.TargetProject, Persona: q.Persona, ContinueOnCompletion: q.ContinueOnCompletion, AutoClose: q.Choice.AutoClose, PeerDispatch: q.PeerDispatch, PeerOrigin: q.PeerOrigin}
	if b.AssistantWorkCompleted != nil && b.assistantContinuationEnabled() {
		r.AssistantReview = &AssistantReview{Round: 1}
	}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		r.AssistantOwner.BotAppearance = c.BotAppearance
	}
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		return Dispatched{}, err
	}
	inv, err := b.ReadInventory(ctx, c.Project.Directory, nil)
	if err != nil {
		return Dispatched{}, err
	}
	return b.Dispatch(ctx, DispatchRequest{TaskID: id, Secret: hex.EncodeToString(secret), Generation: inv.Generation, Offered: true, assistant: &assistantAdmission{record: r, actor: q.Actor, request: q, returnOnAcceptance: returnOnAcceptance}})
}

// DispatchAssistantRoot is dispatch_work's mode "root": the same source
// authority as DispatchAssistant, then the ordinary Root Assignment door. The
// Root has no secret, timeout, result, parent or landing obligation; the Bot
// is recorded as who opened it. The request id derives from the Bot's command,
// so a retry replays the Root Assignment receipt and never opens twice.
func (b *Broker) DispatchAssistantRoot(ctx context.Context, q pa.WorkRequest) (RootAssignment, bool, error) {
	return b.dispatchAssistantRoot(ctx, q, false)
}

// AcceptAssistantRoot returns after the assignment and its receipt are durable.
func (b *Broker) AcceptAssistantRoot(ctx context.Context, q pa.WorkRequest) (RootAssignment, bool, error) {
	return b.dispatchAssistantRoot(ctx, q, true)
}

func (b *Broker) dispatchAssistantRoot(ctx context.Context, q pa.WorkRequest, returnOnAcceptance bool) (RootAssignment, bool, error) {
	if q.Choice.Mode != pa.DispatchModeRoot {
		return RootAssignment{}, false, assistantFailure(pa.Invalid, "dispatch_mode")
	}
	c, err := b.checkAssistantRequest(ctx, q)
	if err != nil {
		return RootAssignment{}, false, err
	}
	ctx, done := q.Actor.WorkContext(ctx)
	defer done()
	if q.ContinueOnCompletion {
		return RootAssignment{}, false, assistantFailure(pa.ScopeDenied, "dispatch_mode")
	}
	if c.WorkOwner.Key.BotID != "" && (!c.PeerRootAllowed || q.OwnerTurnID == "") ||
		c.RoomTurn && !c.RoomPersonAuthority {
		return RootAssignment{}, false, assistantFailure(pa.ScopeDenied, "dispatch_root_origin")
	}
	title := assistantTaskTitle(q)
	ownerFence, ownerTurn := q.Owner()
	owner := &RootBotOwner{Fence: ownerFence, TurnID: ownerTurn, Command: q.Command, RequestHash: AssistantRequestHash(q),
		BotName: c.BotName, BoardItemID: q.BoardItemID, AutoClose: q.Choice.AutoClose, PeerDispatch: q.PeerDispatch, PeerOrigin: q.PeerOrigin}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		owner.BotAppearance = c.BotAppearance
	}
	req := RootAssignmentRequest{RequestID: AssistantTaskID(q.Command), Assistant: c.Assistant, Model: c.Resolved.Model, ReasoningEffort: c.Resolved.Effort,
		ProjectDir: c.Project.Directory, Label: title, Persona: q.Persona, Assignment: assistantRootAssignment(q, title, c.BotName), BotOwner: owner, assistantActor: &q.Actor, returnOnAcceptance: returnOnAcceptance}
	a, replayed, err := b.OpenRootAssignment(ctx, req.RequestID, req)
	if err != nil {
		var r Refusal
		if errors.As(err, &r) && r.Code == "request_conflict" {
			return RootAssignment{}, false, assistantFailure(pa.IdempotencyConflict, "work_command")
		}
		return RootAssignment{}, false, err
	}
	return a, replayed, nil
}

// AssistantDispatchReceipt reads the child task or Root Assignment for a
// dispatch command's derived ID. The Root receipt maps it to the assignment ID.
func (b *Broker) AssistantDispatchReceipt(ctx context.Context, actor pa.AssistantExecutionActor, id string) (AssistantWorkSnapshot, RootAssignment, error) {
	if _, err := b.AssistantAuthority.verify(ctx, actor, pa.ReadWork); err != nil {
		return AssistantWorkSnapshot{}, RootAssignment{}, err
	}
	snapshot, err := b.assistantTaskStatus(ctx, actor, id)
	if !isNotFound(err) {
		return snapshot, RootAssignment{}, err
	}
	a, err := b.assistantRootByRequest(ctx, actor, id)
	return AssistantWorkSnapshot{}, a, err
}

func (b *Broker) assistantRootByRequest(ctx context.Context, actor pa.AssistantExecutionActor, id string) (RootAssignment, error) {
	claim, err := b.Store.LookupReceipt(ctx, store.ReceiptKey{Scope: ScopeRootAssignments, Actor: "machine", Key: id})
	if err != nil {
		return RootAssignment{}, storeError(err)
	}
	if claim.Outcome == store.ReceiptMissing {
		return RootAssignment{}, refuse(http.StatusNotFound, "not_found", "No Root Assignment receipt named that.")
	}
	if claim.Outcome != store.ReceiptReplay || claim.Answer.Status != http.StatusOK {
		return RootAssignment{}, assistantFailure(pa.OutcomeUnknown, "root_receipt")
	}
	var answer struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(claim.Answer.Body, &answer) != nil || !IsTaskID(answer.ID) {
		return RootAssignment{}, assistantFailure(pa.OutcomeUnknown, "root_receipt")
	}
	return b.assistantRootStatus(ctx, actor, answer.ID)
}

func (b *Broker) AssistantRootStatus(ctx context.Context, actor pa.AssistantExecutionActor, id string) (RootAssignment, error) {
	if _, err := b.AssistantAuthority.verify(ctx, actor, pa.ReadWork); err != nil {
		return RootAssignment{}, err
	}
	return b.assistantRootStatus(ctx, actor, id)
}

func (b *Broker) assistantRootStatus(ctx context.Context, actor pa.AssistantExecutionActor, id string) (RootAssignment, error) {
	a, err := b.RootAssignmentByID(ctx, id)
	if err != nil {
		return RootAssignment{}, err
	}
	owner := a.BotOwner
	if owner == nil || owner.Fence.Project != actor.Fence.Project ||
		(owner.Fence.Key != actor.Fence.Key && owner.Command.Key != actor.Fence.Key) {
		return RootAssignment{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	return a, nil
}

// assistantRootAssignment fills the five Root Assignment sections from a Bot's
// dispatch. Claims are scope notes for a Root, not a lease.
func assistantRootAssignment(q pa.WorkRequest, title, bot string) Assignment {
	if bot == "" {
		bot = "the Bot"
	}
	constraints := "Follow this repository's instruction files and the ordinary Root rules."
	if len(q.Claims) != 0 {
		constraints += "\nFiles named by " + bot + ": " + strings.Join(q.Claims, ", ")
	}
	var refs []string
	if q.BoardItemID != "" {
		refs = append(refs, "Board item: "+q.BoardItemID)
	}
	references := "None beyond the scope."
	if len(refs) != 0 {
		references = strings.Join(refs, "\n")
	}
	return Assignment{Objective: title, Scope: q.Brief, Constraints: constraints, RelevantReferences: references,
		Acceptance: "What the scope asks for, verified. Then run `clawdline session report --summary \"...\" --close ready` (add `--landed-commit <full SHA>` if you landed commits on main, or use `--close keep --close-reason <text>` only if this Session must stay open); that receipt tells " + bot + "."}
}

// ValidateAssistantWork checks the private source authority before the Bridge
// writes its preparation receipt. Dispatch rechecks immediately before create.
func (b *Broker) ValidateAssistantWork(ctx context.Context, q pa.WorkRequest) error {
	_, err := b.checkAssistantRequest(ctx, q)
	if err == nil && (b.AssistantWorkChanged == nil || q.ContinueOnCompletion && b.AssistantWorkCompleted == nil) {
		return assistantFailure(pa.Disabled, "work_result_sink")
	}
	return err
}

func sameAssistantOwner(a, b *AssistantOwner) bool {
	// The display name and appearance are recorded at first admission and
	// play no part in deciding whether a retry belongs to the same owner.
	return a != nil && b != nil && a.Fence == b.Fence && a.TurnID == b.TurnID &&
		a.Command == b.Command && a.RequestHash == b.RequestHash && a.TargetProject == b.TargetProject
}

// AssistantWorkSnapshot is a sanitized source-owned projection. Task-only work
// has no Board route; TaskID is a read key, never an invented navigation URL.
type AssistantWorkSnapshot struct {
	Owner  AssistantOwner
	Link   pa.WorkLink
	Result string
	// LastAttempt is set by the outbox when its retry window has ended, so
	// a transient refusal of this attempt is final.
	LastAttempt bool
}

// AssistantWorkSnapshotOf projects a broker-owned record, never client JSON.
// A record without an AssistantOwner has no Bot projection.
func AssistantWorkSnapshotOf(r Record) AssistantWorkSnapshot {
	if r.AssistantOwner == nil {
		return AssistantWorkSnapshot{}
	}
	s := AssistantWorkSnapshot{Owner: *r.AssistantOwner, Link: pa.WorkLink{
		ID: r.ID, TaskID: r.ID, Fence: r.AssistantOwner.Fence, TurnID: r.AssistantOwner.TurnID,
		BoardItemID: r.WorkID, AutoClose: r.AssistantOwner.AutoClose, State: pa.WorkUnknown, Title: r.Title,
		Agent: r.Assistant, Model: r.Model, Effort: r.ReasoningEffort,
		TargetProjectID: r.AssistantOwner.TargetProject.ProjectID,
	}}
	if r.ChildTerminalID != "" && r.ChildConversationID != "" {
		s.Link.WorkerTerminal, s.Link.WorkerSession = r.ChildTerminalID, r.ChildConversationID
	}
	if r.State == StateSuccess && r.Worktree != nil && r.Worktree.Head != r.Worktree.Base {
		s.Link.DeliveryCommit = r.Worktree.Head
	}
	if r.ProjectDir != "" {
		s.Link.Project = filepath.Base(r.ProjectDir)
	}
	if !r.SpawnedAt.IsZero() {
		s.Link.StartedAt = r.SpawnedAt.UTC()
	}
	if r.State.Terminal() && !r.FinishedAt.IsZero() {
		s.Link.FinishedAt = r.FinishedAt.UTC()
	}
	switch r.State {
	case StateQueued, StateSpawning:
		s.Link.State = pa.WorkAccepted
		if r.State == StateSpawning && !r.AwaitingDialogSince.IsZero() {
			// The briefing waits for the person to answer the worker's dialog.
			s.Link.State = pa.WorkWaitingForPerson
		}
	case StateBriefed:
		s.Link.State = pa.WorkExecuting
		if r.awaitingDispatcher() && r.AssistantReview.Pending == "" {
			s.Link.State = pa.WorkAwaitingDispatcher
			s.Link.ReviewDeadline = r.assistantReviewDeadline().UTC()
		}
	case StateSuccess:
		s.Link.State = pa.WorkCompleted
	case StateFailure, StateCancelled, StateSpawnFailed:
		s.Link.State = pa.WorkFailed
	}
	s.Link.FailureReason = SpawnFailureReason(&r)
	if r.Landing != nil {
		s.Link.Landing, s.Link.LandingNote = string(r.Landing.State), r.Landing.Note
	}
	if r.Landing != nil && (r.Landing.State == LandingLanded || r.Landing.State == LandingIncorporated) {
		s.Link.State, s.Link.LandingCommit = pa.WorkLanded, r.Landing.Commit
		s.Link.LandingTarget = r.Landing.Target
	}
	if r.State.Terminal() {
		s.Link.ResultMessageID = "work-result-" + r.ID
		s.Result = r.Verdict
		if r.Result != nil {
			s.Result = r.Result.Summary
		}
		if s.Result == "" {
			s.Result = fmt.Sprintf("%s", r.State)
		}
	}
	if r.AssistantReview != nil {
		s.Link.ContinuationEnabled = true
		s.Link.ReviewEndReason = r.AssistantReview.EndReason
		s.Link.DeliveryUnknown = r.AssistantReview.DeliveryUnknown
		if r.State == StateTimeout {
			s.Link.State = pa.WorkFailed
		}
		if r.Result != nil {
			s.Link.ReportRound = r.Result.ReportRound
			s.Link.ReportStatus = r.Result.Status
			s.Link.ResultMessageID = fmt.Sprintf("work-result-%s-report-%d", r.ID, r.Result.ReportRound)
			s.Result = r.Result.Summary
			if s.Result == "" {
				s.Result = r.Result.Status
			}
			if s.Link.State == pa.WorkAwaitingDispatcher && r.Worktree != nil && r.Worktree.Head != r.Worktree.Base {
				s.Link.DeliveryCommit = r.Worktree.Head
			}
		}
	}
	if r.Result != nil {
		s.Link.Close = r.Result.CloseDecision()
		s.Link.CloseBlocker = WorkAutoCloseChildBlocker(r)
		s.Link.ReportFiles = workReportFilesMeta(r.Result.ReportFiles)
	}
	if r.State == StateFailure && r.botWorker() && r.Stalled() {
		s.Link.ReviewEndReason = assistantWorkStalled
	}
	if r.State.Terminal() && r.botWorker() {
		if r.Result != nil && r.Verdict != "" {
			s.Link.ResultMessageID = "work-result-" + r.ID + "-end"
			s.Result = r.Verdict
		}
		if r.Preservation != nil {
			s.Link.DeliveryCommit = r.Preservation.Commit
			s.Link.ResultMessageID = "work-result-" + r.ID + "-end"
			note := r.Preservation.summary()
			s.Result = note + "\n\n" + truncate(s.Result, pa.MaxMessageBytes-len(note)-2)
		}
	}
	return s
}

// AssistantStatus reads history for this Bot/Project/conversation, independent
// of the historical execution generation. The supplied actor must itself be
// current. It never creates, resumes, respawns or lands a task.
func (b *Broker) AssistantStatus(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (AssistantWorkSnapshot, error) {
	if _, err := b.AssistantAuthority.verify(ctx, actor, pa.ReadWork); err != nil {
		return AssistantWorkSnapshot{}, err
	}
	return b.assistantTaskStatus(ctx, actor, taskID)
}

func (b *Broker) assistantTaskStatus(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (AssistantWorkSnapshot, error) {
	if !IsTaskID(taskID) {
		return AssistantWorkSnapshot{}, assistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Record(ctx, taskID)
	if err != nil {
		return AssistantWorkSnapshot{}, err
	}
	if !ownsAssistantWork(r.AssistantOwner, actor) {
		return AssistantWorkSnapshot{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	return AssistantWorkSnapshotOf(r), nil
}

// ReadAssistantWorkReportFile reads one UTF-8 report file explicitly attached
// by the worker to taskID (child task or Bot-opened Root) from daemon storage.
// Arbitrary paths or unattached files are refused.
func (b *Broker) ReadAssistantWorkReportFile(ctx context.Context, actor pa.AssistantExecutionActor, taskID, name string) (pa.WorkReportFileContent, error) {
	if _, err := b.AssistantAuthority.verify(ctx, actor, pa.ReadWork); err != nil {
		return pa.WorkReportFileContent{}, err
	}
	if !IsTaskID(taskID) {
		return pa.WorkReportFileContent{}, assistantFailure(pa.Invalid, "task_id")
	}
	if !session.ValidateReportFileName(name) {
		return pa.WorkReportFileContent{}, assistantFailure(pa.Invalid, "report_file")
	}
	var relDir string
	var attached []session.ReportFile
	r, _, err := b.Record(ctx, taskID)
	if err == nil {
		if !ownsAssistantWork(r.AssistantOwner, actor) {
			return pa.WorkReportFileContent{}, assistantFailure(pa.ScopeDenied, "work_owner")
		}
		relDir = filepath.Join("tasks", r.ID)
		if r.Result != nil {
			attached = r.Result.ReportFiles
		}
	} else if isNotFound(err) {
		a, rootErr := b.assistantRootStatus(ctx, actor, taskID)
		if rootErr != nil {
			return pa.WorkReportFileContent{}, rootErr
		}
		relDir = filepath.Join("roots", a.ID)
		if a.BotOwner != nil {
			attached = a.BotOwner.DeliveryReportFiles
		}
	} else {
		return pa.WorkReportFileContent{}, err
	}
	read, err := session.ReadPersistedReportFileIn(b.reportFilesRoot(), relDir, attached, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pa.WorkReportFileContent{}, assistantFailure(pa.NotFound, "report_file")
		}
		return pa.WorkReportFileContent{}, assistantFailure(pa.Invalid, "report_file")
	}
	return pa.WorkReportFileContent{
		TaskID:  taskID,
		Name:    read.Name,
		Bytes:   read.Bytes,
		SHA256:  read.SHA256,
		Content: read.Content,
	}, nil
}

func (b *Broker) publishAssistantWork(ctx context.Context, r Record) {
	if r.AssistantOwner != nil && b.AssistantWorkChanged != nil {
		// A failed sink never rewrites broker facts. Status is the durable
		// pull/recovery path; the host must surface sink failures separately.
		if err := b.AssistantWorkChanged(ctx, AssistantWorkSnapshotOf(r)); err != nil {
			log.Printf("broker: Bot work projection pending for task %s; reconcile through Status", r.ID)
		}
	}
}

// ObserveAssistantWorkSession reads the current live state and scrubbed recent
// output of a child task or Bot-opened Root owned by actor. It never mutates,
// resumes or wakes the target Session.
func (b *Broker) ObserveAssistantWorkSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (*pa.WorkSessionObservation, error) {
	if _, err := b.AssistantAuthority.verify(ctx, actor, pa.ReadWork); err != nil {
		return nil, err
	}
	if !IsTaskID(taskID) {
		return nil, assistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Record(ctx, taskID)
	if err == nil {
		if !ownsAssistantWork(r.AssistantOwner, actor) {
			return nil, assistantFailure(pa.ScopeDenied, "work_owner")
		}
		return b.observeChildWorkSession(ctx, r), nil
	}
	if !isNotFound(err) {
		return nil, err
	}
	a, rootErr := b.RootAssignmentByID(ctx, taskID)
	if rootErr != nil {
		return nil, rootErr
	}
	if !ownsAssistantWork(rootAssistantOwner(a.BotOwner), actor) {
		return nil, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	return b.observeRootWorkSession(ctx, a), nil
}

func (b *Broker) observeChildWorkSession(ctx context.Context, r Record) *pa.WorkSessionObservation {
	obs := &pa.WorkSessionObservation{
		State:            "offline",
		WaitingForPerson: !r.AwaitingDialogSince.IsZero(),
	}
	if r.AssistantReview != nil {
		obs.DeliveryUnknown = r.AssistantReview.DeliveryUnknown
		if !r.State.Terminal() {
			obs.ExpectedReportRound = r.expectedReportRound()
		}
	}
	if r.ChildTerminalID == "" || (b.Live == nil && b.Reading == nil) {
		if r.State == StateQueued || r.State == StateSpawning {
			obs.State = "unknown"
		}
		return obs
	}
	rd := b.read(ctx)
	s, ok := rd.session(r.ChildTerminalID)
	matched := ok && ((r.ChildConversationID == "" && s.IsAssistant()) || sameAssistantWorkSession(r, s))
	if !matched {
		if !rd.sourceComplete(r.ChildBackend) {
			obs.State = "unknown"
		}
		return obs
	}
	b.fillWorkSessionObservation(obs, s)
	return obs
}

func (b *Broker) observeRootWorkSession(ctx context.Context, a RootAssignment) *pa.WorkSessionObservation {
	obs := &pa.WorkSessionObservation{
		State:            "offline",
		WaitingForPerson: a.AwaitingDialogSince != 0,
	}
	if a.Executor == nil || a.Executor.TerminalID == "" || (b.Live == nil && b.Reading == nil) {
		if a.State == AssignmentAccepted || a.State == AssignmentTerminalOpened {
			obs.State = "unknown"
		}
		return obs
	}
	rd := b.read(ctx)
	s, ok := rd.session(a.Executor.TerminalID)
	if !ok || !RootExecutorMatches(a, s) {
		if !rd.sourceComplete(a.Executor.Backend) {
			obs.State = "unknown"
		}
		return obs
	}
	b.fillWorkSessionObservation(obs, s)
	return obs
}

func (b *Broker) fillWorkSessionObservation(obs *pa.WorkSessionObservation, s session.Session) {
	if s.State != "" {
		obs.State = string(s.State)
	} else {
		obs.State = string(session.StateUnknown)
	}
	if s.Observation.Freshness != "" {
		obs.Freshness = string(s.Observation.Freshness)
	}
	if !s.Observation.ObservedAt.IsZero() {
		obs.ObservedAt = s.Observation.ObservedAt.UTC()
	}
	if s.State == session.StateWaiting || s.Menu != nil {
		obs.WaitingForPerson = true
	}
	if s.Activity.Known() {
		obs.LastActivityAt = s.Activity.At.UTC()
		if s.State == session.StateIdle {
			if d := b.now().Sub(s.Activity.At); d > 0 {
				obs.IdleSeconds = int64(d / time.Second)
			}
		}
	}
	if b.WorkSessionTail != nil {
		obs.LastOutput = b.WorkSessionTail(s)
	}
}
