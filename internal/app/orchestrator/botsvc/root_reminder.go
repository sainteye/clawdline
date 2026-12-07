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

type RootReminderJournal interface {
	UpdateOpenedWithEffects(context.Context, string, string, func(ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error)) (ledger.Opened, []int64, error)
}

type RootReminderReaders struct {
	Assignment    func(context.Context, string) (model.RootAssignment, error)
	ResolveOpener func(context.Context, model.RootAssignment) (model.RootAssignment, error)
	Events        func(context.Context, string, []string) (map[string]ledger.Event, error)
}

const EffectRootReminder = "bot.root.unreported"

// RootHasReport checks the durable report even if its Bot outbox is still pending.
func RootHasReport(a model.RootAssignment, conversation string, event ledger.Event) bool {
	var p RootDeliveryPayload
	return a.BotOwner != nil && (a.BotOwner.DeliveredAt != 0 ||
		event.Seq != 0 && json.Unmarshal(event.Payload, &p) == nil &&
			p.Conversation == conversation && p.At >= a.BriefedAt)
}

// RecordRootReminder reserves every newly observed condition and its outbox
// effect together. Repeated observations never enqueue the same condition.
func RecordRootReminder(ctx context.Context, journal RootReminderJournal, now func() time.Time, d RootReminder) error {
	_, _, err := journal.UpdateOpenedWithEffects(ctx, ledger.TableRootAssignments, d.AssignmentID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error) {
		var a model.RootAssignment
		if err := json.Unmarshal(o.Record, &a); err != nil {
			return nil, nil, nil, err
		}
		if a.BotOwner == nil || a.BotOwner.DeliveredAt != 0 || a.Closure != nil || a.State != model.AssignmentBriefed {
			return nil, nil, nil, nil
		}
		pending := d
		pending.Conditions &^= a.BotOwner.Reminders
		if pending.Conditions == 0 {
			return nil, nil, nil, nil
		}
		a.BotOwner.Reminders |= pending.Conditions
		body, err := json.Marshal(a)
		if err != nil {
			return nil, nil, nil, err
		}
		o.Record, o.UpdatedAt = body, now()
		payload, err := json.Marshal(pending)
		if err != nil {
			return nil, nil, nil, err
		}
		return &o, nil, []ledger.Effect{{Kind: EffectRootReminder, Subject: a.ID, Payload: payload}}, nil
	})
	return err
}

func RunRootReminder[R any](ctx context.Context, b *Service[R], readers RootReminderReaders, now func() time.Time, e ledger.Effect) outboxsvc.Result {
	var d RootReminder
	if json.Unmarshal(e.Payload, &d) != nil || d.AssignmentID != e.Subject || d.Conditions == 0 {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "root_reminder_unreadable"}
	}
	a, err := readers.Assignment(ctx, e.Subject)
	if err != nil {
		if model.IsNotFound(err) {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "root_missing"}
		}
		return outboxsvc.Result{DeferErr: err}
	}
	if a.BotOwner == nil || a.Closure != nil || a.Executor == nil || a.State != model.AssignmentBriefed {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "root_not_active"}
	}
	reports, err := readers.Events(ctx, "session.delivered", []string{a.Executor.TerminalID})
	if err != nil {
		return outboxsvc.Result{DeferErr: err}
	}
	if RootHasReport(a, d.Conversation, reports[a.Executor.TerminalID]) {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "root_already_reported"}
	}
	age := now().Sub(d.At)
	a, err = readers.ResolveOpener(ctx, a)
	if err != nil {
		return RootOpenerEffectError(err, age)
	}
	if rootReminded := b.RootRemindedSink(); rootReminded == nil {
		err = errors.New("Bot Root reminder host is unavailable")
	} else {
		err = rootReminded(HostContext(ctx), d, *a.BotOwner)
	}
	switch {
	case err == nil:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "bot_root_reminded"}
	case AssistantWorkRefused(pa.Code(err)) || age >= pa.CompletionWakeRetryWindow:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bot_root_reminder_undelivered"}
	default:
		return outboxsvc.Result{DeferErr: err}
	}
}
func RootOpenerEffectError(err error, age time.Duration) outboxsvc.Result {
	if age >= pa.CompletionWakeRetryWindow {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bot_root_opener_unavailable"}
	}
	return outboxsvc.Result{DeferErr: err}
}
