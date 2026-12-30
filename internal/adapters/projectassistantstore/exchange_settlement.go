package projectassistantstore

import (
	"context"
	"database/sql"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func finishExchangeRequest(ctx context.Context, tx *sql.Tx, a *aggregate, m app.Mutation, x *pa.Exchange, text string, at time.Time, notifications NotificationIntents) error {
	t := *m.Turn
	var err error
	if err = applyExchangeOutcome(x, t, text, at); err != nil {
		return err
	}
	if err = closePeerWork(ctx, tx, *x); err != nil {
		return err
	}
	// A question the recipient asked the person keeps the exchange open
	// for the person instead of replying to the requester; any other
	// ending withdraws it.
	decisionOwner := *a
	if x.RequestWorkerID != "" {
		if decisionOwner, err = load(ctx, tx, x.Target.Key); err != nil && pa.Code(err) != pa.NotFound {
			return err
		}
	}
	decision, asked := pendingDecision(decisionOwner, x.ID)
	if asked && x.Outcome == pa.ExchangeCompleted {
		x.Outcome = pa.ExchangeNeedsPerson
		asked = false
	} else if asked && x.RequestWorkerID == "" {
		withdrawDecision(&m, decision, pa.PermissionCancelled, at)
		asked = false
	}
	if err = queueExchangeResult(ctx, tx, x, at); err != nil {
		return err
	}
	// Completion is a structured notice (or worker reply), not an ordinary
	// answer in the recipient's chat. Preserve pending permission closures.
	m.Messages = nil
	events := m.Events[:0]
	for _, e := range m.Events {
		if e.Kind != pa.MessageCreated {
			events = append(events, e)
		}
	}
	m.Events = events
	var message *pa.Message
	if x.RequestWorkerID == "" {
		msg := exchangeNotice(*a, *x, x.ID+"-result-target", x.Request, "", at)
		message = &msg
	} else if x.Reply != "" {
		message = &pa.Message{ID: x.ID + "-worker-reply", Fence: t.Fence, TurnID: t.ID, Kind: pa.AssistantMessage, Text: x.Reply, At: at}
	}
	if message != nil {
		message.Seq = a.Conversation.LastMessageSeq + 1
		m.Messages = []pa.Message{*message}
		if m.Conversation != nil {
			m.Conversation.LastMessageSeq = message.Seq
		}
		m.Events = append(m.Events, pa.Event{Version: pa.ContractVersion, ID: message.ID, At: at, Fence: message.Fence, Kind: pa.MessageCreated, Message: message})
	}
	previousBackgroundTurn := a.backgroundTurnState()
	if err = exchangeApply(ctx, tx, a, m); err != nil {
		return err
	}
	if x.RequestWorkerID != "" {
		owner, err := load(ctx, tx, x.Target.Key)
		if err != nil {
			return err
		}
		if owner.Bot.Project != x.DestinationProject() || owner.Conversation.ID != x.Target.ConversationID {
			return failure(pa.ScopeDenied, "exchange_recipient")
		}
		msg := exchangeNotice(owner, *x, x.ID+"-result-target", x.Request, "", at)
		mo := exchangeMutation(owner, x.ID+"-finish-target", at, nil, []pa.Message{msg})
		previousOwnerLimit := owner.Bot.EngineLimit
		applyWorkerEngineLimit(mo.Bot, *a, t, at)
		if asked {
			withdrawDecision(&mo, decision, pa.PermissionCancelled, at)
		}
		if err = exchangeApply(ctx, tx, &owner, mo); err != nil {
			return err
		}
		if !pa.EngineLimitEqual(previousOwnerLimit, owner.Bot.EngineLimit) {
			recordChatAddress(ctx, owner.Bot.Key, owner.Bot.ConversationID)
		}
		if err = notifications.tellEngineLimit(ctx, tx, owner.Bot, previousOwnerLimit); err != nil {
			return err
		}
		if err = projectBackgroundTurn(ctx, tx, *a, m, previousBackgroundTurn); err != nil {
			return err
		}
	}
	return nil
}

func applyWorkerEngineLimit(owner *pa.Bot, worker aggregate, t pa.Turn, at time.Time) {
	binding := worker.Bindings[t.Fence.BindingID]
	if binding.Agent != owner.Agent || binding.LoginProfile != owner.LoginProfile {
		return
	}
	previousOwnerLimit := owner.EngineLimit
	if t.Failure != nil && pa.IsEngineLimit(t.Failure.Code) && worker.Bot.EngineLimit != nil {
		limit := *worker.Bot.EngineLimit
		if previousOwnerLimit != nil && !limit.NewPeriod(previousOwnerLimit, at) && limit.ResetAt == nil {
			limit.ResetAt = previousOwnerLimit.ResetAt
		}
		owner.EngineLimit = &limit
	} else if t.State == pa.TurnSucceeded && previousOwnerLimit.MatchesIdentity(binding.Agent, binding.LoginProfile, owner.Agent, owner.LoginProfile) {
		owner.EngineLimit = nil
	}
}
