package projectassistant

import (
	"context"
	"strconv"
	"strings"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const restartOriginalPrompt = "[Clawdline restarted during this turn. Inspect the native history if loaded and check durable evidence of what already happened. Do not repeat a write, send, dispatch or other external action. Report what is verified and what remains open. The input below is context for the interrupted turn.]"

func interruptedChatTurn(t pa.Turn) bool {
	return t.StartedAt != nil && pa.RestartableChatTurn(t) && (t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission)
}

func expiredRestartPermission(t pa.Turn, offers []pa.PermissionOffer, now time.Time) bool {
	for _, offer := range offers {
		if offer.TurnID == t.ID && offer.Fence == t.Fence && offer.State == pa.PermissionPending &&
			!offer.ExpiresAt.IsZero() && !now.Before(offer.ExpiresAt) {
			return true
		}
	}
	return false
}

// Park the original turn in the queue before starting another native process.
// The snapshot, input, exchange and admission receipt keep their original IDs.
func (rc *restartCoordinator) requeueInterruptedTurnLocked(ctx context.Context, key pa.BotKey, t pa.Turn) (bool, error) {
	if !interruptedChatTurn(t) || t.RestartAttempts >= pa.MaxTurnRestartAttempts {
		return false, nil
	}
	if card, err := handoffForTurn(ctx, rc.o.Handoffs, t); err != nil || card != nil {
		return false, err
	}
	if allowed, err := rc.restartExchangeCurrent(ctx, t); err != nil || !allowed {
		return false, err
	}
	for {
		x, err := rc.o.Repository.Export(ctx, key)
		if err != nil {
			return false, err
		}
		c := x.Conversation
		if c.ActiveTurnID != t.ID || currentFence(x.Bot, c) != t.Fence {
			return false, nil
		}
		if len(t.Attempts) > 0 && t.Attempts[len(t.Attempts)-1].AnswerObserved {
			// A completed provider call whose terminal write failed still owns
			// its original outcome. There is no interrupted prompt to continue.
			return false, nil
		}
		for _, binding := range x.Bindings {
			if binding.Fence == t.Fence && checkNativeHistory(ctx, rc.o.NativeHistory, binding) != nil {
				return false, nil
			}
		}
		next, err := t.RequeueAfterRestart()
		if err != nil {
			return false, err
		}
		c.ActiveTurnID = ""
		events := []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &next}}
		var permissions []pa.PermissionOffer
		for _, offer := range x.Permissions {
			if offer.TurnID == t.ID && offer.Fence == t.Fence && offer.State == pa.PermissionPending {
				offer.State = terminalPermissionState(offer, pa.TurnUnknown, rc.o.Clock())
				permissions = append(permissions, offer)
				events = append(events, pa.Event{Fence: t.Fence, Kind: pa.PermissionAnswered, Permission: &offer})
			}
		}
		cmd := runtimeCommand(key, pa.SendOperation, "runtime-requeue-"+t.ID+"-"+strconv.Itoa(next.RestartAttempts), t.Fence)
		_, err = mutateBot(ctx, *rc.o, x.Bot, Mutation{Command: cmd, Conversation: &c, Turn: &next, Permissions: permissions, Events: events,
			Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: t.ID}})
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			return err == nil, err
		}
	}
}

func (rc *restartCoordinator) restartExchangeCurrent(ctx context.Context, t pa.Turn) (bool, error) {
	if t.ExchangeID == "" || t.ExchangeSupplement {
		return true, nil
	}
	p, err := collaborationRepo(rc.o.Repository)
	if err != nil {
		return false, err
	}
	x, err := p.Exchange(ctx, t.Fence.Key, t.ExchangeID)
	if err != nil {
		return false, err
	}
	end := pa.ExchangeEndpoint{Key: t.Fence.Key, ConversationID: t.Fence.ConversationID}
	if t.Origin == pa.BotReplyOrigin {
		return x.Source == end && x.ReplyTurnID == t.ID && x.Delivery == "queued", nil
	}
	if x.FollowUpWorkerTurn(t) {
		return x.Outcome == pa.ExchangeWorking, nil
	}
	if t.PeerWorkID != "" {
		return x.Recipient() == end && x.MainConversation && x.Outcome == pa.ExchangeWorking &&
			t.PeerWorkID == x.FollowUpWorkID && t.ID == x.ReviewTurnID(), nil
	}
	return x.Recipient() == end && x.RequestTurnID == t.ID && x.Outstanding(), nil
}

// A restart uses the last executing identity if it remains configured. Its
// old fence cannot authorize a write, so the start always creates a new one.
func restartStep(bot pa.Bot, t pa.Turn) selectedFallbackStep {
	if len(t.Attempts) > 0 {
		last := t.Attempts[len(t.Attempts)-1]
		for _, step := range pa.StepChain(bot) {
			if step.Agent == last.Agent && step.LoginProfile == last.LoginProfile {
				return selectedFallbackStep{FallbackStep: step}
			}
		}
	}
	return selectedFallbackStep{FallbackStep: pa.FallbackStep{Agent: bot.Agent, LoginProfile: bot.LoginProfile}}
}

// reconcileLostWorkerLocked handles active rows with no current worker.
// A row from a previous runtime gets the startup decision; an abandoned row
// from this runtime keeps the worker-lost outcome.
func (rc *restartCoordinator) reconcileLostWorkerLocked(ctx context.Context, key pa.BotKey) ([]pa.Turn, error) {
	pending, err := rc.o.Repository.PendingTurns(ctx, key)
	if err != nil {
		return nil, err
	}
	var lost []pa.Turn
	for _, t := range pending {
		if t.State != pa.TurnRunning && t.State != pa.TurnWaitingPermission {
			continue
		}
		x, e := rc.o.Repository.Export(ctx, key)
		if e != nil {
			return lost, e
		}
		for _, current := range x.Turns {
			if current.ID == t.ID {
				t = current
			}
		}
		if t.State != pa.TurnRunning && t.State != pa.TurnWaitingPermission {
			continue
		}
		field := WorkerLostField
		if interruptedChatTurn(t) && t.StartedAt.Before(rc.pool.startedAtTime()) {
			field = RestartField
			recovered, err := rc.requeueInterruptedTurnLocked(ctx, key, t)
			if err != nil {
				return lost, err
			}
			if recovered {
				lost = append(lost, t)
				continue
			}
		}
		if e = quiesceTurn(ctx, rc.o.Repository, rc.o.Clock, rc.o.ID, key, x, t, field); e != nil {
			return lost, e
		}
		lost = append(lost, t)
	}
	return lost, nil
}

// preserveDuringRestartLocked hands durable pending work to the next runtime
// after closure of the current native owner.
func (rc *restartCoordinator) preserveDuringRestartLocked(a *runtimeActor, t pa.Turn) bool {
	if a.lifetime.Err() == nil || rc.pool.unknownField() != RestartField {
		return false
	}
	if interruptedChatTurn(t) {
		return !rc.pool.actorRetained(a) && a.sessionState.handle() == nil
	}
	return unstartedExchangeReply(t) || pa.QueuedChatRestartWork(t) || pa.RestartRecoveryQueued(t)
}

func restartRejectOption(options []pa.PermissionOption) string {
	for _, option := range options {
		if !option.Allow && option.Kind == pa.RejectOnce && option.ID != "" {
			return option.ID
		}
	}
	for _, option := range options {
		if !option.Allow && option.Kind == pa.RejectAlways && option.ID != "" {
			return option.ID
		}
	}
	return ""
}

// rejectRestartPermissionLocked denies a native permission request during a
// read-only restart continuation without aborting the turn, so the model can
// finish inspecting and reporting instead of landing in held_unknown.
func (rc *restartCoordinator) rejectRestartPermissionLocked(ctx context.Context, a *runtimeActor, bot pa.Bot, t pa.Turn, e ProtocolEvent, locked *bool) error {
	if e.Trace != nil || e.Message != "" {
		return runtimeFailure(pa.Invalid, "incoming_payload")
	}
	p := *e.Permission
	if strings.HasPrefix(p.NativeRequestID, sourcePermissionPrefix) || strings.HasPrefix(p.ID, sourcePermissionPrefix) {
		return runtimeFailure(pa.ScopeDenied, "source_permission_namespace")
	}
	if p.Fence != e.Fence || p.TurnID != t.ID || p.NativeRequestID == "" || p.ID == "" {
		return runtimeFailure(pa.ScopeDenied, "permission")
	}
	rejectID := restartRejectOption(p.Options)
	if rejectID == "" {
		return runtimeFailure(pa.ReadOnly, "restart_continuation")
	}
	if a.sessionState.handle() == nil || a.sessionState.isClosing() || a.stopped.Load() {
		return runtimeFailure(pa.StaleGeneration, "permission_session")
	}
	cmd := runtimeCommand(a.key, pa.SendOperation, pa.RuntimeEventCommandPrefix+t.ID+"-"+e.ID, e)
	if rec, err := replayCommand(ctx, rc.o.Repository, cmd, pa.SendOperation); err != nil {
		return err
	} else if rec != nil {
		return nil
	}
	m := Mutation{Command: cmd, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: e.ID}}
	if !e.ToolDiscovery && observeAttempt(&t, true) {
		m.Turn = &t
		m.Events = append(m.Events, pa.Event{Fence: e.Fence, Kind: pa.TurnUpdated, Turn: &t})
	}
	if _, err := mutateBot(ctx, *rc.o, bot, m); err != nil {
		return err
	}
	session := a.sessionState.handle()
	a.mu.Unlock()
	*locked = false
	return session.Answer(ctx, p.NativeRequestID, rejectID)
}
