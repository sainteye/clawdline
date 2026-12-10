package projectassistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// WorkBrokerLedger reads task records for work bridge sync and reminders.
type WorkBrokerLedger interface {
	Record(ctx context.Context, id string) (brokerstate.Record, string, error)
}

// WorkBrokerCoordination reads root assignments for work bridge projections.
type WorkBrokerCoordination interface {
	RootAssignmentByID(ctx context.Context, id string) (model.RootAssignment, error)
}

// WorkBrokerBots checks the currently attached assistant authority.
type WorkBrokerBots interface {
	CurrentAssistantAuthority() *botsvc.AssistantAuthority
}

// WorkBrokerActions is the narrow assistant work-dispatch and control surface on Broker.
type WorkBrokerActions interface {
	ValidateAssistantWork(ctx context.Context, q pa.WorkRequest) error
	AssistantDispatchReceipt(ctx context.Context, actor pa.AssistantExecutionActor, id string) (botsvc.AssistantWorkSnapshot, model.RootAssignment, error)
	AcceptAssistantRoot(ctx context.Context, q pa.WorkRequest) (model.RootAssignment, bool, error)
	AcceptAssistant(ctx context.Context, q pa.WorkRequest) (dispatchsvc.Dispatched, error)
	ResolveRootOpener(ctx context.Context, a model.RootAssignment) (model.RootAssignment, error)
	RootConversationMatches(ctx context.Context, a model.RootAssignment, conversationID string) bool
	AssistantStatus(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (botsvc.AssistantWorkSnapshot, error)
	AssistantRootStatus(ctx context.Context, actor pa.AssistantExecutionActor, id string) (model.RootAssignment, error)
	ObserveAssistantWorkSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (*pa.WorkSessionObservation, error)
	ReadAssistantWorkReportFile(ctx context.Context, actor pa.AssistantExecutionActor, taskID, name string) (pa.WorkReportFileContent, error)
	AssistantMessageWork(ctx context.Context, actor pa.AssistantExecutionActor, taskID, text, key string) (outboxsvc.Relayed, error)
	AssistantCloseWork(ctx context.Context, actor pa.AssistantExecutionActor, id string, round int) (pa.WorkLink, error)
	AssistantCancelWork(ctx context.Context, actor pa.AssistantExecutionActor, id, reason, key string) (pa.WorkLink, error)
}

// WorkBrokerPort scopes BrokerWorkBridge to the exact broker surfaces it uses.
type WorkBrokerPort struct {
	Ledger       WorkBrokerLedger
	Coordination WorkBrokerCoordination
	Bots         WorkBrokerBots
	Actions      WorkBrokerActions
	Events       func() brokerstate.BrokerEventRepository
}

type WorkBridgeOptions struct {
	Repository Repository
	Broker     *WorkBrokerPort
	// Authority may be supplied when the caller builds the bridge before
	// atomically attaching authority and bridge to Broker.
	Authority *botsvc.AssistantAuthority
	Clock     func() time.Time
	// LockProjection shares an active Bot's mutation lock for chat writes.
	LockProjection  func(pa.BotKey) func()
	ProductLanguage func() string
}

// BrokerWorkBridge owns only preparation receipts and source projections. The
// broker owns task admission/effects; Runtime owns the original command receipt.
type BrokerWorkBridge struct {
	o WorkBridgeOptions
	// Held only while looking up an admission or a projection lock.
	mu          sync.Mutex
	preparing   map[string]string
	projections map[pa.BotKey]*workProjectionLock
}

type workProjectionLock struct {
	mu   sync.Mutex
	refs int
}

func (b *BrokerWorkBridge) lockProjection(key pa.BotKey) func() {
	unlock := func() {}
	if b.o.LockProjection != nil {
		unlock = b.o.LockProjection(key)
	}
	b.mu.Lock()
	p := b.projections[key]
	if p == nil {
		p = &workProjectionLock{}
		b.projections[key] = p
	}
	p.refs++
	b.mu.Unlock()
	p.mu.Lock()
	return func() {
		p.mu.Unlock()
		b.mu.Lock()
		p.refs--
		if p.refs == 0 {
			delete(b.projections, key)
		}
		b.mu.Unlock()
		unlock()
	}
}

var _ WorkBridge = (*BrokerWorkBridge)(nil)

func bridgeFailure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

func NewWorkBridge(o WorkBridgeOptions) (*BrokerWorkBridge, error) {
	if o.Repository == nil || o.Broker == nil || o.Broker.Ledger == nil || o.Broker.Coordination == nil || o.Broker.Actions == nil ||
		(o.Authority == nil && (o.Broker.Bots == nil || o.Broker.Bots.CurrentAssistantAuthority() == nil)) || o.Clock == nil {
		return nil, bridgeFailure(pa.Invalid, "work_bridge")
	}
	return &BrokerWorkBridge{o: o, preparing: make(map[string]string), projections: make(map[pa.BotKey]*workProjectionLock)}, nil
}

func bridgeCommand(key pa.BotKey, id string, payload any) pa.Command {
	body, _ := json.Marshal(payload)
	digest := sha256.Sum256(body)
	return pa.Command{Key: key, Operation: pa.DispatchOperation, IdempotencyKey: id, ContentHash: hex.EncodeToString(digest[:])}
}

func bridgeTaskMissing(err error) bool {
	var refusal model.Refusal
	return errors.As(err, &refusal) && refusal.Status == http.StatusNotFound && refusal.Code == "not_found"
}

// Keep broker diagnostics at their owner boundary. Assistant transports carry
// the stable assistant code and retry metadata, rather than raw English copy.
func bridgeBrokerFailure(err error) error {
	var refusal model.Refusal
	if errors.As(err, &refusal) && refusal.Status == http.StatusTooManyRequests && refusal.Code == "over_capacity" {
		retry, _ := refusal.Extra["retry_after"].(int)
		return &pa.Failure{Code: pa.CapacityFull, Field: "work_dispatch", RetryAfterSeconds: int64(retry)}
	}
	return err
}

func (b *BrokerWorkBridge) commit(ctx context.Context, bot pa.Bot, m Mutation) (pa.Receipt, error) {
	m.ExpectedVersion = bot.Version
	bot.Version++
	bot.UpdatedAt = b.o.Clock()
	m.Bot = &bot
	m.Receipt.Command = m.Command
	m.Receipt.ID = m.Command.IdempotencyKey
	for i := range m.Events {
		m.Events[i].Version = pa.ContractVersion
		m.Events[i].ID = m.Command.IdempotencyKey + "-event-" + m.Events[i].ID
		m.Events[i].At = b.o.Clock()
	}
	return b.o.Repository.Commit(ctx, m)
}

func (b *BrokerWorkBridge) Dispatch(ctx context.Context, q pa.WorkRequest) (pa.WorkLink, error) {
	if err := b.o.Broker.Actions.ValidateAssistantWork(ctx, q); err != nil {
		return pa.WorkLink{}, bridgeBrokerFailure(err)
	}
	id := botsvc.AssistantTaskID(q.Command)
	hash := botsvc.AssistantRequestHash(q)
	b.mu.Lock()
	prior, inProgress := b.preparing[id]
	if !inProgress {
		b.preparing[id] = hash
	}
	b.mu.Unlock()
	if inProgress {
		if prior != hash {
			return pa.WorkLink{}, bridgeFailure(pa.IdempotencyConflict, "work_command")
		}
		return pa.WorkLink{}, bridgeFailure(pa.OutcomeUnknown, "work_preparing")
	}
	defer func() {
		b.mu.Lock()
		delete(b.preparing, id)
		b.mu.Unlock()
	}()
	// Recover prior acceptances before considering a new launch, across both modes.
	snapshot, root, err := b.o.Broker.Actions.AssistantDispatchReceipt(ctx, q.Actor, id)
	switch {
	case err == nil && root.BotOwner != nil:
		if root.BotOwner.Command != q.Command || root.BotOwner.RequestHash != hash {
			return pa.WorkLink{}, bridgeFailure(pa.IdempotencyConflict, "work_command")
		}
		link, err := b.syncRootOpening(ctx, root.ID)
		return dispatchProjectionResult(botsvc.AssistantRootLink(root), link, err)
	case err == nil:
		if snapshot.Owner.Command != q.Command || snapshot.Owner.RequestHash != hash {
			return pa.WorkLink{}, bridgeFailure(pa.IdempotencyConflict, "work_command")
		}
		synced, err := b.syncSnapshot(ctx, snapshot)
		return dispatchProjectionResult(snapshot.Link, synced.Link, err)
	case !bridgeTaskMissing(err):
		return pa.WorkLink{}, err
	}
	prepare := bridgeCommand(q.Command.Key, "bridge-prepare-"+id, hash)
	failed := bridgeCommand(q.Command.Key, "bridge-failed-"+id, hash)
	if err := b.prepareDispatch(ctx, q, prepare, failed, id); err != nil {
		return pa.WorkLink{}, err
	}

	if q.Choice.Mode == pa.DispatchModeRoot {
		root, _, err := b.o.Broker.Actions.AcceptAssistantRoot(ctx, q)
		if err != nil {
			return pa.WorkLink{}, b.recordDispatchFailure(ctx, q, failed, id, err)
		}
		link, err := b.syncRootOpening(ctx, root.ID)
		return dispatchProjectionResult(botsvc.AssistantRootLink(root), link, err)
	}
	accepted, err := b.o.Broker.Actions.AcceptAssistant(ctx, q)
	if err != nil {
		return pa.WorkLink{}, b.recordDispatchFailure(ctx, q, failed, id, err)
	}
	snapshot = orchestrator.AssistantWorkSnapshotOf(accepted.Record)
	synced, syncErr := b.syncSnapshot(ctx, snapshot)
	return dispatchProjectionResult(snapshot.Link, synced.Link, syncErr)
}

// Preparation and refusal are immutable receipts, separate from Engine's
// original command. The broker row always wins over either.
func (b *BrokerWorkBridge) prepareDispatch(ctx context.Context, q pa.WorkRequest, prepare, failed pa.Command, id string) error {
	prior, err := b.o.Repository.Receipt(ctx, prepare)
	if err != nil {
		return err
	}
	if prior != nil {
		refused, err := b.o.Repository.Receipt(ctx, failed)
		if err != nil {
			return err
		}
		if refused != nil {
			return bridgeFailure(pa.ScopeDenied, "work_admission_failed")
		}
		return bridgeFailure(pa.OutcomeUnknown, "work_preparation")
	}
	return b.writeDispatchReceipt(ctx, q, prepare, pa.EffectUnknown, id)
}

func (b *BrokerWorkBridge) writeDispatchReceipt(ctx context.Context, q pa.WorkRequest, cmd pa.Command, state pa.EffectState, id string) error {
	unlock := b.lockProjection(q.Command.Key)
	defer unlock()
	bot, err := b.o.Repository.Bot(ctx, q.Command.Key)
	if err != nil {
		return err
	}
	if bot.Project != q.Actor.Fence.Project || bot.ConversationID != q.Actor.Fence.ConversationID {
		return bridgeFailure(pa.ScopeDenied, "work_bot")
	}
	_, err = b.commit(ctx, bot, Mutation{Command: cmd, Receipt: pa.Receipt{State: state, ResourceID: id}})
	return err
}

func (b *BrokerWorkBridge) recordDispatchFailure(ctx context.Context, q pa.WorkRequest, cmd pa.Command, id string, cause error) error {
	// The accepting broker entry points only return errors before the opening
	// starts. Keep an unreadable admission unknown; a refusal or a cancelled
	// pre-admission operation can settle once the broker has returned.
	var refusal model.Refusal
	if ctx.Err() != nil || errors.As(cause, &refusal) && refusal.Status < http.StatusInternalServerError || pa.Code(cause) != pa.OutcomeUnknown {
		outcome, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(capacity.MaximumBotCleanupMilliseconds)*time.Millisecond)
		defer cancel()
		if err := b.writeDispatchReceipt(outcome, q, cmd, pa.EffectFailed, id); err != nil {
			return errors.Join(bridgeBrokerFailure(cause), err)
		}
	}
	if ctx.Err() != nil {
		return bridgeFailure(pa.OutcomeUnknown, "work_admission")
	}
	return bridgeBrokerFailure(cause)
}

func dispatchProjectionResult(accepted, projected pa.WorkLink, err error) (pa.WorkLink, error) {
	if err != nil {
		return accepted, &pa.Failure{Code: pa.OutcomeUnknown, Field: "work_not_persisted", TaskID: accepted.TaskID}
	}
	return projected, nil
}

// SyncRootOpening refreshes a Bot's chat after the detached opening attempt.
func (b *BrokerWorkBridge) SyncRootOpening(ctx context.Context, id string) error {
	_, err := b.syncRootOpening(ctx, id)
	return err
}

func (b *BrokerWorkBridge) syncRootOpening(ctx context.Context, id string) (pa.WorkLink, error) {
	a, err := b.o.Broker.Coordination.RootAssignmentByID(ctx, id)
	if err != nil {
		return pa.WorkLink{}, err
	}
	if a.BotOwner == nil {
		return pa.WorkLink{}, bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	a, err = b.o.Broker.Actions.ResolveRootOpener(ctx, a)
	if err != nil {
		return pa.WorkLink{}, err
	}
	unlock := b.lockProjection(a.BotOwner.Fence.Key)
	a, err = b.o.Broker.Coordination.RootAssignmentByID(ctx, id)
	if err != nil {
		unlock()
		return pa.WorkLink{}, err
	}
	if a.BotOwner == nil {
		unlock()
		return pa.WorkLink{}, bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	// Terminal Roots (delivered, closed, or failed) use shared terminal
	// reconciliation so missing result messages are recovered or cleared safely,
	// stale WorkUnknown upgrades to WorkCompleted, and non-owner mirrors settle.
	if a.BotOwner.DeliveredAt > 0 || a.Closure != nil || a.State == model.AssignmentFailed {
		unlock()
		return b.syncRootTerminalLink(ctx, a)
	}
	export, err := b.o.Repository.Export(ctx, a.BotOwner.Fence.Key)
	if err != nil {
		unlock()
		return pa.WorkLink{}, err
	}
	for _, prev := range export.WorkLinks {
		if prev.ID == id && isTerminalWorkState(prev.State) {
			unlock()
			return prev, nil
		}
	}
	link := botsvc.AssistantRootLink(a)
	err = b.persistExportLink(ctx, export, a.BotOwner.Fence, link, "", peerRootProjection(a))
	unlock()
	return link, err
}

// SyncRootDelivery marks a Bot-opened Root delivered in the Bot's chat, with
// the Root's report as its result message, so the ordinary completion turn
// can quote it. It is the host's AssistantRootDelivered step, never a route.
func (b *BrokerWorkBridge) SyncRootDelivery(ctx context.Context, d botsvc.AssistantRootDelivery) (pa.WorkLink, error) {
	a, err := b.o.Broker.Coordination.RootAssignmentByID(ctx, d.AssignmentID)
	if err != nil {
		return pa.WorkLink{}, err
	}
	if a.BotOwner == nil || a.BotOwner.Fence != d.Owner.Fence || a.BotOwner.Command != d.Owner.Command {
		return pa.WorkLink{}, bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	link := botsvc.RootDeliveryLink(botsvc.AssistantRootLink(a), d.ID, session.EffectiveReportClose(d.Close), d.ReportFiles...)
	link.State = pa.WorkCompleted
	if link.AutoClose != nil && !*link.AutoClose && session.ReportCloseAllowsCheck(link.Close) {
		link.CloseBlocker = "work_auto_close_disabled"
	}
	link.FinishedAt = d.At.UTC()
	result := strings.TrimSpace(d.Summary)
	if result == "" {
		result = productcopy.Format(b.productLanguage(), "bot.work.delivered", nil)
	}
	unlock := b.lockProjection(a.BotOwner.Fence.Key)
	err = b.persistLink(ctx, a.BotOwner.Fence, link, result, peerRootProjection(a))
	unlock()
	if err != nil {
		return link, err
	}
	if err := b.settleOtherRootHolders(ctx, a, link); err != nil {
		return link, err
	}
	return link, nil
}

// SyncWorkCloseBlocked appends a receipt-backed notice in the original Bot
// conversation. Rechecking the same blocker does not queue a new model turn.
func (b *BrokerWorkBridge) SyncWorkCloseBlocked(ctx context.Context, d botsvc.WorkCloseBlocked) error {
	link := d.Link
	unlock := b.lockProjection(link.Fence.Key)
	defer unlock()
	export, err := b.o.Repository.Export(ctx, link.Fence.Key)
	if err != nil {
		return err
	}
	if export.Bot.Project != link.Fence.Project || export.Conversation.ID != link.Fence.ConversationID {
		return bridgeFailure(pa.ScopeDenied, "work_projection")
	}
	command := bridgeCommand(link.Fence.Key, "bridge-work-close-blocked-"+d.ID, d)
	conversation := export.Conversation
	conversation.LastMessageSeq++
	message := pa.Message{ID: "work-close-blocked-" + d.ID, Fence: link.Fence, TurnID: link.TurnID,
		Seq: conversation.LastMessageSeq, Kind: pa.WorkMessage, At: d.At,
		Work: &pa.WorkEvent{TaskID: link.TaskID, Kind: pa.WorkEventCloseBlocked, Title: link.Title, Round: link.ReportRound,
			State: link.State, CloseBlocker: d.Code, Close: link.Close},
		Text: productcopy.Format(b.productLanguage(), "bot.work.close_notice", map[string]string{"id": link.TaskID, "task": fmt.Sprintf("%q", link.TaskID), "code": d.Code})}
	for _, old := range export.Messages {
		if old.ID == message.ID {
			return nil
		}
	}
	_, err = b.commit(ctx, export.Bot, Mutation{Command: command, Conversation: &conversation, Messages: []pa.Message{message},
		Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: message.ID},
		Events:  []pa.Event{{ID: "close-blocked", Fence: message.Fence, Kind: pa.MessageCreated, Message: &message}},
	})
	return err
}

func (b *BrokerWorkBridge) productLanguage() string {
	if b.o.ProductLanguage != nil {
		return b.o.ProductLanguage()
	}
	return "en"
}

func isTerminalWorkState(state pa.WorkState) bool {
	return state == pa.WorkCompleted || state == pa.WorkLanded || state == pa.WorkFailed || state == pa.WorkUnknown
}

// SyncRootClosure settles a Bot-opened Root's WorkLink when the Root closes
// without a delivery report (or failed to open), without posting a delivery
// result message or waking a review turn. Already delivered links are kept.
func (b *BrokerWorkBridge) SyncRootClosure(ctx context.Context, c botsvc.AssistantRootClosure) error {
	a, err := b.o.Broker.Coordination.RootAssignmentByID(ctx, c.AssignmentID)
	if err != nil {
		return err
	}
	if a.BotOwner == nil || a.BotOwner.Fence != c.Owner.Fence || a.BotOwner.Command != c.Owner.Command {
		return bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	if a.BotOwner.DeliveredAt != 0 {
		return nil
	}
	if a.Closure == nil && a.State != model.AssignmentFailed {
		return nil
	}
	return b.syncRootTerminal(ctx, a)
}

// ReconcileRoot repairs a Bot-opened Root WorkLink stuck in an active state
// after the Root closed, failed, or already recorded delivery. It never wakes
// a review turn and preserves existing delivered/landed projections.
func (b *BrokerWorkBridge) ReconcileRoot(ctx context.Context, assignmentID string) error {
	a, err := b.o.Broker.Coordination.RootAssignmentByID(ctx, assignmentID)
	if err != nil {
		return err
	}
	if a.BotOwner == nil {
		return nil
	}
	if a.BotOwner.DeliveredAt == 0 && a.Closure == nil && a.State != model.AssignmentFailed {
		return nil
	}
	return b.syncRootTerminal(ctx, a)
}

func (b *BrokerWorkBridge) syncRootTerminal(ctx context.Context, a model.RootAssignment) error {
	_, err := b.syncRootTerminalLink(ctx, a)
	return err
}

func (b *BrokerWorkBridge) syncRootTerminalLink(ctx context.Context, a model.RootAssignment) (pa.WorkLink, error) {
	template := botsvc.AssistantRootLink(a)
	ownerLink, ownerErr := b.syncOwnerRootTerminal(ctx, a)
	mirrorErr := b.settleOtherRootHolders(ctx, a, template)
	if ownerErr != nil {
		// If the owner Bot aggregate was deleted, still settle any remaining
		// mirrored holders and treat the vanished owner as already cleared.
		if pa.Code(ownerErr) == pa.NotFound {
			return template, mirrorErr
		}
		return ownerLink, errors.Join(ownerErr, mirrorErr)
	}
	return ownerLink, mirrorErr
}

func (b *BrokerWorkBridge) syncOwnerRootTerminal(ctx context.Context, a model.RootAssignment) (pa.WorkLink, error) {
	unlock := b.lockProjection(a.BotOwner.Fence.Key)
	defer unlock()
	export, err := b.o.Repository.Export(ctx, a.BotOwner.Fence.Key)
	if err != nil {
		return pa.WorkLink{}, err
	}
	var previous *pa.WorkLink
	for i := range export.WorkLinks {
		if export.WorkLinks[i].ID == a.ID {
			previous = &export.WorkLinks[i]
			break
		}
	}
	if previous != nil && (previous.State == pa.WorkCompleted || previous.State == pa.WorkLanded) {
		return *previous, nil
	}
	link := botsvc.AssistantRootLink(a)
	result := ""
	if a.BotOwner.DeliveredAt > 0 {
		if previous != nil {
			link.Landing = previous.Landing
			link.LandingNote = previous.LandingNote
		}
		hasResultMessage := false
		for _, m := range export.Messages {
			if m.ID == link.ResultMessageID {
				hasResultMessage = true
				break
			}
		}
		if !hasResultMessage {
			if summary, at := b.rootDeliveryReceipt(ctx, a); summary != "" {
				result = summary
				if !at.IsZero() {
					link.FinishedAt = at.UTC()
				}
			} else if a.BotOwner.DeliverySummary != "" {
				result = strings.TrimSpace(a.BotOwner.DeliverySummary)
			} else {
				link.ResultMessageID = ""
			}
		}
	}
	return link, b.persistExportLink(ctx, export, a.BotOwner.Fence, link, result, peerRootProjection(a))
}

// settleOtherRootHolders settles any non-owner Bot on the same machine that
// still holds a projected WorkLink for a terminal Root Assignment (such as a
// main-chat peer-dispatch link left behind after ResolveRootOpener transferred
// ownership to the opening thread). Each holder keeps its own Fence and TurnID,
// receives no delivery result message, and settles completed links as
// nothing_to_land so its active-work strip clears completely.
func (b *BrokerWorkBridge) settleOtherRootHolders(ctx context.Context, a model.RootAssignment, template pa.WorkLink) error {
	lookup, ok := b.o.Repository.(WorkLinkLookupRepository)
	if !ok || a.BotOwner == nil || !isTerminalWorkState(template.State) {
		return nil
	}
	machine := a.BotOwner.Fence.Key.MachineID
	var errs error
	after := ""
	for {
		holders, err := lookup.WorkLinkHolders(ctx, machine, a.ID, after)
		if err != nil {
			return errors.Join(errs, err)
		}
		for _, holder := range holders {
			if holder != a.BotOwner.Fence.Key {
				if err := b.settleNonOwnerRootLink(ctx, holder, a.ID, template); err != nil {
					errs = errors.Join(errs, err)
				}
			}
		}
		if len(holders) < pa.MaxPageRows {
			break
		}
		next := holders[len(holders)-1].BotID
		if next <= after {
			break
		}
		after = next
	}
	return errs
}

func (b *BrokerWorkBridge) settleNonOwnerRootLink(ctx context.Context, holder pa.BotKey, assignmentID string, template pa.WorkLink) error {
	unlock := b.lockProjection(holder)
	defer unlock()
	export, err := b.o.Repository.Export(ctx, holder)
	if err != nil {
		if pa.Code(err) == pa.NotFound {
			return nil
		}
		return err
	}
	var previous *pa.WorkLink
	for i := range export.WorkLinks {
		if export.WorkLinks[i].ID == assignmentID {
			previous = &export.WorkLinks[i]
			break
		}
	}
	if previous == nil {
		return nil
	}
	if isTerminalWorkState(previous.State) && !previous.Unsettled() &&
		!(previous.State == pa.WorkUnknown && template.State == pa.WorkCompleted) {
		return nil
	}
	link := *previous
	if !isTerminalWorkState(link.State) || (link.State == pa.WorkUnknown && template.State == pa.WorkCompleted) {
		link.State = template.State
	}
	if link.State == pa.WorkCompleted {
		if !pa.SettledLanding(link.Landing) {
			link.Landing = "nothing_to_land"
		}
		if template.RootReportID != "" {
			link.RootReportID = template.RootReportID
		}
		if template.Close != (session.ReportClose{}) {
			link.Close = template.Close
		}
	}
	if link.State == pa.WorkFailed {
		if link.FailureReason == "" {
			link.FailureReason = template.FailureReason
		}
		if link.Landing == "pending" {
			link.Landing = "abandoned"
		}
	}
	if !template.FinishedAt.IsZero() && (link.FinishedAt.IsZero() || template.State == pa.WorkCompleted) {
		link.FinishedAt = template.FinishedAt
	}
	if link.WorkerTerminal == "" {
		link.WorkerTerminal = template.WorkerTerminal
	}
	if link.Agent == "" {
		link.Agent = template.Agent
	}
	if link.Model == "" {
		link.Model = template.Model
	}
	if link.Effort == "" {
		link.Effort = template.Effort
	}
	if link.StartedAt.IsZero() {
		link.StartedAt = template.StartedAt
	}
	if err := b.persistExportLink(ctx, export, link.Fence, link, "", nil); err != nil {
		if pa.Code(err) == pa.NotFound {
			return nil
		}
		return err
	}
	return nil
}

func (b *BrokerWorkBridge) rootDeliveryReceipt(ctx context.Context, a model.RootAssignment) (string, time.Time) {
	if b.o.Broker == nil || b.o.Broker.Events == nil || a.Executor == nil || a.Executor.TerminalID == "" {
		return "", time.Time{}
	}
	eventStore := b.o.Broker.Events()
	if eventStore == nil {
		return "", time.Time{}
	}
	events, err := eventStore.LatestEvents(ctx, "session.delivered", []string{a.Executor.TerminalID})
	if err != nil {
		return "", time.Time{}
	}
	event, ok := events[a.Executor.TerminalID]
	if !ok {
		return "", time.Time{}
	}
	var receipt struct {
		ID           string `json:"id"`
		Conversation string `json:"conversation"`
		Summary      string `json:"summary"`
		At           int64  `json:"at"`
	}
	if json.Unmarshal(event.Payload, &receipt) != nil {
		return "", time.Time{}
	}
	if receipt.At < a.Executor.OpenedAt {
		return "", time.Time{}
	}
	if a.BotOwner != nil && a.BotOwner.DeliveryID != "" && receipt.ID != a.BotOwner.DeliveryID {
		return "", time.Time{}
	}
	if a.BotOwner != nil && a.BotOwner.DeliveredAt > 0 && receipt.At > a.BotOwner.DeliveredAt {
		return "", time.Time{}
	}
	if !b.o.Broker.Actions.RootConversationMatches(ctx, a, receipt.Conversation) {
		return "", time.Time{}
	}
	summary := strings.TrimSpace(receipt.Summary)
	if summary == "" {
		return "", time.Time{}
	}
	return summary, time.Unix(receipt.At, 0).UTC()
}

// rootDeliverySummary returns the report body that matches a.BotOwner's
// recorded DeliveryID: first the durable DeliverySummary stored beside
// DeliveryID, then the persisted ResultMessageID message in the owning Bot's
// chat, and only as a legacy fallback the verified session.delivered event.
func (b *BrokerWorkBridge) rootDeliverySummary(ctx context.Context, a model.RootAssignment, link pa.WorkLink) string {
	if a.BotOwner == nil || a.BotOwner.DeliveredAt == 0 {
		return ""
	}
	if s := strings.TrimSpace(a.BotOwner.DeliverySummary); s != "" {
		return s
	}
	if link.ResultMessageID != "" {
		if export, err := b.o.Repository.Export(ctx, a.BotOwner.Fence.Key); err == nil {
			for _, m := range export.Messages {
				if m.ID == link.ResultMessageID && strings.TrimSpace(m.Text) != "" {
					return strings.TrimSpace(m.Text)
				}
			}
		}
	}
	summary, _ := b.rootDeliveryReceipt(ctx, a)
	return summary
}

func (b *BrokerWorkBridge) Status(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (pa.WorkLink, error) {
	snapshot, err := b.o.Broker.Actions.AssistantStatus(ctx, actor, taskID)
	if bridgeTaskMissing(err) {
		root, rootErr := b.o.Broker.Actions.AssistantRootStatus(ctx, actor, taskID)
		if rootErr != nil {
			return pa.WorkLink{}, rootErr
		}
		link, syncErr := b.syncRootOpening(ctx, root.ID)
		if syncErr != nil && projectionOwnerMoved(syncErr) {
			return botsvc.AssistantRootLink(root), nil
		}
		return link, syncErr
	}
	if err != nil {
		return pa.WorkLink{}, err
	}
	synced, err := b.syncSnapshot(ctx, snapshot)
	if err != nil {
		if projectionOwnerMoved(err) {
			return snapshot.Link, nil
		}
		return pa.WorkLink{}, err
	}
	return synced.Link, nil
}

// StatusWithSession returns the synchronized WorkLink, report body, and a
// best-effort live read-only snapshot of the attached work Session. Both
// task_id and idempotency_key lookups share the same post-authorization
// reconciliation so a persistent projection failure never hides broker facts
// from one lookup while showing them on the other.
func (b *BrokerWorkBridge) StatusWithSession(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (WorkStatusView, error) {
	snapshot, err := b.o.Broker.Actions.AssistantStatus(ctx, actor, taskID)
	if bridgeTaskMissing(err) {
		root, rootErr := b.o.Broker.Actions.AssistantRootStatus(ctx, actor, taskID)
		if rootErr != nil {
			return WorkStatusView{}, rootErr
		}
		return b.readRootStatusView(ctx, actor, root), nil
	}
	if err != nil {
		return WorkStatusView{}, err
	}
	return b.readChildStatusView(ctx, actor, snapshot), nil
}

func (b *BrokerWorkBridge) readChildStatusView(ctx context.Context, actor pa.AssistantExecutionActor, snapshot botsvc.AssistantWorkSnapshot) WorkStatusView {
	link, report := snapshot.Link, snapshot.Result
	projectionPending := false
	synced, err := b.syncSnapshot(ctx, snapshot)
	if err == nil {
		link, report = synced.Link, synced.Result
	} else if !projectionOwnerMoved(err) {
		projectionPending = true
	}
	view := WorkStatusView{WorkLink: link, Report: report, ProjectionPending: projectionPending}
	if obs, obsErr := b.o.Broker.Actions.ObserveAssistantWorkSession(ctx, actor, link.TaskID); obsErr == nil {
		view.Session = obs
	}
	return view
}

func (b *BrokerWorkBridge) readRootStatusView(ctx context.Context, actor pa.AssistantExecutionActor, root model.RootAssignment) WorkStatusView {
	link := botsvc.AssistantRootLink(root)
	projectionPending := false
	synced, err := b.syncRootOpening(ctx, root.ID)
	if err == nil {
		link = synced
	} else if !projectionOwnerMoved(err) {
		projectionPending = true
	}
	view := WorkStatusView{
		WorkLink:          link,
		Report:            b.rootDeliverySummary(ctx, root, link),
		ProjectionPending: projectionPending,
	}
	if obs, obsErr := b.o.Broker.Actions.ObserveAssistantWorkSession(ctx, actor, link.TaskID); obsErr == nil {
		view.Session = obs
	}
	return view
}

// ReadReportFile returns one UTF-8 report file explicitly attached by the
// worker to taskID from daemon storage.
func (b *BrokerWorkBridge) ReadReportFile(ctx context.Context, actor pa.AssistantExecutionActor, taskID, name string) (pa.WorkReportFileContent, error) {
	return b.o.Broker.Actions.ReadAssistantWorkReportFile(ctx, actor, taskID, name)
}

// Sync is the host-only Broker.AssistantWorkChanged callback, never a client
// route. It re-reads broker provenance and current state before writing. A
// failed transaction leaves the broker facts queryable through Status.
func (b *BrokerWorkBridge) Sync(ctx context.Context, snapshot botsvc.AssistantWorkSnapshot) error {
	_, err := b.syncSnapshot(ctx, snapshot)
	return err
}

func (b *BrokerWorkBridge) syncSnapshot(ctx context.Context, snapshot botsvc.AssistantWorkSnapshot) (botsvc.AssistantWorkSnapshot, error) {
	unlock := b.lockProjection(snapshot.Owner.Fence.Key)
	defer unlock()
	r, _, err := b.o.Broker.Ledger.Record(ctx, snapshot.Link.TaskID)
	if err != nil {
		return botsvc.AssistantWorkSnapshot{}, err
	}
	if r.AssistantOwner == nil || !sameAssistantOwner(*r.AssistantOwner, snapshot.Owner) {
		return botsvc.AssistantWorkSnapshot{}, bridgeFailure(pa.ScopeDenied, "work_snapshot")
	}
	snapshot = orchestrator.AssistantWorkSnapshotOf(r)
	return snapshot, b.persistLink(ctx, snapshot.Owner.Fence, snapshot.Link, snapshot.Result, &peerWorkProjection{r.ID, r.AssistantOwner.PeerDispatch, r.CreatedAt.UTC()})
}

func sameBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameAssistantOwner(a, b model.AssistantOwner) bool {
	if !sameBoolPtr(a.AutoClose, b.AutoClose) {
		return false
	}
	a.AutoClose, b.AutoClose = nil, nil
	return a == b
}

func sameWorkLink(a, b pa.WorkLink) bool {
	if !sameBoolPtr(a.AutoClose, b.AutoClose) ||
		!a.ReviewDeadline.Equal(b.ReviewDeadline) ||
		!a.StartedAt.Equal(b.StartedAt) ||
		!a.FinishedAt.Equal(b.FinishedAt) ||
		!slices.Equal(a.ReportFiles, b.ReportFiles) {
		return false
	}
	a.AutoClose, b.AutoClose = nil, nil
	a.ReviewDeadline, b.ReviewDeadline = time.Time{}, time.Time{}
	a.StartedAt, b.StartedAt = time.Time{}, time.Time{}
	a.FinishedAt, b.FinishedAt = time.Time{}, time.Time{}
	a.ReportFiles, b.ReportFiles = nil, nil
	return reflect.DeepEqual(a, b)
}

func projectionOwnerMoved(err error) bool {
	if pa.Code(err) == pa.NotFound {
		return true
	}
	var failure *pa.Failure
	return errors.As(err, &failure) && failure.Code == pa.ScopeDenied && failure.Field == "work_projection"
}

type peerWorkProjection struct {
	requestID   string
	attribution pa.PeerDispatchAttribution
	createdAt   time.Time
}

func peerRootProjection(a model.RootAssignment) *peerWorkProjection {
	return &peerWorkProjection{a.RequestID, a.BotOwner.PeerDispatch, time.Unix(a.CreatedAt, 0).UTC()}
}

// persistLink writes one broker-derived link, and its result message once,
// into the owning Bot's chat. Callers hold the owner's projection lock.
func (b *BrokerWorkBridge) persistLink(ctx context.Context, owner pa.Fence, link pa.WorkLink, result string, peer *peerWorkProjection) error {
	export, err := b.o.Repository.Export(ctx, owner.Key)
	if err != nil {
		return err
	}
	return b.persistExportLink(ctx, export, owner, link, result, peer)
}

func (b *BrokerWorkBridge) persistExportLink(ctx context.Context, export Export, owner pa.Fence, link pa.WorkLink, result string, peer *peerWorkProjection) error {
	link = withPeerDispatchExchange(link, export.Turns)
	if export.Bot.Project != owner.Project || export.Bot.ConversationID != owner.ConversationID {
		return bridgeFailure(pa.ScopeDenied, "work_projection")
	}
	var previous *pa.WorkLink
	for i := range export.WorkLinks {
		if export.WorkLinks[i].ID == link.ID {
			previous = &export.WorkLinks[i]
			break
		}
	}
	hasResultMessage := result == "" || link.ResultMessageID == ""
	if !hasResultMessage {
		for _, message := range export.Messages {
			if message.ID == link.ResultMessageID {
				hasResultMessage = true
				break
			}
		}
	}
	sameLink := previous != nil && sameWorkLink(*previous, link)
	if sameLink && hasResultMessage {
		return nil
	}
	command := bridgeCommand(owner.Key, "bridge-work-"+link.ID+"-"+string(link.State)+"-"+link.LandingCommit, link)
	// A later Board binding can change a link without changing its work state.
	// Include the complete canonical projection digest; identical snapshots
	// retain one receipt, while each new durable projection has its own key.
	// The key also names the link it replaces: a refused Bot follow-up
	// returns the task to the exact snapshot it had before the attempt, and
	// that return must be written rather than replay the first receipt.
	command.IdempotencyKey += "-" + command.ContentHash
	if previous != nil {
		command.IdempotencyKey += "-" + bridgeCommand(owner.Key, "", *previous).ContentHash[:16]
	}
	if sameLink && !hasResultMessage {
		command.IdempotencyKey += "-result"
	}
	m := Mutation{Command: command, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: link.ID}, WorkLinks: []pa.WorkLink{link}}
	conversation := export.Conversation
	var anchorSeq int64
	anchorMessageID := ""
	for _, turn := range export.Turns {
		if turn.ID == link.TurnID {
			anchorMessageID = turn.MessageID
			break
		}
	}
	if anchorMessageID != "" {
		for _, message := range export.Messages {
			if message.ID == anchorMessageID {
				anchorSeq = message.Seq
				break
			}
		}
	} else if peer != nil && link.TurnID == PeerDispatchNoticePrefix+peer.requestID {
		turn, message := peerDispatchNotice(export, owner, link.TurnID, link.TaskID, link.Title, peer.attribution, peer.createdAt, "", "")
		conversation.LastMessageSeq++
		anchorSeq = conversation.LastMessageSeq
		message.Seq = anchorSeq
		m.Turn = &turn
		m.Messages = append(m.Messages, message)
		m.Events = append(m.Events,
			pa.Event{ID: "peer-dispatch", Fence: owner, Kind: pa.MessageCreated, Message: &message},
			pa.Event{ID: "peer-turn", Fence: owner, Kind: pa.TurnUpdated, Turn: &turn},
		)
	}
	m.Events = append(m.Events, pa.Event{ID: "work", Fence: link.Fence, Kind: pa.WorkUpdated, Work: &link, WorkAnchorMessageSeq: anchorSeq})
	if result != "" && !hasResultMessage {
		event := pa.WorkEventFromLink(link, result)
		result = pa.WorkReportText(link, result, b.productLanguage())
		if err := pa.ValidateMessage(result); err != nil {
			return err
		}
		conversation.LastMessageSeq++
		message := pa.Message{ID: link.ResultMessageID, Fence: link.Fence, TurnID: link.TurnID, Seq: conversation.LastMessageSeq, Kind: pa.WorkMessage, Text: result, At: b.o.Clock(), Work: event}
		m.Messages = append(m.Messages, message)
		m.Events = append(m.Events, pa.Event{ID: "result", Fence: link.Fence, Kind: pa.MessageCreated, Message: &message})
	}
	if len(m.Messages) > 0 {
		m.Conversation = &conversation
	}
	_, err := b.commit(ctx, export.Bot, m)
	return err
}

// LockWorkProjection coordinates a broker chat write with an active turn's
// mutations. An inactive Bot does not need a model actor to receive a result.
func (r *Engine) LockWorkProjection(key pa.BotKey) func() {
	r.mu.Lock()
	a := r.actors[key]
	if a != nil {
		a.owner.acquireUser()
	}
	r.mu.Unlock()
	if a == nil {
		return func() {}
	}
	a.mu.Lock()
	return func() {
		a.mu.Unlock()
		r.release(a)
	}
}

func withPeerDispatchExchange(link pa.WorkLink, turns []pa.Turn) pa.WorkLink {
	for _, turn := range turns {
		if turn.ID == link.TurnID && turn.Fence == link.Fence && turn.MainPeerRequest && turn.PeerWorkID == "" {
			link.PeerExchangeID = turn.ExchangeID
			break
		}
	}
	return link
}
