package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type RootReminderConditions uint8

const (
	RootUnreportedIdle RootReminderConditions = 1 << iota
	RootUnreportedStuck
	RootUnreportedLanded
)

const effectRootReminder = "bot.root.unreported"

type RootReminder struct {
	AssignmentID string                 `json:"assignment_id"`
	Conversation string                 `json:"conversation"`
	Conditions   RootReminderConditions `json:"conditions"`
	State        session.State          `json:"state"`
	Commit       string                 `json:"commit,omitempty"`
	DevVersion   string                 `json:"dev_version,omitempty"`
	Tail         string                 `json:"tail,omitempty"`
	Language     string                 `json:"language"`
	At           time.Time              `json:"at"`
}

func init() {
	effectHandlers[effectRootReminder] = effectHandler{idempotent: true, run: runRootReminder}
}

// RootHasReport checks the durable report even if its Bot outbox is still pending.
func RootHasReport(a RootAssignment, conversation string, event ledger.Event) bool {
	var p rootDeliveryPayload
	return a.BotOwner != nil && (a.BotOwner.DeliveredAt != 0 ||
		event.Seq != 0 && json.Unmarshal(event.Payload, &p) == nil &&
			p.Conversation == conversation && p.At >= a.BriefedAt)
}

// RecordRootReminder reserves every newly observed condition and its outbox
// effect together. Repeated observations never enqueue the same condition.
func (b *Broker) RecordRootReminder(ctx context.Context, d RootReminder) error {
	_, _, err := b.Store.UpdateOpenedWithEffects(ctx, ledger.TableRootAssignments, d.AssignmentID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error) {
		var a RootAssignment
		if err := json.Unmarshal(o.Record, &a); err != nil {
			return nil, nil, nil, err
		}
		if a.BotOwner == nil || a.BotOwner.DeliveredAt != 0 || a.Closure != nil || a.State != AssignmentBriefed {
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
		o.Record, o.UpdatedAt = body, b.now()
		payload, err := json.Marshal(pending)
		if err != nil {
			return nil, nil, nil, err
		}
		return &o, nil, []ledger.Effect{{Kind: effectRootReminder, Subject: a.ID, Payload: payload}}, nil
	})
	return err
}

func runRootReminder(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	var d RootReminder
	if json.Unmarshal(e.Payload, &d) != nil || d.AssignmentID != e.Subject || d.Conditions == 0 {
		return effectResult{state: ledger.EffectFailed, outcome: "root_reminder_unreadable"}
	}
	a, err := b.RootAssignmentByID(ctx, e.Subject)
	if err != nil {
		if isNotFound(err) {
			return effectResult{state: ledger.EffectFailed, outcome: "root_missing"}
		}
		return effectResult{deferErr: err}
	}
	if a.BotOwner == nil || a.Closure != nil || a.Executor == nil || a.State != AssignmentBriefed {
		return effectResult{state: ledger.EffectDone, outcome: "root_not_active"}
	}
	reports, err := b.Store.LatestEvents(ctx, "session.delivered", []string{a.Executor.TerminalID})
	if err != nil {
		return effectResult{deferErr: err}
	}
	if RootHasReport(a, d.Conversation, reports[a.Executor.TerminalID]) {
		return effectResult{state: ledger.EffectDone, outcome: "root_already_reported"}
	}
	age := b.now().Sub(d.At)
	a, err = b.ResolveRootOpener(ctx, a)
	if err != nil {
		return rootOpenerEffectError(err, age)
	}
	if rootReminded := b.rootRemindedSink(); rootReminded == nil {
		err = errors.New("Bot Root reminder host is unavailable")
	} else {
		err = rootReminded(HostContext(ctx), d, *a.BotOwner)
	}
	switch {
	case err == nil:
		return effectResult{state: ledger.EffectDone, outcome: "bot_root_reminded"}
	case AssistantWorkRefused(pa.Code(err)) || age >= pa.CompletionWakeRetryWindow:
		return effectResult{state: ledger.EffectFailed, outcome: "bot_root_reminder_undelivered"}
	default:
		return effectResult{deferErr: err}
	}
}
