package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func exchangeRequestTurn(x pa.Exchange, t pa.Turn) bool {
	if t.Origin != pa.BotRequestOrigin || t.ExchangeID != x.ID {
		return false
	}
	if t.PeerWorkID == "" {
		return t.ID == x.RequestTurnID
	}
	return x.MainConversation && x.Outcome == pa.ExchangeWorking &&
		t.PeerWorkID == x.FollowUpWorkID && t.ID == x.ReviewTurnID()
}

// acknowledgePeerWork links exactly one durable work item. The caller commits
// its admission or broker projection in the same transaction as this change.
func acknowledgePeerWork(ctx context.Context, tx *sql.Tx, a aggregate, t pa.Turn, id, title string) (pa.Exchange, error) {
	if t.Origin != pa.BotRequestOrigin || t.ExchangeID == "" || t.PeerWorkID != "" {
		return pa.Exchange{}, nil
	}
	x, err := exchangeRead(ctx, tx, a.Bot.Key.MachineID, t.ExchangeID)
	if err != nil || !x.MainConversation {
		return x, err
	}
	if x.Target != (pa.ExchangeEndpoint{Key: a.Bot.Key, ConversationID: a.Conversation.ID}) ||
		x.DestinationProject() != a.Bot.Project {
		return x, failure(pa.ScopeDenied, "peer_work_origin")
	}
	if t.ExchangeSupplement {
		// A supplement turn belongs to the same main-chat peer exchange,
		// but finishes via ordinary Commit rather than FinishExchange.
		// Allow persisting its work link without altering x.FollowUpWorkID.
		return pa.Exchange{}, nil
	}
	if t.ID != x.RequestTurnID {
		return x, failure(pa.ScopeDenied, "peer_work_origin")
	}
	if x.Outcome == pa.ExchangeSent && a.Conversation.ActiveTurnID == t.ID {
		prior := x.Revision
		x.Outcome = pa.ExchangeWorking
		x.FollowUpWorkID, x.FollowUpTitle = id, title
		x.Revision++
		return x, exchangeWrite(ctx, tx, x, prior)
	}
	return x, nil
}

// queuePeerWorkReview uses the original request's authority and a stable turn
// ID. Every subsequent completion projection sees the existing turn.
func queuePeerWorkReview(ctx context.Context, tx *sql.Tx, owner *aggregate, x pa.Exchange, prompt, quote string, at time.Time) error {
	if x.Outcome != pa.ExchangeWorking || owner.Turns[x.ReviewTurnID()].ID != "" {
		return nil
	}
	request := owner.Turns[x.RequestTurnID]
	if request.Fence.Key != owner.Bot.Key || request.Fence.Project != owner.Bot.Project ||
		request.Fence.ConversationID != owner.Conversation.ID {
		return failure(pa.ContextStale, "peer_work_origin")
	}
	turn := pa.Turn{
		ID: x.ReviewTurnID(), MessageID: x.ID + "-work-result", Fence: exchangeFence(*owner),
		State: pa.TurnQueued, Origin: pa.BotRequestOrigin, ExchangeID: x.ID,
		MainPeerRequest: true, PeerWorkID: x.FollowUpWorkID, Hops: x.Hops, IdempotencyKey: x.ReviewTurnID(),
	}
	notice := exchangeNotice(*owner, x, turn.MessageID, prompt, turn.ID, at)
	notice.QuoteMessageID = quote
	m := exchangeMutation(*owner, turn.ID, at, &turn, []pa.Message{notice})
	return exchangeApply(ctx, tx, owner, m)
}

func cancelPeerBackgroundWork(ctx context.Context, tx *sql.Tx, x pa.Exchange) error {
	_, err := tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='cancelled'
		WHERE machine=? AND bot=? AND task=? AND state='waiting'
		AND json_extract(CAST(data AS TEXT),'$.exchange_id')=?`,
		x.Target.Key.MachineID, x.Target.Key.BotID, x.FollowUpWorkID, x.ID)
	return err
}

// RecoverWorkingExchanges runs before automatic work starts. A terminal origin
// has no pending turn for ordinary recovery to find. A running request or
// review is still recovered through FinishExchange by the turn's owner.
func (s *Store) RecoverWorkingExchanges(ctx context.Context, machine string, at time.Time) error {
	ctx = captureChatChanges(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_exchanges WHERE machine=? AND working=1`, machine)
	if err != nil {
		return err
	}
	var exchanges []pa.Exchange
	for rows.Next() {
		var raw []byte
		var x pa.Exchange
		if err = rows.Scan(&raw); err == nil {
			err = json.Unmarshal(raw, &x)
		}
		if err != nil {
			rows.Close()
			return err
		}
		exchanges = append(exchanges, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, x := range exchanges {
		prior := x.Revision
		a, err := load(ctx, tx, x.Target.Key)
		if err != nil && pa.Code(err) != pa.NotFound {
			return err
		}
		if err == nil {
			if t := a.Turns[a.Conversation.ActiveTurnID]; exchangeRequestTurn(x, t) {
				continue
			}
			if keep, err := recoverWorkingDispatch(ctx, tx, &a, x, at); err != nil {
				return err
			} else if keep {
				continue
			}
			if review := a.Turns[x.ReviewTurnID()]; review.State == pa.TurnQueued || review.State == pa.TurnAccepted {
				review, err = review.Quiesce(pa.TurnCancelled, pa.Failure{Code: pa.ExecutionEffectUnknown, Field: "restart"})
				if err != nil {
					return err
				}
				if err = exchangeApply(ctx, tx, &a, exchangeMutation(a, review.ID+"-restart", at, &review, nil)); err != nil {
					return err
				}
			}
		}
		x.Outcome = pa.ExchangeUnknown
		x.Detail = string(pa.ExecutionEffectUnknown) + ":restart"
		x.Revision++
		if err == nil {
			msg := exchangeNotice(a, x, x.ID+"-result-target", x.Request, "", at)
			if err = exchangeApply(ctx, tx, &a, exchangeMutation(a, x.ID+"-finish-target", at, nil, []pa.Message{msg})); err != nil {
				return err
			}
		}
		if err = cancelPeerBackgroundWork(ctx, tx, x); err != nil {
			return err
		}
		if err = queueExchangeResult(ctx, tx, &x, at); err != nil {
			return err
		}
		if err = exchangeWrite(ctx, tx, x, prior); err != nil {
			return err
		}
	}
	return s.commitRoster(ctx, tx, machine)
}

// recoverWorkingDispatch keeps a main-chat peer exchange waiting when its
// follow-up is an independent broker dispatch Session rather than an in-process
// background task. Broker Sessions survive a daemon restart; if the WorkLink is
// already terminal without a queued review turn, queue that review now.
func recoverWorkingDispatch(ctx context.Context, tx *sql.Tx, a *aggregate, x pa.Exchange, at time.Time) (bool, error) {
	if !x.MainConversation || x.FollowUpWorkID == "" {
		return false, nil
	}
	if x.Target != (pa.ExchangeEndpoint{Key: a.Bot.Key, ConversationID: a.Conversation.ID}) ||
		x.DestinationProject() != a.Bot.Project {
		return false, nil
	}
	link, ok := a.WorkLinks[x.FollowUpWorkID]
	if !ok || link.TaskID != x.FollowUpWorkID || link.TurnID != x.RequestTurnID ||
		link.Fence.Key != a.Bot.Key || link.Fence.ConversationID != a.Conversation.ID || link.Fence.Project != a.Bot.Project {
		return false, nil
	}
	request, ok := a.Turns[x.RequestTurnID]
	if !ok || request.Fence.Key != a.Bot.Key || request.Fence.ConversationID != a.Conversation.ID || request.Fence.Project != a.Bot.Project {
		return false, nil
	}
	if review, hasReview := a.Turns[x.ReviewTurnID()]; hasReview {
		switch review.State {
		case pa.TurnQueued, pa.TurnAccepted, pa.TurnRunning, pa.TurnWaitingPermission:
			return true, nil
		default:
			return false, nil
		}
	}
	if request.State == pa.TurnSucceeded && peerDispatchFinished(link.State) {
		prompt := app.WorkCompletionPrompt(link)
		if link.ResultMessageID == "" {
			prompt = "The work Session ended without a report. / 工作階段已結束，未提供回報。\n" + string(link.State)
		}
		if err := queuePeerWorkReview(ctx, tx, a, x, prompt, link.ResultMessageID, at); err != nil {
			return false, err
		}
		return true, nil
	}
	switch request.State {
	case pa.TurnSucceeded, pa.TurnQueued, pa.TurnAccepted, pa.TurnRunning, pa.TurnWaitingPermission:
		return true, nil
	default:
		return false, nil
	}
}

// Work links already carry their originating turn. Resolve that trusted link
// when projecting the broker receipt or result, including after a lost response.
func projectPeerDispatch(ctx context.Context, tx *sql.Tx, a *aggregate, links []pa.WorkLink) error {
	for _, link := range links {
		t := a.Turns[link.TurnID]
		if t.Fence.Key != link.Fence.Key || t.Fence.ConversationID != link.Fence.ConversationID || t.Fence.Project != link.Fence.Project {
			continue
		}
		x, err := acknowledgePeerWork(ctx, tx, *a, t, link.TaskID, link.Title)
		if err != nil {
			return err
		}
		if x.Outcome == pa.ExchangeWorking && x.FollowUpWorkID == link.TaskID && t.State == pa.TurnSucceeded && peerDispatchFinished(link.State) {
			prompt := app.WorkCompletionPrompt(link)
			if link.ResultMessageID == "" {
				prompt = "The work Session ended without a report. / 工作階段已結束，未提供回報。\n" + string(link.State)
			}
			if err = queuePeerWorkReview(ctx, tx, a, x, prompt, link.ResultMessageID, a.Bot.UpdatedAt); err != nil {
				return err
			}
		}
	}
	return nil
}

func peerDispatchFinished(state pa.WorkState) bool {
	switch state {
	case pa.WorkCompleted, pa.WorkLanded, pa.WorkFailed, pa.WorkUnknown:
		return true
	}
	return false
}

func (s *Store) PeerDispatchReview(ctx context.Context, link pa.WorkLink) (bool, error) {
	if !peerDispatchFinished(link.State) {
		return false, nil
	}
	turn, err := s.Turn(ctx, link.Fence.Key, link.TurnID)
	if pa.Code(err) == pa.NotFound {
		return false, nil
	}
	if err != nil || turn.Origin != pa.BotRequestOrigin || turn.ExchangeID == "" || turn.PeerWorkID != "" {
		return false, err
	}
	x, err := s.Exchange(ctx, turn.Fence.Key, turn.ExchangeID)
	if err != nil || !x.MainConversation || x.FollowUpWorkID != link.TaskID {
		return false, err
	}
	if x.Outcome == pa.ExchangeWorking {
		return true, nil
	}
	_, err = s.Turn(ctx, turn.Fence.Key, x.ReviewTurnID())
	if pa.Code(err) == pa.NotFound {
		return false, nil
	}
	return err == nil, err
}

func queueExchangeResult(ctx context.Context, tx *sql.Tx, x *pa.Exchange, at time.Time) error {
	b, err := load(ctx, tx, x.Source.Key)
	if err != nil && pa.Code(err) != pa.NotFound {
		return err
	}
	sourcePresent := err == nil && b.Bot.Project == x.Project && b.Conversation.ID == x.Source.ConversationID
	if err == nil && !sourcePresent && !x.MainConversation {
		return failure(pa.ScopeDenied, "reply_source")
	}
	x.Delivery = "dropped"
	if x.Outcome == pa.ExchangeNeedsPerson {
		x.Delivery = ""
	}
	if !sourcePresent {
		return nil
	}
	var reply *pa.Turn
	if repliesToSource(x.Outcome) {
		x.Delivery = "queued"
		x.ReplyTurnID = x.ID + "-reply-turn"
		if collaborationQueueFull(b) {
			x.Delivery = "waiting"
		} else {
			reply = exchangeReplyTurn(b, *x)
		}
	}
	body := x.Reply
	if body == "" {
		body = x.Request
	}
	msgID, turnID := x.ID+"-result-source", ""
	if reply != nil {
		msgID, turnID = reply.MessageID, reply.ID
	}
	m := exchangeMutation(b, x.ID+"-complete-source", at, reply, []pa.Message{exchangeNotice(b, *x, msgID, body, turnID, at)})
	if err = exchangeApply(ctx, tx, &b, m); err != nil {
		return err
	}
	if x.ReplyTurnID != "" && b.BackgroundOwner != nil {
		if err = queueBackgroundReply(ctx, tx, b); err != nil {
			return err
		}
	}
	if x.MainConversation {
		effect := pa.EffectDelivered
		switch x.Outcome {
		case pa.ExchangeFailed, pa.ExchangeCancelled:
			effect = pa.EffectFailed
		case pa.ExchangeUnknown:
			effect = pa.EffectUnknown
		}
		_, err = tx.ExecContext(ctx, `UPDATE project_assistant_receipts
			SET data=CAST(json_set(CAST(data AS TEXT),'$.state',?) AS BLOB)
			WHERE machine=? AND bot=? AND receipt_id=?`, effect, x.Source.Key.MachineID, x.Source.Key.BotID, x.ID+"-receipt")
	}
	return err
}

func holdsWorkingRequest(a aggregate, x pa.Exchange, turn pa.Turn) bool {
	if !x.MainConversation || x.Outcome != pa.ExchangeWorking || turn.PeerWorkID != "" || turn.State != pa.TurnSucceeded {
		return false
	}
	_, asked := pendingDecision(a, x.ID)
	return !asked
}

func holdWorkingRequest(ctx context.Context, tx *sql.Tx, a *aggregate, m app.Mutation, x pa.Exchange) error {
	if err := exchangeApply(ctx, tx, a, m); err != nil {
		return err
	}
	for _, link := range a.WorkLinks {
		if link.TaskID == x.FollowUpWorkID && link.TurnID == m.Turn.ID {
			return projectPeerDispatch(ctx, tx, a, []pa.WorkLink{link})
		}
	}
	return nil
}

func closePeerWork(ctx context.Context, tx *sql.Tx, x pa.Exchange) error {
	if !x.MainConversation || x.FollowUpWorkID == "" {
		return nil
	}
	return cancelPeerBackgroundWork(ctx, tx, x)
}

func finishPeerWorker(ctx context.Context, tx *sql.Tx, a aggregate, m app.Mutation, text string) error {
	t := *m.Turn
	var err error
	if t.State == pa.TurnSucceeded && strings.TrimSpace(text) != "" {
		message := pa.Message{ID: t.ID + "-report", Fence: t.Fence, TurnID: t.ID, Seq: a.Conversation.LastMessageSeq + 1,
			Kind: pa.AssistantMessage, Text: pa.CollaborationReply(text), At: m.Bot.UpdatedAt}
		m.Messages = append(m.Messages, message)
		m.Conversation.LastMessageSeq = message.Seq
		m.Events = append(m.Events, pa.Event{Version: pa.ContractVersion, ID: message.ID, At: message.At, Fence: message.Fence, Kind: pa.MessageCreated, Message: &message})
	}
	previous := a.backgroundTurnState()
	if err = exchangeApply(ctx, tx, &a, m); err != nil {
		return err
	}
	if err = projectBackgroundTurn(ctx, tx, a, m, previous); err != nil {
		return err
	}
	return nil
}
