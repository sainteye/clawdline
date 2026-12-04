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
	if a.BotOwner == nil || !ownsAssistantWork(&AssistantOwner{Fence: a.BotOwner.Fence}, actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if a.Closure != nil {
		return AssistantRootLink(a), nil
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_not_opened")
	}
	if b.CloseBotRoot == nil {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_close")
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	deliveryPending := false
	if err := b.CloseBotRoot(ctx, a); err != nil {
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
// Repeating cancel on an already closed or failed Root is idempotent.
func (b *Broker) assistantCancelRoot(ctx context.Context, actor pa.AssistantExecutionActor, _ AssistantCurrent, a RootAssignment, reason string) (pa.WorkLink, error) {
	if a.BotOwner == nil || !ownsAssistantWork(&AssistantOwner{Fence: a.BotOwner.Fence}, actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if a.Closure != nil || a.State == AssignmentFailed {
		return AssistantRootLink(a), nil
	}
	if err := b.recheckAssistantTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		updated, err := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *RootAssignment) {
			if x.Closure != nil || x.State == AssignmentFailed {
				return
			}
			x.State = AssignmentFailed
			x.Failure = "cancelled: " + reason
			x.Closure = &RootAssignmentClosure{Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.now().Unix()}
		})
		if err != nil {
			return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_cancel")
		}
		return AssistantRootLink(updated), nil
	}
	if b.CancelBotRoot == nil {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_cancel")
	}
	if err := b.CancelBotRoot(ctx, a, reason); err != nil {
		if closed, readErr := b.RootAssignmentByID(ctx, a.ID); readErr == nil && (closed.Closure != nil || closed.State == AssignmentFailed) {
			return AssistantRootLink(closed), nil
		}
		var refusal *BotRootCloseRefusal
		if errors.As(err, &refusal) && refusal.Code == "session_not_found" {
			updated, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *RootAssignment) {
				if x.Closure != nil {
					return
				}
				x.State = AssignmentFailed
				x.Failure = "cancelled: " + reason
				x.Closure = &RootAssignmentClosure{TerminalID: a.Executor.TerminalID, Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.now().Unix()}
			})
			if recErr == nil {
				return AssistantRootLink(updated), nil
			}
		}
		return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_cancel")
	}
	updated, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *RootAssignment) {
		if x.State == AssignmentFailed && x.Closure != nil && x.Closure.Method == "cancelled" {
			return
		}
		x.State = AssignmentFailed
		x.Failure = "cancelled: " + reason
		if x.Closure == nil {
			x.Closure = &RootAssignmentClosure{TerminalID: a.Executor.TerminalID, Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.now().Unix()}
		} else {
			x.Closure.Method = "cancelled"
			x.Closure.Forced = true
			x.Closure.Safe = false
		}
	})
	if recErr != nil {
		return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_cancel")
	}
	return AssistantRootLink(updated), nil
}
