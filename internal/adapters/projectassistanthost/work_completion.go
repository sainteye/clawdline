package projectassistanthost

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The outbox may run after a failed projection or a daemon restart. Reconcile
// the result before queuing a turn that refers to it. A Bot whose work review
// setting is off only publishes the result unless the dispatch asked for the
// turn explicitly.
func completeWork(ctx context.Context, h *Host, completion botsvc.AssistantWorkSnapshot) error {
	if err := h.bridge.Sync(ctx, completion); err != nil {
		return err
	}
	return completeLink(ctx, h, completion.Link, completion.Owner.ContinueOnCompletion, completion.LastAttempt)
}

// completeLink queues the review turn for a persisted link, unless the Bot's
// work review setting is off and the dispatch did not ask for one.
func completeLink(ctx context.Context, h *Host, link pa.WorkLink, requested, lastAttempt bool) error {
	return completeLinkWithOptions(ctx, h, link, requested, lastAttempt, true)
}

// reconcileCompleteLink delivers a pending review turn during startup or
// on-demand reconciliation without appending chat refusal notices for
// historical tasks whose originating turn is already stale, revoked, or absent.
func reconcileCompleteLink(ctx context.Context, h *Host, link pa.WorkLink, requested bool) error {
	return completeLinkWithOptions(ctx, h, link, requested, false, false)
}

func completeLinkWithOptions(ctx context.Context, h *Host, link pa.WorkLink, requested, lastAttempt, postStaleRefusal bool) error {
	if handled, err := wakePeerDispatchReview(ctx, h, link); handled || err != nil {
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
	if err != nil && botsvc.AssistantWorkGivenUp(botsvc.AssistantWorkSnapshot{Link: link, LastAttempt: lastAttempt}, code) {
		if e := runtime.RefuseWorkCompletion(ctx, link, err); e != nil {
			return errors.Join(err, e)
		}
	}
	return err
}

func wakePeerDispatchReview(ctx context.Context, h *Host, link pa.WorkLink) (bool, error) {
	peer, err := h.store.PeerDispatchReview(ctx, link)
	if err != nil || !peer {
		return peer, err
	}
	runtime, err := h.runtime()
	if err == nil {
		_, err = runtime.Collaboration.WakePeerDispatchReview(ctx, link)
	}
	return true, err
}

func syncWork(ctx context.Context, h *Host, completion botsvc.AssistantWorkSnapshot) error {
	if err := h.bridge.Sync(ctx, completion); err != nil {
		return err
	}
	_, err := wakePeerDispatchReview(ctx, h, completion.Link)
	return err
}

// rootDelivered tells the Bot that opened a Root that the Root reported
// delivery: the result lands in its chat as the Root's report, and the
// Bot's work review setting decides whether one review turn follows, as for
// any dispatched work. The broker calls this once per Root.
func rootDelivered(ctx context.Context, h *Host, d botsvc.AssistantRootDelivery) error {
	link, err := h.bridge.SyncRootDelivery(ctx, d)
	if err != nil {
		return err
	}
	return completeLink(ctx, h, link, false, d.LastAttempt)
}

// rootClosed settles a Bot-opened Root's WorkLink when its Session closes
// without reporting delivery. A linked peer request still needs its final reply.
func rootClosed(ctx context.Context, h *Host, c botsvc.AssistantRootClosure) error {
	if err := h.bridge.SyncRootClosure(ctx, c); err != nil {
		return err
	}
	_, err := wakePeerDispatchReview(ctx, h, pa.WorkLink{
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

func (b *hostAssistantBridge) WorkChanged(ctx context.Context, snap botsvc.AssistantWorkSnapshot) error {
	return syncWork(ctx, b.host, snap)
}

func (b *hostAssistantBridge) WorkCompleted(ctx context.Context, snap botsvc.AssistantWorkSnapshot) error {
	return completeWork(ctx, b.host, snap)
}

func (b *hostAssistantBridge) WorkCloseBlocked(ctx context.Context, blocked botsvc.WorkCloseBlocked) error {
	return b.work.SyncWorkCloseBlocked(ctx, blocked)
}

func (b *hostAssistantBridge) WorkReminded(ctx context.Context, reminder botsvc.WorkerReminder, owner model.AssistantOwner) error {
	return b.host.workerReminded(ctx, reminder, owner)
}

func (b *hostAssistantBridge) RootChanged(ctx context.Context, assignmentID string) error {
	return b.work.SyncRootOpening(ctx, assignmentID)
}

func (b *hostAssistantBridge) RootDelivered(ctx context.Context, delivery botsvc.AssistantRootDelivery) error {
	return rootDelivered(ctx, b.host, delivery)
}

func (b *hostAssistantBridge) RootReminded(ctx context.Context, reminder botsvc.RootReminder, owner model.RootBotOwner) error {
	return b.host.rootReminded(ctx, reminder, owner)
}

func (b *hostAssistantBridge) RootClosed(ctx context.Context, closure botsvc.AssistantRootClosure) error {
	return rootClosed(ctx, b.host, closure)
}

func (b *hostAssistantBridge) LegacyRootOpener(ctx context.Context, owner model.RootBotOwner) (pa.Turn, error) {
	return b.host.legacyRootOpener(ctx, owner)
}

func (b *hostAssistantBridge) IsPeerOriginTurn(ctx context.Context, key pa.BotKey, turnID string) bool {
	return isPeerOriginTurn(ctx, b.host, key, turnID)
}

func connect(h *Host) error {
	if h.bridge != nil {
		if h.o.Broker.Bots.CurrentAssistantAuthority() != h.authority || h.o.Broker.Bots.CurrentAssistantBridge() != h.brokerBridge {
			return failure(pa.ScopeDenied, "broker_owner")
		}
		return nil
	}
	if h.o.Broker.Bots.CurrentAssistantAuthority() != nil || h.o.Broker.Bots.CurrentAssistantBridge() != nil {
		return failure(pa.ScopeDenied, "broker_owner")
	}
	a, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{Current: h.current, ResolveProject: h.o.Projects.Resolve, Clock: h.o.Clock})
	if err != nil {
		return err
	}
	b, err := app.NewWorkBridge(app.WorkBridgeOptions{Repository: h.store, Broker: h.o.Broker.Work, Authority: a, Clock: h.o.Clock, LockProjection: func(key pa.BotKey) func() { return lockWorkProjection(h, key) }, ProductLanguage: h.productLanguage})
	if err != nil {
		return err
	}
	brokerBridge := &hostAssistantBridge{host: h, work: b}
	var discovery func(context.Context, work.DiscoveryHandoff) (string, error)
	if h.o.Discovery != nil {
		discovery = h.wakeDiscoveryHandoff
	}
	if err := h.o.Broker.Bots.AttachAssistantHost(a, brokerBridge, discovery); err != nil {
		return failure(pa.ScopeDenied, "broker_owner")
	}
	h.authority, h.bridge, h.brokerBridge = a, b, brokerBridge
	return nil
}

func lockWorkProjection(h *Host, key pa.BotKey) func() {
	h.mu.Lock()
	r := h.engine
	h.mu.Unlock()
	if r == nil {
		return func() {}
	}
	return r.LockWorkProjection(key)
}

func isPeerOriginTurn(ctx context.Context, h *Host, key pa.BotKey, turnID string) bool {
	if h == nil || key.BotID == "" || turnID == "" {
		return false
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return false
	}
	turn, err := st.Turn(ctx, key, turnID)
	if err != nil {
		return false
	}
	return pa.IsPeerRequest(turn.Origin) || turn.MainPeerRequest
}

// WorkReviewSettled proves that this exact work report has no pending review.
// A missing or failed review is not an approval. Reviewing can be disabled
// only when this dispatch did not itself request a review.
func (h *Host) WorkReviewSettled(ctx context.Context, link pa.WorkLink, requested bool) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	st := h.store
	h.mu.Unlock()
	if st == nil {
		return false
	}
	x, err := st.Export(ctx, link.Fence.Key)
	if err != nil || x.Conversation.ID != link.Fence.ConversationID {
		return false
	}
	for _, turn := range x.Turns {
		if turn.PeerWorkID == link.TaskID {
			return turn.State == pa.TurnSucceeded
		}
	}
	peer, err := st.PeerDispatchReview(ctx, link)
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
