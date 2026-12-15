package botsvc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type RootClosePorts struct {
	Read            func(context.Context, string) (model.RootAssignment, error)
	RecordVanished  func(context.Context, model.RootAssignment) error
	DeliveryPending error
}

type RootCloseJournal interface {
	UpdateOpened(context.Context, string, string, func(ledger.Opened) (*ledger.Opened, []ledger.Event, error)) (ledger.Opened, error)
}

type RootCanceller func(context.Context, model.RootAssignment, string) (model.RootAssignment, bool, error)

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

// CloseRoot closes a Root this Bot opened through dispatch_work.
// The report round is a child's review turn and does not apply: a Root has
// no child review. The closer checks the latest delivery, the current
// execution and Git before it can close or queue the Session.
func CloseRoot[R any](ctx context.Context, b *Service[R], roots RootClosePorts, actor pa.AssistantExecutionActor, a model.RootAssignment) (pa.WorkLink, error) {
	if a.BotOwner == nil || !b.OwnsWork(ctx, RootAssistantOwner(a.BotOwner), actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if a.Closure != nil {
		return AssistantRootLink(a), nil
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_not_opened")
	}
	closeBotRoot := b.CloseBotRootFn()
	if closeBotRoot == nil {
		return pa.WorkLink{}, assistantFailure(pa.Unsupported, "root_close")
	}
	if err := b.RecheckTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	deliveryPending := false
	if err := closeBotRoot(ctx, a); err != nil {
		if closed, readErr := roots.Read(ctx, a.ID); readErr == nil && closed.Closure != nil {
			return AssistantRootLink(closed), nil
		}
		var refusal *BotRootCloseRefusal
		if !errors.As(err, &refusal) {
			return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close")
		}
		switch refusal.Code {
		case "close_scheduled":
			queued, err := roots.Read(ctx, a.ID)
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
			if err := roots.RecordVanished(ctx, a); err != nil {
				deliveryPending = errors.Is(err, roots.DeliveryPending)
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
	closed, err := roots.Read(ctx, a.ID)
	if err != nil {
		return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close")
	}
	if closed.Closure == nil && !deliveryPending {
		return pa.WorkLink{}, assistantFailure(pa.OutcomeUnknown, "root_close_unconfirmed")
	}
	return AssistantRootLink(closed), nil
}

func ChangeRootCloseRequest(ctx context.Context, journal RootCloseJournal, now func() time.Time, id, reportID string, expected *model.RootBotOwner) error {
	_, err := journal.UpdateOpened(ctx, ledger.TableRootAssignments, id, func(row ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
		var a model.RootAssignment
		if err := json.Unmarshal(row.Record, &a); err != nil {
			return nil, nil, err
		}
		if a.Closure != nil {
			return nil, nil, nil
		}
		kind := "root_assignment.close_request_settled"
		if expected != nil {
			if a.BotOwner == nil || reportID == "" || a.BotOwner.Fence != expected.Fence ||
				a.BotOwner.DeliveryID != expected.DeliveryID || a.BotOwner.DeliveredAt != expected.DeliveredAt ||
				(expected.DeliveryID != "" && expected.DeliveryID != reportID) ||
				a.BotOwner.WorkInputRevision != expected.WorkInputRevision {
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
		row.UpdatedAt = now()
		payload, _ := json.Marshal(map[string]string{"report_id": reportID})
		return &row, []ledger.Event{{Kind: kind, Subject: id, Payload: payload}}, nil
	})
	return err
}

// CancelRoot aborts a Bot-opened Root Assignment, stopping its
// running Session when present and recording its cancellation closure.
// Repeating cancel on an already cancelled Root by the owning Bot is idempotent.
func CancelRoot[R any](ctx context.Context, b *Service[R], cancel RootCanceller, actor pa.AssistantExecutionActor, a model.RootAssignment, reason string) (pa.WorkLink, error) {
	if a.BotOwner == nil || !OwnsCancel(&model.AssistantOwner{Fence: a.BotOwner.Fence}, actor) {
		return pa.WorkLink{}, assistantFailure(pa.ScopeDenied, "work_owner")
	}
	if a.Closure != nil && (a.Closure.Method == "cancelled" || a.BotOwner.DeliveredAt > 0) {
		return AssistantRootLink(a), nil
	}
	if a.Closure != nil || a.State == model.AssignmentFailed {
		return pa.WorkLink{}, assistantFailure(pa.Expired, "work_finished")
	}
	if err := b.RecheckTurn(ctx, actor); err != nil {
		return pa.WorkLink{}, err
	}
	updated, _, err := cancel(ctx, a, reason)
	if err != nil {
		return pa.WorkLink{}, err
	}
	return AssistantRootLink(updated), nil
}
