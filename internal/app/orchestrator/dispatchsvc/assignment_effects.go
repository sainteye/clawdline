package dispatchsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// AssistantRootDelivery carries a Bot-opened Root’s report to the Bot host.
func (b *Coordination) RunAssistantRootDelivered(ctx context.Context, e ledger.Effect) brokerstate.EffectResult {
	a, err := b.RootAssignmentByID(ctx, e.Subject)
	if err != nil {
		if brokerstate.IsNotFound(err) {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_missing"}
		}
		return brokerstate.EffectResult{DeferErr: err}
	}
	if a.BotOwner == nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_not_bot_owned"}
	}
	var p brokerstate.RootDeliveryPayload
	if json.Unmarshal(e.Payload, &p) != nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "work_report_unreadable"}
	}
	if a.BotOwner.DeliveredAt != 0 && (p.ID == "" || a.BotOwner.DeliveryID == p.ID) {
		return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "bot_already_told"}
	}
	a, err = b.runtime.ResolveRootOpener(ctx, a)
	if err != nil {
		return brokerstate.RootOpenerEffectError(err, b.tasks.Now().Sub(e.CreatedAt))
	}
	if p.ID != "" {
		events, err := b.tasks.Store.LatestEvents(ctx, "session.delivered", []string{p.Terminal})
		if err != nil {
			return brokerstate.EffectResult{DeferErr: err}
		}
		var latest brokerstate.RootDeliveryPayload
		if json.Unmarshal(events[p.Terminal].Payload, &latest) != nil || latest.ID != p.ID || latest.Conversation != p.Conversation {
			return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "work_report_superseded"}
		}
	}
	since := time.Unix(p.At, 0)
	sink := b.runtime.RootDeliveredSink()
	if sink == nil {
		if b.tasks.Now().Sub(since) >= pa.CompletionWakeRetryWindow {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "bot_host_unavailable"}
		}
		return brokerstate.EffectResult{DeferErr: errors.New("Bot Root delivery host is unavailable")}
	}
	notice := brokerstate.AssistantRootDelivery{AssignmentID: a.ID, Title: a.Label, Summary: p.Summary, ID: p.ID, Close: session.EffectiveReportClose(p.Close), ReportFiles: p.ReportFiles, TerminalID: p.Terminal, At: since, Owner: *a.BotOwner,
		LastAttempt: b.tasks.Now().Sub(since) >= pa.CompletionWakeRetryWindow}
	if err := sink(brokerstate.HostContext(ctx), notice); err != nil {
		if brokerstate.AssistantWorkRefused(pa.Code(err)) || notice.LastAttempt {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: string(pa.Code(err))}
		}
		return brokerstate.EffectResult{DeferErr: err}
	}
	if _, err := b.UpdateAssignment(ctx, a.ID, "root_assignment.bot_told", func(x *brokerstate.RootAssignment) {
		if x.BotOwner != nil && x.BotOwner.DeliveryID == a.BotOwner.DeliveryID && x.BotOwner.DeliveredAt == a.BotOwner.DeliveredAt {
			x.BotOwner.DeliveredAt = b.tasks.Now().Unix()
			x.BotOwner.DeliveryID = p.ID
			x.BotOwner.DeliverySummary = strings.TrimSpace(p.Summary)
			x.BotOwner.DeliveryClose = notice.Close
			x.BotOwner.DeliveryReportFiles = notice.ReportFiles
		}
	}); err != nil {
		return brokerstate.EffectResult{DeferErr: err}
	}
	return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "bot_root_delivery_told"}
}

// AssistantRootClosure is what the Bot host receives when a Bot-opened Root
// closes without having reported delivery.
func (b *Coordination) RunAssistantRootClosed(ctx context.Context, e ledger.Effect) brokerstate.EffectResult {
	a, err := b.RootAssignmentByID(ctx, e.Subject)
	if err != nil {
		if brokerstate.IsNotFound(err) {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_missing"}
		}
		return brokerstate.EffectResult{DeferErr: err}
	}
	if a.BotOwner == nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_not_bot_owned"}
	}
	if a.BotOwner.DeliveredAt != 0 {
		if rootChanged := b.runtime.RootChangedSink(); rootChanged != nil {
			if err := rootChanged(brokerstate.HostContext(ctx), a.ID); err != nil {
				if brokerstate.AssistantWorkRefused(pa.Code(err)) || b.tasks.Now().Sub(e.CreatedAt) >= pa.CompletionWakeRetryWindow {
					return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: string(pa.Code(err))}
				}
				return brokerstate.EffectResult{DeferErr: err}
			}
		}
		return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "bot_already_delivered"}
	}
	if a.Closure == nil && a.State != brokerstate.AssignmentFailed {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_not_closed"}
	}
	closedAt := e.CreatedAt.UTC()
	if closedAt.IsZero() {
		closedAt = time.Unix(a.CreatedAt, 0).UTC()
	}
	var terminalID string
	var safe, forced bool
	if a.Closure != nil {
		terminalID = a.Closure.TerminalID
		safe = a.Closure.Safe
		forced = a.Closure.Forced
		if a.Closure.ClosedAt > 0 {
			closedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	} else if a.Executor != nil {
		terminalID = a.Executor.TerminalID
	}
	a, err = b.runtime.ResolveRootOpener(ctx, a)
	if err != nil {
		return brokerstate.RootOpenerEffectError(err, b.tasks.Now().Sub(e.CreatedAt))
	}
	sink := b.runtime.RootClosedSink()
	if sink == nil {
		if b.tasks.Now().Sub(closedAt) >= pa.CompletionWakeRetryWindow {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "bot_host_unavailable"}
		}
		return brokerstate.EffectResult{DeferErr: errors.New("Bot Root closure host is unavailable")}
	}
	notice := brokerstate.AssistantRootClosure{
		AssignmentID: a.ID,
		TerminalID:   terminalID,
		ClosedAt:     closedAt,
		Safe:         safe,
		Forced:       forced,
		Owner:        *a.BotOwner,
		LastAttempt:  b.tasks.Now().Sub(closedAt) >= pa.CompletionWakeRetryWindow,
	}
	if err := sink(brokerstate.HostContext(ctx), notice); err != nil {
		if brokerstate.AssistantWorkRefused(pa.Code(err)) || notice.LastAttempt {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: string(pa.Code(err))}
		}
		return brokerstate.EffectResult{DeferErr: err}
	}
	return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "bot_root_closure_synced"}
}

func (b *Coordination) RunAssistantRootReconciled(ctx context.Context, e ledger.Effect) brokerstate.EffectResult {
	a, err := b.RootAssignmentByID(ctx, e.Subject)
	if err != nil {
		if brokerstate.IsNotFound(err) {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_missing"}
		}
		return brokerstate.EffectResult{DeferErr: err}
	}
	if a.BotOwner == nil {
		return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "root_not_bot_owned"}
	}
	sink := b.runtime.RootChangedSink()
	if sink == nil {
		if b.tasks.Now().Sub(e.CreatedAt) >= pa.CompletionWakeRetryWindow {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: "bot_host_unavailable"}
		}
		return brokerstate.EffectResult{DeferErr: errors.New("Bot Root reconcile host is unavailable")}
	}
	if err := sink(brokerstate.HostContext(ctx), a.ID); err != nil {
		if brokerstate.AssistantWorkRefused(pa.Code(err)) || b.tasks.Now().Sub(e.CreatedAt) >= pa.CompletionWakeRetryWindow {
			return brokerstate.EffectResult{State: ledger.EffectFailed, Outcome: string(pa.Code(err))}
		}
		return brokerstate.EffectResult{DeferErr: err}
	}
	return brokerstate.EffectResult{State: ledger.EffectDone, Outcome: "bot_root_reconciled"}
}
