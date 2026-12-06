package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AppendExchange owns the race with FinishExchange and with creation of a
// background worker. The source receipt and the recipient's queued input (or
// its pre-start staging record) become visible in the same transaction.
func (s *Store) AppendExchange(ctx context.Context, q app.ExchangeAdmission) (app.ExchangeSupplementAdmission, error) {
	var result app.ExchangeSupplementAdmission
	ctx = captureChatChanges(ctx)
	x := q.Exchange
	if x.ReplyTo == "" || x.RequestTurnID == "" || q.Command.Key != q.SourceFence.Key || x.SourceTurnID != q.SourceTurnID ||
		x.Source != (pa.ExchangeEndpoint{Key: q.SourceFence.Key, ConversationID: q.SourceFence.ConversationID}) ||
		x.Project != q.SourceFence.Project || x.Source.Key == x.Target.Key || x.Source.Key.MachineID != x.Target.Key.MachineID {
		return result, failure(pa.ScopeDenied, "exchange_supplement")
	}
	recipient := pa.BotKey{MachineID: x.Target.Key.MachineID, BotID: backgroundWorkerID(x.ReplyTo)}
	unlock := s.lockExchange(x.Source.Key, x.Target.Key, recipient)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if prior, err := receipt(ctx, tx, q.Command); err != nil {
		return result, err
	} else if prior != nil {
		result.Receipt = *prior
		return result, nil
	}
	prior, err := exchangeRead(ctx, tx, x.Project.MachineID, x.ReplyTo)
	if err != nil {
		return result, err
	}
	if err = pa.CheckExchangeRequester(prior, x.SourceParticipant(), x.TargetParticipant()); err != nil {
		return result, err
	}
	if !prior.AcceptsSupplement() {
		if err = pa.CheckReplyTo(prior, x.SourceParticipant(), x.TargetParticipant()); err != nil {
			return result, err
		}
		return result, failure(pa.StaleVersion, app.ExchangeFinishedField)
	}
	if x.CreateRoutine || x.PauseRoutines {
		return result, failure(pa.ScopeDenied, "supplement_routine_grant")
	}
	if prior.Source != x.Source || prior.Target != x.Target || prior.Project != x.Project || prior.DestinationProject() != x.DestinationProject() {
		return result, failure(pa.ScopeDenied, "exchange_supplement_scope")
	}
	source, err := load(ctx, tx, x.Source.Key)
	if err != nil {
		return result, err
	}
	t, err := exchangeActive(source, q.SourceFence, q.SourceTurnID)
	if err != nil {
		return result, err
	}
	if err = pa.CheckCollaborationRequest(pa.BotMessageRequest{IdempotencyKey: q.Command.IdempotencyKey, TargetBotID: x.Target.Key.BotID, Text: x.Request, Title: x.Title}, t.Origin, t.Hops); err != nil {
		return result, err
	}
	target, err := load(ctx, tx, x.Target.Key)
	if err != nil {
		return result, err
	}
	contact, err := contactSource(ctx, tx, source)
	if err != nil {
		return result, err
	}
	if target.Bot.Project != prior.DestinationProject() || target.Conversation.ID != prior.Target.ConversationID ||
		target.BackgroundOwner != nil || !pa.MayContactBot(contact, target.Bot, t) {
		return result, failure(pa.ScopeDenied, "exchange_supplement_scope")
	}
	input := pa.ExchangeSupplementInput{TurnID: x.RequestTurnID, Requester: contact.Name, Text: x.Request, At: q.At, Hops: t.Hops + 1}
	if prior.RequestWorkerID == "" {
		result.Turn, result.Message, err = appendSupplementInput(ctx, tx, &target, prior, input)
	} else if prior.Recipient().Key != recipient {
		err = failure(pa.ScopeDenied, "exchange_supplement_worker")
	} else {
		result.Turn, result.Message, err = appendBackgroundSupplement(ctx, tx, target, prior, input)
	}
	if err != nil {
		return app.ExchangeSupplementAdmission{}, err
	}
	result.Receipt = pa.Receipt{Command: q.Command, ID: input.TurnID + "-source-receipt", State: pa.EffectAccepted,
		ResourceID: prior.ID, SupplementTurnID: input.TurnID}
	if result.Turn.ID == "" {
		result.Receipt.SupplementDelivery = pa.BotMessageQueuedInThread
	}
	if err = writeReceipt(ctx, tx, result.Receipt); err != nil {
		return app.ExchangeSupplementAdmission{}, err
	}
	if err = s.commitRoster(ctx, tx, prior.Project.MachineID); err != nil {
		return app.ExchangeSupplementAdmission{}, errors.Join(failure(pa.OutcomeUnknown, "exchange_supplement_admission"), err)
	}
	return result, nil
}

// ConfirmSupplementDelivery retains the result independently of the worker's
// transcript. It never changes an already acknowledged delivery result.
func (s *Store) ConfirmSupplementDelivery(ctx context.Context, command pa.Command, delivered pa.BotMessageDelivery) (pa.BotMessageDelivery, error) {
	unlock := s.lock(command.Key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	rec, err := receipt(ctx, tx, command)
	if err != nil {
		return "", err
	}
	if rec == nil || rec.SupplementTurnID == "" {
		return "", failure(pa.NotFound, "exchange_supplement_receipt")
	}
	if rec.SupplementDelivery != "" {
		return rec.SupplementDelivery, nil
	}
	rec.SupplementDelivery = delivered
	data, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_receipts SET data=? WHERE machine=? AND bot=? AND operation=? AND command_key=?`,
		data, command.Key.MachineID, command.Key.BotID, command.Operation, command.IdempotencyKey); err != nil {
		return "", err
	}
	return delivered, tx.Commit()
}

func appendSupplementInput(ctx context.Context, tx *sql.Tx, a *aggregate, x pa.Exchange, input pa.ExchangeSupplementInput) (pa.Turn, pa.Message, error) {
	if collaborationQueueFull(*a) {
		return pa.Turn{}, pa.Message{}, failure(pa.CapacityFull, "exchange_supplement_queue")
	}
	t := pa.Turn{ID: input.TurnID, Fence: exchangeFence(*a), MessageID: input.TurnID + "-input", State: pa.TurnQueued,
		Origin: pa.BotRequestOrigin, ExchangeID: x.ID, MainPeerRequest: x.MainConversation, ExchangeSupplement: true, Hops: max(x.Hops, input.Hops), IdempotencyKey: input.TurnID}
	m := pa.Message{ID: t.MessageID, Fence: t.Fence, TurnID: t.ID, Kind: pa.NoticeMessage, Text: input.Text, At: input.At,
		Notice: &pa.NoticeRef{Key: pa.NoticeExchangeSupplement, Requester: input.Requester}}
	write := exchangeMutation(*a, t.ID, input.At, &t, []pa.Message{m})
	write.Receipt.State = pa.EffectAccepted
	return t, m, exchangeApply(ctx, tx, a, write)
}

func appendBackgroundSupplement(ctx context.Context, tx *sql.Tx, owner aggregate, x pa.Exchange, input pa.ExchangeSupplementInput) (pa.Turn, pa.Message, error) {
	key := owner.Bot.Key
	var state, workerID string
	err := tx.QueryRowContext(ctx, `SELECT state,worker FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND task=?`, key.MachineID, key.BotID, x.ID).Scan(&state, &workerID)
	if err != nil {
		return pa.Turn{}, pa.Message{}, err
	}
	if workerID == "" && state == "waiting" {
		return pa.Turn{}, pa.Message{}, stageBackgroundSupplement(ctx, tx, key, x.ID, input)
	}
	if workerID != x.RequestWorkerID {
		return pa.Turn{}, pa.Message{}, failure(pa.ScopeDenied, "exchange_supplement_worker")
	}
	worker, err := load(ctx, tx, x.Recipient().Key)
	if err != nil {
		return pa.Turn{}, pa.Message{}, err
	}
	if worker.BackgroundOwner == nil || *worker.BackgroundOwner != key || worker.Conversation.ID != x.Recipient().ConversationID ||
		worker.Bot.Project != x.DestinationProject() {
		return pa.Turn{}, pa.Message{}, failure(pa.ScopeDenied, "exchange_supplement_worker")
	}
	// An exchange awaiting a person's decision may have released its
	// background slot. Queue the existing worker for a slot again.
	if state != "active" && state != "waiting" {
		if err = checkBackgroundWaiting(ctx, tx, key); err != nil {
			return pa.Turn{}, pa.Message{}, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET state='waiting',ended_at=NULL
			WHERE machine=? AND bot=? AND task=?`, key.MachineID, key.BotID, x.ID); err != nil {
			return pa.Turn{}, pa.Message{}, err
		}
		if err = noteBackgroundOwner(ctx, tx, key); err != nil {
			return pa.Turn{}, pa.Message{}, err
		}
	}
	t, m, err := appendSupplementInput(ctx, tx, &worker, x, input)
	if state != "active" {
		return pa.Turn{}, pa.Message{}, err
	}
	return t, m, err
}

func stageBackgroundSupplement(ctx context.Context, tx *sql.Tx, key pa.BotKey, id string, input pa.ExchangeSupplementInput) error {
	task, err := readBackgroundTask(ctx, tx, key, id)
	if err != nil {
		return err
	}
	// One slot in the same queue is already taken by the original brief.
	if len(task.Supplements)+1 >= pa.MaxAutomationBacklog {
		return failure(pa.CapacityFull, "exchange_supplement_queue")
	}
	task.Supplements = append(task.Supplements, input)
	return updateBackgroundTaskData(ctx, tx, task)
}

func updateBackgroundTaskData(ctx context.Context, tx *sql.Tx, task pa.BackgroundTask) error {
	data, err := json.Marshal(task)
	if err != nil {
		return err
	}
	key := task.Fence.Key
	_, err = tx.ExecContext(ctx, `UPDATE project_assistant_background_tasks SET data=? WHERE machine=? AND bot=? AND task=?`,
		data, key.MachineID, key.BotID, task.ID)
	return err
}
