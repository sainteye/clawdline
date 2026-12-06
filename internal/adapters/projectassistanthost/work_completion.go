package projectassistanthost

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The outbox may run after a failed projection or a daemon restart. Reconcile
// the result before queuing a turn that refers to it. A Bot whose work review
// setting is off only publishes the result unless the dispatch asked for the
// turn explicitly.
func (h *Host) completeWork(ctx context.Context, completion orchestrator.AssistantWorkSnapshot) error {
	if err := h.bridge.Sync(ctx, completion); err != nil {
		return err
	}
	return h.completeLink(ctx, completion.Link, completion.Owner.ContinueOnCompletion, completion.LastAttempt)
}

// completeLink queues the review turn for a persisted link, unless the Bot's
// work review setting is off and the dispatch did not ask for one.
func (h *Host) completeLink(ctx context.Context, link pa.WorkLink, requested, lastAttempt bool) error {
	return h.completeLinkWithOptions(ctx, link, requested, lastAttempt, true)
}

// reconcileCompleteLink delivers a pending review turn during startup or
// on-demand reconciliation without appending chat refusal notices for
// historical tasks whose originating turn is already stale, revoked, or absent.
func (h *Host) reconcileCompleteLink(ctx context.Context, link pa.WorkLink, requested bool) error {
	return h.completeLinkWithOptions(ctx, link, requested, false, false)
}

func (h *Host) completeLinkWithOptions(ctx context.Context, link pa.WorkLink, requested, lastAttempt, postStaleRefusal bool) error {
	if handled, err := h.wakePeerDispatchReview(ctx, link); handled || err != nil {
		return err
	}
	key := link.Fence.Key
	if !requested {
		x, err := h.store.Export(ctx, key)
		if err != nil {
			return err
		}
		if !x.Bot.ReviewsWork() {
			return nil
		}
	}
	runtime, err := h.runtime()
	if err != nil {
		return err
	}
	feature, source, err := h.background(ctx, key, true)
	if err == nil {
		err = runtime.WakeWorkCompletion(ctx, link, feature, source)
	}
	// A refusal ends the outbox row for good. The person reads why in the
	// chat instead of finding a result nobody took over. A full Bot is
	// retried and only told on the last attempt.
	code := pa.Code(err)
	if !postStaleRefusal && (code == pa.ContextStale || code == pa.Revoked || code == pa.NotFound) {
		return nil
	}
	if err != nil && orchestrator.AssistantWorkGivenUp(orchestrator.AssistantWorkSnapshot{Link: link, LastAttempt: lastAttempt}, code) {
		if e := runtime.RefuseWorkCompletion(ctx, link, err); e != nil {
			return errors.Join(err, e)
		}
	}
	return err
}

func (h *Host) wakePeerDispatchReview(ctx context.Context, link pa.WorkLink) (bool, error) {
	peer, err := h.store.PeerDispatchReview(ctx, link)
	if err != nil || !peer {
		return peer, err
	}
	runtime, err := h.runtime()
	if err == nil {
		_, err = runtime.WakePeerDispatchReview(ctx, link)
	}
	return true, err
}

func (h *Host) syncWork(ctx context.Context, completion orchestrator.AssistantWorkSnapshot) error {
	if err := h.bridge.Sync(ctx, completion); err != nil {
		return err
	}
	_, err := h.wakePeerDispatchReview(ctx, completion.Link)
	return err
}

// rootDelivered tells the Bot that opened a Root that the Root reported
// delivery: the result lands in its chat as the Root's report, and the
// Bot's work review setting decides whether one review turn follows, as for
// any dispatched work. The broker calls this once per Root.
func (h *Host) rootDelivered(ctx context.Context, d orchestrator.AssistantRootDelivery) error {
	link, err := h.bridge.SyncRootDelivery(ctx, d)
	if err != nil {
		return err
	}
	return h.completeLink(ctx, link, false, d.LastAttempt)
}

// rootClosed settles a Bot-opened Root's WorkLink when its Session closes
// without reporting delivery. A linked peer request still needs its final reply.
func (h *Host) rootClosed(ctx context.Context, c orchestrator.AssistantRootClosure) error {
	if err := h.bridge.SyncRootClosure(ctx, c); err != nil {
		return err
	}
	_, err := h.wakePeerDispatchReview(ctx, pa.WorkLink{
		Fence: c.Owner.Fence, TurnID: c.Owner.TurnID, TaskID: c.AssignmentID, State: pa.WorkFailed,
	})
	return err
}

// hostAssistantBridge implements orchestrator.AssistantBridge for Host so all
// Bot event sinks and provenance lookups are wired onto Broker atomically.
type hostAssistantBridge struct {
	host *Host
	work *app.BrokerWorkBridge
}

func (b *hostAssistantBridge) WorkChanged(ctx context.Context, snap orchestrator.AssistantWorkSnapshot) error {
	return b.host.syncWork(ctx, snap)
}

func (b *hostAssistantBridge) WorkCompleted(ctx context.Context, snap orchestrator.AssistantWorkSnapshot) error {
	return b.host.completeWork(ctx, snap)
}

func (b *hostAssistantBridge) WorkCloseBlocked(ctx context.Context, blocked orchestrator.WorkCloseBlocked) error {
	return b.work.SyncWorkCloseBlocked(ctx, blocked)
}

func (b *hostAssistantBridge) WorkReminded(ctx context.Context, reminder orchestrator.WorkerReminder, owner orchestrator.AssistantOwner) error {
	return b.host.workerReminded(ctx, reminder, owner)
}

func (b *hostAssistantBridge) RootChanged(ctx context.Context, assignmentID string) error {
	return b.work.SyncRootOpening(ctx, assignmentID)
}

func (b *hostAssistantBridge) RootDelivered(ctx context.Context, delivery orchestrator.AssistantRootDelivery) error {
	return b.host.rootDelivered(ctx, delivery)
}

func (b *hostAssistantBridge) RootReminded(ctx context.Context, reminder orchestrator.RootReminder, owner orchestrator.RootBotOwner) error {
	return b.host.rootReminded(ctx, reminder, owner)
}

func (b *hostAssistantBridge) RootClosed(ctx context.Context, closure orchestrator.AssistantRootClosure) error {
	return b.host.rootClosed(ctx, closure)
}

func (b *hostAssistantBridge) LegacyRootOpener(ctx context.Context, owner orchestrator.RootBotOwner) (pa.Turn, error) {
	return b.host.legacyRootOpener(ctx, owner)
}

func (b *hostAssistantBridge) IsPeerOriginTurn(ctx context.Context, key pa.BotKey, turnID string) bool {
	return b.host.isPeerOriginTurn(ctx, key, turnID)
}

func (h *Host) connect() error {
	if h.bridge != nil {
		if h.o.Broker.CurrentAssistantAuthority() != h.authority || h.o.Broker.CurrentAssistantBridge() != h.brokerBridge {
			return failure(pa.ScopeDenied, "broker_owner")
		}
		return nil
	}
	if h.o.Broker.CurrentAssistantAuthority() != nil || h.o.Broker.CurrentAssistantBridge() != nil {
		return failure(pa.ScopeDenied, "broker_owner")
	}
	a, err := orchestrator.NewAssistantAuthority(orchestrator.AssistantAuthorityOptions{Current: h.current, ResolveProject: h.o.Projects.Resolve, Clock: h.o.Clock})
	if err != nil {
		return err
	}
	b, err := app.NewWorkBridge(app.WorkBridgeOptions{Repository: h.store, Broker: h.o.Broker, Authority: a, Clock: h.o.Clock, LockProjection: h.lockWorkProjection, ProductLanguage: h.productLanguage})
	if err != nil {
		return err
	}
	brokerBridge := &hostAssistantBridge{host: h, work: b}
	var discovery func(context.Context, work.DiscoveryHandoff) (string, error)
	if h.o.Discovery != nil {
		discovery = h.wakeDiscoveryHandoff
	}
	if err := h.o.Broker.AttachAssistantHost(a, brokerBridge, discovery); err != nil {
		return failure(pa.ScopeDenied, "broker_owner")
	}
	h.authority, h.bridge, h.brokerBridge = a, b, brokerBridge
	return nil
}

func (h *Host) lockWorkProjection(key pa.BotKey) func() {
	h.mu.Lock()
	r := h.engine
	h.mu.Unlock()
	if r == nil {
		return func() {}
	}
	return r.LockWorkProjection(key)
}

func (h *Host) isPeerOriginTurn(ctx context.Context, key pa.BotKey, turnID string) bool {
	if h.store == nil || key.BotID == "" || turnID == "" {
		return false
	}
	turn, err := h.store.Turn(ctx, key, turnID)
	if err != nil {
		return false
	}
	return pa.IsPeerRequest(turn.Origin) || turn.MainPeerRequest
}

// WorkReviewSettled proves that this exact work report has no pending review.
// A missing or failed review is not an approval. Reviewing can be disabled
// only when this dispatch did not itself request a review.
func (h *Host) WorkReviewSettled(ctx context.Context, link pa.WorkLink, requested bool) bool {
	x, err := h.store.Export(ctx, link.Fence.Key)
	if err != nil || x.Conversation.ID != link.Fence.ConversationID {
		return false
	}
	for _, turn := range x.Turns {
		if turn.PeerWorkID == link.TaskID {
			return turn.State == pa.TurnSucceeded
		}
	}
	peer, err := h.store.PeerDispatchReview(ctx, link)
	if err != nil || peer {
		return false
	}
	key := pa.WorkCompletionPrefix + app.WorkCompletionSuffix(link)
	for _, turn := range x.Turns {
		if turn.IdempotencyKey == key && pa.WorkCompletionTask(turn) == link.TaskID {
			return turn.State == pa.TurnSucceeded
		}
	}
	return !requested && !x.Bot.ReviewsWork()
}
