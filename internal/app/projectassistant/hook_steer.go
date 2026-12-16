package projectassistant

import (
	"context"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// pullHookSteer is invoked from a provider's PreInvocation soft-steer hook
// while a turn is actively running. It atomically claims consecutive text-only
// queued turns at the head of the queue, settles each as joined to the running
// turn, and returns their formatted prompt inputs. Any picture-bearing or
// ineligible turn stops claiming so FIFO order is preserved and pictures stay
// queued.
func (sc *steerCoordinator) pullHookSteer(ctx context.Context, a *runtimeActor) ([]PromptRequest, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	running := a.turnID
	if running == "" || a.sessionState.isClosing() || a.stopped.Load() || a.pendingPermissions != 0 ||
		len(a.steering) != 0 || a.steeringSettlement != nil {
		return nil, nil
	}
	bot, err := sc.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return nil, err
	}
	c, err := sc.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil || c.ActiveTurnID != running {
		return nil, err
	}
	active, err := sc.o.Repository.Turn(ctx, a.key, running)
	if err != nil {
		return nil, err
	}
	if active.State != pa.TurnRunning || pa.RestartReadOnlyTurn(active) || active.Origin == pa.CompactOrigin {
		return nil, nil
	}
	isolatedRoutine, err := sc.activeTurnIsolatedRoutineLocked(ctx, a.key, active)
	if err != nil || isolatedRoutine {
		return nil, err
	}
	export, err := sc.o.Repository.Export(ctx, a.key)
	if err != nil {
		return nil, err
	}
	messages := make(map[string]*pa.Message, len(export.Messages))
	for i := range export.Messages {
		m := &export.Messages[i]
		messages[m.ID] = m
	}
	autoSteer := bot.ReplyInput.Effective() == pa.ReplyInputSteer
	var claimed []PromptRequest
	for _, t := range export.Turns {
		if t.State != pa.TurnQueued {
			continue
		}
		if t.Steering || t.QueueEditID != "" || a.steering[t.ID] {
			break
		}
		requested := a.requestedHookSteer[t.ID]
		if !autoSteer && !requested {
			break
		}
		if !hookSteerTurnEligible(t, active, requested) {
			break
		}
		msg := messages[t.MessageID]
		if msg == nil || len(msg.Attachments) > 0 {
			// Picture-bearing messages cannot ride PreInvocation text injection;
			// stop here to preserve FIFO ordering and leave them queued.
			break
		}
		secretHandoff, err := sc.isSecretHandoffReplyLocked(ctx, a.key, msg)
		if err != nil || secretHandoff {
			break
		}
		input, err := sc.steeringInput(ctx, t, active, msg)
		if err != nil || len(input.Images) > 0 {
			break
		}
		joined, err := sc.settleHookSteerTurnLocked(ctx, a.key, t, running)
		if err != nil {
			break
		}
		delete(a.requestedHookSteer, joined.ID)
		a.steeredTurnID = running
		claimed = append(claimed, input)
	}
	return claimed, nil
}

func hookSteerTurnEligible(t, active pa.Turn, explicitSendNow bool) bool {
	if t.CharterEdit != nil || t.CharterFix != nil || t.DecisionExchangeID != "" {
		return false
	}
	if t.Origin == pa.CompactOrigin || t.Origin == pa.LeadCallOrigin || t.RoutineRunID != "" || pa.RestartReadOnlyTurn(t) {
		return false
	}
	if t.ExchangeSupplement && (active.Origin != pa.BotRequestOrigin || active.ExchangeID != t.ExchangeID || t.Hops > active.Hops) {
		return false
	}
	if active.MainPeerRequest && !pa.DirectUserTurn(t) && !t.ExchangeSupplement {
		return false
	}
	if (t.Room == nil) != (active.Room == nil) || (t.Room != nil && t.Room.Group != active.Room.Group) ||
		active.Network != nil || t.Network != nil {
		return false
	}
	if explicitSendNow {
		return true
	}
	if pa.DirectUserTurn(t) || t.ExchangeSupplement {
		return true
	}
	return t.Origin == pa.HostNoticeOrigin && strings.HasPrefix(t.IdempotencyKey, pa.WorkCompletionPrefix)
}

func (sc *steerCoordinator) settleHookSteerTurnLocked(ctx context.Context, key pa.BotKey, t pa.Turn, running string) (pa.Turn, error) {
	cmd := runtimeCommand(key, pa.SendNowOperation, "runtime-hook-steer-"+t.ID, pa.Command{
		Key:            key,
		IdempotencyKey: t.IdempotencyKey,
		ContentHash:    t.ID,
	})
	for {
		bot, err := sc.o.Repository.Bot(ctx, key)
		if err != nil {
			return pa.Turn{}, err
		}
		current, err := sc.o.Repository.Turn(ctx, key, t.ID)
		if err != nil {
			return pa.Turn{}, err
		}
		if current.State != pa.TurnQueued || current.Steering || current.QueueEditID != "" {
			return pa.Turn{}, runtimeFailure(pa.StaleVersion, "turn_state")
		}
		started, err := current.StartSteer()
		if err != nil {
			return pa.Turn{}, err
		}
		joined, err := started.SettleSteer(running, "")
		if err != nil {
			return pa.Turn{}, err
		}
		_, err = mutateBot(ctx, *sc.o, bot, Mutation{
			Command: cmd,
			Turn:    &joined,
			Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: joined.ID},
			Events:  []pa.Event{{Fence: joined.Fence, Kind: pa.TurnUpdated, Turn: &joined}},
		})
		if err == nil {
			return joined, nil
		}
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			return pa.Turn{}, err
		}
	}
}
