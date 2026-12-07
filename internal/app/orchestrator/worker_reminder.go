package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type WorkerReminderConditions uint8

const (
	WorkerUnreportedIdle WorkerReminderConditions = 1 << iota
	WorkerUnreportedStuck
	WorkerUnreportedDeliveryUnknown
	WorkerUnreportedEarlyIdle
)

type WorkerReminders struct {
	Round      int                      `json:"round"`
	Conditions WorkerReminderConditions `json:"conditions"`
}

const effectWorkerReminder = "bot.work.unreported"

type WorkerReminder struct {
	TaskID          string                   `json:"task_id"`
	Round           int                      `json:"round"`
	Conversation    string                   `json:"conversation"`
	Conditions      WorkerReminderConditions `json:"conditions"`
	State           session.State            `json:"state"`
	DeliveryUnknown bool                     `json:"delivery_unknown,omitempty"`
	Tail            string                   `json:"tail,omitempty"`
	Language        string                   `json:"language"`
	At              time.Time                `json:"at"`
}

func init() {
	effectHandlers[effectWorkerReminder] = effectHandler{idempotent: true, run: runWorkerReminder}
}

// WorkerExpectedRound returns the active report round a Bot child is expected
// to submit next (1 when continuation is disabled).
func (r Record) WorkerExpectedRound() int {
	if r.AssistantReview != nil {
		return r.expectedReportRound()
	}
	return 1
}

// WorkerRoundStartedAt returns the durable start timestamp of the active round.
func (r Record) WorkerRoundStartedAt() time.Time {
	if r.AssistantReview != nil {
		if !r.AssistantReview.RoundStartedAt.IsZero() {
			return r.AssistantReview.RoundStartedAt
		}
		if !r.AssistantReview.ReportedAt.IsZero() {
			return r.AssistantReview.ReportedAt
		}
	}
	if !r.AcceptedAt.IsZero() {
		return r.AcceptedAt
	}
	return r.SpawnedAt
}

// SameAssistantWorkSession reports whether s is the exact Session bound to r.
func SameAssistantWorkSession(r Record, s session.Session) bool {
	return sameAssistantWorkSession(r, s)
}

func workerReminderEligible(r Record, round int) bool {
	if !r.botWorker() || r.State != StateBriefed || !r.AwaitingDialogSince.IsZero() {
		return false
	}
	if r.awaitingDispatcher() && (r.AssistantReview == nil || !r.AssistantReview.DeliveryUnknown) {
		return false
	}
	return round > 0 && r.WorkerExpectedRound() == round
}

// LiveBotChildren returns briefed Bot-owned child tasks currently eligible for
// proactive unreported-work observation, skipping tasks waiting on a callback.
func (b *Broker) LiveBotChildren(ctx context.Context) ([]Record, error) {
	live, err := b.liveTasks(ctx)
	if err != nil {
		return nil, err
	}
	waitingOnCallback := map[[2]string]bool{}
	for _, r := range live {
		if r.Callback != nil && r.Root != nil {
			waitingOnCallback[[2]string{r.Callback.CallingSessionID, r.Root.SessionID}] = true
		}
	}
	var out []Record
	for _, r := range live {
		if r.Callback != nil || !workerReminderEligible(r, r.WorkerExpectedRound()) {
			continue
		}
		if waitingOnCallback[[2]string{r.ChildTerminalID, r.ChildConversationID}] {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// RecordWorkerReminder reserves newly observed conditions for the task's active
// round and records its outbox effect atomically. Repeated observations in the
// same round never enqueue a second reminder for the same condition.
func (b *Broker) RecordWorkerReminder(ctx context.Context, d WorkerReminder) error {
	if d.Conditions == 0 || d.Round < 1 {
		return nil
	}
	_, ids, err := b.mutateTx(ctx, d.TaskID, "task.worker_reminded", func(_ ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error) {
		if !workerReminderEligible(*r, d.Round) {
			return nil, errUnchanged
		}
		var existing WorkerReminderConditions
		if r.WorkerReminders != nil && r.WorkerReminders.Round == d.Round {
			existing = r.WorkerReminders.Conditions
		}
		pending := d
		pending.Conditions &^= existing
		if pending.Conditions == 0 {
			return nil, errUnchanged
		}
		r.WorkerReminders = &WorkerReminders{Round: d.Round, Conditions: existing | pending.Conditions}
		payload, err := json.Marshal(pending)
		if err != nil {
			return nil, err
		}
		return []ledger.Effect{{Kind: effectWorkerReminder, Subject: r.ID, Payload: payload}}, nil
	})
	if err != nil {
		if errors.Is(err, errUnchanged) {
			return nil
		}
		return err
	}
	b.runRecorded(ctx, ids)
	return nil
}

func runWorkerReminder(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	var d WorkerReminder
	if json.Unmarshal(e.Payload, &d) != nil || d.TaskID != e.Subject || d.Conditions == 0 || d.Round < 1 {
		return effectResult{state: ledger.EffectFailed, outcome: "worker_reminder_unreadable"}
	}
	r, _, err := b.Record(ctx, e.Subject)
	if err != nil {
		if isNotFound(err) {
			return effectResult{state: ledger.EffectFailed, outcome: "worker_missing"}
		}
		return effectResult{deferErr: err}
	}
	if !workerReminderEligible(r, d.Round) {
		return effectResult{state: ledger.EffectDone, outcome: "worker_not_eligible"}
	}
	if d.Conversation != "" && r.ChildConversationID != "" && r.ChildConversationID != d.Conversation {
		return effectResult{state: ledger.EffectDone, outcome: "worker_session_changed"}
	}
	age := b.now().Sub(d.At)
	if workReminded := b.workRemindedSink(); workReminded == nil {
		err = errors.New("Bot worker reminder host is unavailable")
	} else {
		err = workReminded(HostContext(ctx), d, *r.AssistantOwner)
	}
	switch {
	case err == nil:
		return effectResult{state: ledger.EffectDone, outcome: "bot_worker_reminded"}
	case AssistantWorkRefused(pa.Code(err)) || age >= pa.CompletionWakeRetryWindow:
		return effectResult{state: ledger.EffectFailed, outcome: "bot_worker_reminder_undelivered"}
	default:
		return effectResult{deferErr: err}
	}
}
