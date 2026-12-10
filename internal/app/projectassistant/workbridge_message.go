package projectassistant

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Message sends a Bot's text to the running work Session it dispatched. The
// broker owns ownership, state, receipt and delivery; this only translates its
// answer into the assistant contract, keeping accepted apart from delivered.
func (b *BrokerWorkBridge) Message(ctx context.Context, actor pa.AssistantExecutionActor, taskID, text, key string) (pa.WorkMessageReceipt, error) {
	relayed, err := b.o.Broker.Actions.AssistantMessageWork(ctx, actor, taskID, text, key)
	if err != nil {
		return pa.WorkMessageReceipt{}, workMessageFailure(err)
	}
	out := pa.WorkMessageReceipt{TaskID: taskID, IdempotencyKey: key, Stage: pa.WorkMessageAccepted, AcceptedAt: relayed.AcceptedAt, Replayed: relayed.Replayed}
	if relayed.Stage == outboxsvc.StageDelivered {
		out.Stage, out.DeliveredAt = pa.WorkMessageDelivered, relayed.At
	}
	return out, nil
}

func (b *BrokerWorkBridge) CloseWork(ctx context.Context, actor pa.AssistantExecutionActor, taskID string, reportRound int) (pa.WorkLink, error) {
	return b.o.Broker.Actions.AssistantCloseWork(ctx, actor, taskID, reportRound)
}

func (b *BrokerWorkBridge) CancelWork(ctx context.Context, actor pa.AssistantExecutionActor, taskID, reason, key string) (pa.WorkLink, error) {
	return b.o.Broker.Actions.AssistantCancelWork(ctx, actor, taskID, reason, key)
}

// workMessageFailure maps the relay route's typed refusals to stable
// assistant codes. An accepted-but-unsettled message is an unknown outcome
// to be read again under the same key, never resent under a new one.
func workMessageFailure(err error) error {
	var refusal model.Refusal
	if !errors.As(err, &refusal) {
		return err
	}
	f := &pa.Failure{Code: pa.OutcomeUnknown, Field: "work_message"}
	switch refusal.Code {
	case "not_found":
		f.Code, f.Field = pa.NotFound, "task_id"
	case "task_unreadable", "root_assignment_unreadable", "work_state_unavailable",
		"orchestrator_store_busy", "orchestrator_store_unavailable":
		f.Code, f.Field = pa.Offline, "work_state_unavailable"
	case "idempotency_key_reused":
		f.Code, f.Field = pa.IdempotencyConflict, "idempotency_key"
	case "receipt_expired":
		f.Code, f.Field = pa.Expired, "idempotency_key"
	case "request_in_progress":
		f.Field = "work_message_pending"
		f.RetryAfterSeconds = 1
	case "terminal_busy":
		f.Code, f.Field, f.RetryAfterSeconds = pa.CapacityFull, "work_session_busy", 5
	case "target_busy":
		f.Code, f.Field = pa.CapacityFull, "work_session_menu"
	case "receipts_full":
		f.Code, f.Field = pa.CapacityFull, "work_message_receipts"
	case "target_not_found":
		f.Code, f.Field = pa.Offline, "work_session"
	case "work_finished":
		f.Code, f.Field = pa.Expired, "work_finished"
	case "work_report_round":
		f.Code, f.Field = pa.ContextStale, "work_report_round"
	case "work_message_unsent":
		f.Code, f.Field = pa.Offline, "work_message_unsent"
	case "work_message_unsubmitted":
		f.Code, f.Field = pa.ContextStale, "work_message_unsubmitted"
	case "delivery_failed", "work_message_delivery_unconfirmed", "request_outcome_unknown":
		f.Code, f.Field = pa.ExecutionEffectUnknown, "work_message_delivery_unconfirmed"
	}
	return f
}
