package orchestrator

import (
	"context"
	"errors"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BotRootCloseRefusal is the closeability audit's answer when a Bot asked to
// close a Root it opened and the Session was not proved safe to close.
type BotRootCloseRefusal struct {
	// Code is the audit's refusal: close_blocked, closeability_unknown,
	// close_not_proven, session_not_found or close_inventory_unavailable.
	Code string
}

func (e *BotRootCloseRefusal) Error() string { return "bot root close refused: " + e.Code }

// assistantCloseRoot closes a Root this Bot opened through dispatch_work.
// The report round is a child's review turn and does not apply: a Root has
// no review, so the closeability audit alone decides, exactly as it does
// for an Epic owner closing a Root it opened. The Bot can never force it.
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
			return pa.WorkLink{}, assistantFailure(pa.ReadOnly, "root_close_blocked")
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
