package orchestrator

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BotRootCloseRefusal is the closeability audit's answer when a Bot asked to
// close a Root it opened and the Session was not proved safe to close.
type BotRootCloseRefusal struct {
	// Code is the audit's refusal: close_blocked, closeability_unknown,
	// close_not_proven, session_not_found or close_inventory_unavailable.
	Code string
	// Field names the specific obstacle when the audit identified one.
	Field string
}

func (e *BotRootCloseRefusal) Error() string { return "bot root close refused: " + e.Code }

// assistantCloseRoot closes a Root this Bot opened through dispatch_work.
// The report round is a child's review turn and does not apply: a Root has
// no child review. The closer checks the latest delivery, the current
// execution and Git before it can close or queue the Session.
func (b *Broker) assistantCloseRoot(ctx context.Context, actor pa.AssistantExecutionActor, current AssistantCurrent, a RootAssignment) (pa.WorkLink, error) {
	if a.BotOwner == nil || !b.ownsAssistantWork(ctx, rootAssistantOwner(a.BotOwner), actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if a.Closure != nil {
		return AssistantRootLink(a), nil
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_not_opened")
	}
	closeBotRoot := b.closeBotRootFn()
	if closeBotRoot == nil {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_close")
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	deliveryPending := false
	if err := closeBotRoot(ctx, a); err != nil {
		if closed, readErr := b.RootAssignmentByID(ctx, a.ID); readErr == nil && closed.Closure != nil {
			return AssistantRootLink(closed), nil
		}
		var refusal *BotRootCloseRefusal
		if !errors.As(err, &refusal) {
			return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close")
		}
		switch refusal.Code {
		case "close_scheduled":
			queued, err := b.RootAssignmentByID(ctx, a.ID)
			if err != nil {
				return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close")
			}
			link := AssistantRootLink(queued)
			if !link.CloseScheduled && queued.Closure == nil {
				return pa.WorkLink{}, assistantFailure(pa.ContextStale, "work_report_changed_or_in_grace")
			}
			return link, nil
		case "session_not_found":
			// The audit also refuses a present terminal that belongs to another
			// Root. Only an independent inventory read can prove absence.
			if err := b.recordVanishedBotRoot(ctx, b.read(ctx), a); err != nil {
				deliveryPending = errors.Is(err, errRootDeliveryPending)
				if !deliveryPending {
					return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close")
				}
			}
		case "close_blocked":
			field := refusal.Field
			if field == "" {
				field = "root_close_blocked"
			}
			return pa.WorkLink{}, assistantFailure(pa.ReadOnly, field)
		case "close_not_proven":
			return pa.WorkLink{}, assistantFailure(pa.ContextStale, "root_closeability")
		default:
			return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_closeability")
		}
	}
	closed, err := b.RootAssignmentByID(ctx, a.ID)
	if err != nil {
		return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close")
	}
	if closed.Closure == nil && !deliveryPending {
		return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close_unconfirmed")
	}
	return AssistantRootLink(closed), nil
}

// RequestBotRootClose pins a close to one delivered report. An amended report
// or a subsequent run has to pass the current-report checks again.
func (b *Broker) RequestBotRootClose(ctx context.Context, a RootAssignment, reportID string) error {
	return b.changeBotRootCloseRequest(ctx, a.ID, reportID, &a.BotOwner.WorkInputRevision)
}

func (b *Broker) ClearBotRootClose(ctx context.Context, id, reportID string) error {
	return b.changeBotRootCloseRequest(ctx, id, reportID, nil)
}

func (b *Broker) changeBotRootCloseRequest(ctx context.Context, id, reportID string, inputRevision *int64) error {
	_, err := b.Store.UpdateOpened(ctx, ledger.TableRootAssignments, id, func(row ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		var a RootAssignment
		if err := json.Unmarshal(row.Record, &a); err != nil {
			return nil, nil, err
		}
		if a.Closure != nil {
			return nil, nil, nil
		}
		kind := "root_assignment.close_request_settled"
		if inputRevision != nil {
			if a.BotOwner == nil || reportID == "" || a.BotOwner.DeliveryID != reportID || a.BotOwner.WorkInputRevision != *inputRevision {
				return nil, nil, &BotRootCloseRefusal{Code: "close_not_proven"}
			}
			if a.BotOwner.CloseRequestedFor == reportID {
				return nil, nil, nil
			}
			kind = "root_assignment.close_requested"
			a.BotOwner.CloseRequestedFor = reportID
		} else {
			if a.BotOwner == nil || a.BotOwner.CloseRequestedFor != reportID {
				return nil, nil, nil
			}
			a.BotOwner.CloseRequestedFor = ""
		}
		row.Record, _ = json.Marshal(a)
		row.UpdatedAt = b.now()
		payload, _ := json.Marshal(map[string]string{"report_id": reportID})
		return &row, []ledger.Event{{Kind: kind, Subject: id, Payload: payload}}, nil
	})
	return err
}

// assistantCancelRoot aborts a Bot-opened Root Assignment, stopping its
// running Session when present and recording its cancellation closure.
// Repeating cancel on an already cancelled Root by the owning Bot is idempotent.
func (b *Broker) assistantCancelRoot(ctx context.Context, actor pa.AssistantExecutionActor, _ AssistantCurrent, a RootAssignment, reason string) (pa.WorkLink, error) {
	if a.BotOwner == nil || !ownsAssistantCancel(&AssistantOwner{Fence: a.BotOwner.Fence}, actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if a.State == AssignmentFailed && a.Closure != nil && a.Closure.Method == "cancelled" {
		return AssistantRootLink(a), nil
	}
	if a.Closure != nil || a.State == AssignmentFailed || a.BotOwner.DeliveredAt > 0 {
		return pa.WorkLink{}, assistantFailure(pa.Expired, "work_finished")
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	updated, _, err := b.cancelRootAssignment(ctx, a, reason)
	if err != nil {
		return pa.WorkLink{}, err
	}
	return AssistantRootLink(updated), nil
}
