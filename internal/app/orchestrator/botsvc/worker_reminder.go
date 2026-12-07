package botsvc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type WorkerReminderView struct {
	BotWorker           bool
	State               model.State
	AwaitingDialogSince time.Time
	AwaitingReview      bool
	Review              *model.AssistantReview
	ExpectedRound       int
	Owner               *model.AssistantOwner
	Conversation        string
}

type WorkerReminderReader func(context.Context, string) (WorkerReminderView, error)

// ReserveWorkerReminder subtracts conditions previously reported in the
// same round and builds the durable reminder together with its new state.
func ReserveWorkerReminder(d WorkerReminder, previous *model.WorkerReminders) (*model.WorkerReminders, ledger.Effect, error) {
	var existing model.WorkerReminderConditions
	if previous != nil && previous.Round == d.Round {
		existing = previous.Conditions
	}
	pending := d
	pending.Conditions &^= existing
	if pending.Conditions == 0 {
		return nil, ledger.Effect{}, nil
	}
	payload, err := json.Marshal(pending)
	if err != nil {
		return nil, ledger.Effect{}, err
	}
	return &model.WorkerReminders{Round: d.Round, Conditions: existing | pending.Conditions},
		ledger.Effect{Kind: EffectWorkerReminder, Subject: d.TaskID, Payload: payload}, nil
}

const EffectWorkerReminder = "bot.work.unreported"

func WorkerReminderEligible(r WorkerReminderView, round int) bool {
	if !r.BotWorker || r.State != model.StateBriefed || !r.AwaitingDialogSince.IsZero() {
		return false
	}
	if r.AwaitingReview && (r.Review == nil || !r.Review.DeliveryUnknown) {
		return false
	}
	return round > 0 && r.ExpectedRound == round
}

func RunWorkerReminder[R any](ctx context.Context, b *Service[R], read WorkerReminderReader, now func() time.Time, e ledger.Effect) outboxsvc.Result {
	var d WorkerReminder
	if json.Unmarshal(e.Payload, &d) != nil || d.TaskID != e.Subject || d.Conditions == 0 || d.Round < 1 {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_reminder_unreadable"}
	}
	r, err := read(ctx, e.Subject)
	if err != nil {
		if model.IsNotFound(err) {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_missing"}
		}
		return outboxsvc.Result{DeferErr: err}
	}
	if !WorkerReminderEligible(r, d.Round) {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "worker_not_eligible"}
	}
	if d.Conversation != "" && r.Conversation != "" && r.Conversation != d.Conversation {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "worker_session_changed"}
	}
	age := now().Sub(d.At)
	if workReminded := b.WorkRemindedSink(); workReminded == nil {
		err = errors.New("Bot worker reminder host is unavailable")
	} else {
		err = workReminded(HostContext(ctx), d, *r.Owner)
	}
	switch {
	case err == nil:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "bot_worker_reminded"}
	case AssistantWorkRefused(pa.Code(err)) || age >= pa.CompletionWakeRetryWindow:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bot_worker_reminder_undelivered"}
	default:
		return outboxsvc.Result{DeferErr: err}
	}
}
