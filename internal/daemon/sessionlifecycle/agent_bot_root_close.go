package sessionlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// CloseBotRoot is the broker's CloseBotRoot: a Bot closing a Root it opened
// with message_work close. It is the ordinary agent close: the same audit,
// additionally verifies the current Root delivery and Git state.
func (s *Service) CloseBotRoot(ctx context.Context, a model.RootAssignment) error {
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return &botsvc.BotRootCloseRefusal{Code: "session_not_found"}
	}
	caller := "bot"
	if a.BotOwner != nil {
		caller = "bot:" + a.BotOwner.Fence.Key.BotID
	}
	terminal := a.Executor.TerminalID
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		return &botsvc.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.RootAssignment != a.ID {
		return &botsvc.BotRootCloseRefusal{Code: "session_not_found"}
	}
	if !daemonports.ExecutionPinned(audit.Target) {
		return &botsvc.BotRootCloseRefusal{Code: "close_not_proven"}
	}
	if audit.State != string(contract.CloseabilityStateSafe) && !onlyTerminalWorking(audit) {
		return botCloseAuditRefusal(audit)
	}
	reportID, field := s.explicitBotRootCloseProof(ctx, a, audit.Target)
	if field != "" && field != "work_follow_up_pending" {
		return &botsvc.BotRootCloseRefusal{Code: "close_blocked", Field: field}
	}
	queue := func() error {
		if err := botsvc.ChangeRootCloseRequest(ctx, s.runtime.Broker.Ledger.RootCloseJournal(), s.runtime.Broker.Ledger.Now, a.ID, reportID, a.BotOwner); err != nil {
			return err
		}
		s.runtime.WorkViewerChanged()
		return &botsvc.BotRootCloseRefusal{Code: "close_scheduled"}
	}
	if onlyTerminalWorking(audit) || field == "work_follow_up_pending" {
		return queue()
	}
	ctx, more := context.WithTimeout(ctx, daemonports.CloseBudget)
	defer more()
	s.runtime.RefreshWorkViewer(ctx, audit.Target)
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, caller, terminal)
		if refusal != nil && refusal.code == "session_not_found" {
			return app.Refusal{Code: refusal.code, Detail: refusal.message}
		}
		if refusal != nil || next.Version != audit.Version || next.RootAssignment != a.ID ||
			next.State != string(contract.CloseabilityStateSafe) {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read. Read its closeability again before closing."}
		}
		current, err := s.runtime.Broker.Coordination.RootAssignmentByID(ctx, a.ID)
		if err != nil || current.BotOwner == nil || current.Closure != nil {
			return app.Refusal{Code: "close_not_proven"}
		}
		id, field := s.explicitBotRootCloseProof(ctx, current, next.Target)
		if field != "" {
			return app.Refusal{Code: "close_blocked", Detail: field}
		}
		if id != reportID || current.BotOwner.WorkInputRevision != a.BotOwner.WorkInputRevision {
			return app.Refusal{Code: "close_not_proven"}
		}
		if code := s.runtime.WorkAutoCloseViewer(ctx, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		return ctx.Err()
	})
	closed, err := s.runtime.CloseActions(caller).CloseAudited(guarded, audit.Target)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) {
			if daemonports.CloseViewerDeferred(r.Code) || (r.Code == "close_blocked" && r.Detail == "work_follow_up_pending") {
				return queue()
			}
			switch r.Code {
			case "close_not_proven", "session_not_found":
				return &botsvc.BotRootCloseRefusal{Code: r.Code}
			case "close_blocked":
				return &botsvc.BotRootCloseRefusal{Code: r.Code, Field: r.Detail}
			}
		}
		return err
	}
	if err := s.runtime.RecordAuditedRootClosure(ctx, audit, closed, "close"); err != nil {
		return err
	}
	s.resolveBotWorkCloseNotice(ctx, a.ID, closed)
	return nil
}

func (s *Service) explicitBotRootCloseProof(ctx context.Context, a model.RootAssignment, row session.Session) (string, string) {
	if a.BotOwner == nil || a.BotOwner.DeliveredAt == 0 {
		return "", "work_report_missing_or_superseded"
	}
	acceptance, err := s.runtime.Store.Work.Items.WorkV2PendingAcceptanceForSessions(ctx, []string{row.ConversationID})
	if _, pending := acceptance[row.ConversationID]; err != nil || pending {
		return "", "work_acceptance_pending_or_unknown"
	}
	runs, err := s.runtime.Store.LatestEvents(ctx, app.EventRunLatest, []string{row.ConversationID})
	if err != nil {
		return "", "work_activity_unreadable"
	}
	delivery, _, code := s.runtime.RootCloseReport(ctx, a, row, runs[row.ConversationID].Seq, row.State == session.StateIdle)
	if code != "" && code != "work_follow_up_pending" {
		return "", code
	}
	if field := s.runtime.Broker.Close.ProveWorkAutoCloseRoot(ctx, a, row, delivery.Commit, delivery.Checkout, delivery.Evidence); field != "" {
		return "", field
	}
	return delivery.CloseKey(delivery.Seq), code
}

func botCloseAuditRefusal(audit agentCloseAudit) *botsvc.BotRootCloseRefusal {
	code := "closeability_unknown"
	if audit.State == string(contract.CloseabilityStateBlocked) {
		code = "close_blocked"
	}
	for _, reason := range audit.Reasons {
		if reason.Code != "" && reason.Code != "terminal_working" {
			return &botsvc.BotRootCloseRefusal{Code: code, Field: string(reason.Code)}
		}
	}
	return &botsvc.BotRootCloseRefusal{Code: code}
}

// CancelBotRoot stops a running Root opened by a Bot via message_work cancel.
// It verifies the terminal still belongs to this exact Root Assignment, then
// pins the conversation and process in the terminal write lane.
func (s *Service) CancelBotRoot(ctx context.Context, a model.RootAssignment, _ string) error {
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return &botsvc.BotRootCloseRefusal{Code: "session_not_found"}
	}
	caller := "bot"
	if a.BotOwner != nil {
		caller = "bot:" + a.BotOwner.Fence.Key.BotID
	}
	terminal := a.Executor.TerminalID
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		return &botsvc.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.RootAssignment != a.ID || !daemonports.ExecutionPinned(audit.Target) {
		return &botsvc.BotRootCloseRefusal{Code: "close_not_proven"}
	}
	ctx, more := context.WithTimeout(ctx, daemonports.CloseBudget)
	defer more()
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, caller, terminal)
		if refusal != nil || next.RootAssignment != a.ID || next.Version != audit.Version {
			return app.Refusal{Code: "close_not_proven"}
		}
		current, err := s.runtime.Broker.Coordination.RootAssignmentByID(ctx, a.ID)
		if err != nil || current.Closure != nil || current.BotOwner == nil || a.BotOwner == nil ||
			current.BotOwner.Fence != a.BotOwner.Fence || !s.cancelMatchesRootDelivery(ctx, current, next.Target) {
			return app.Refusal{Code: "close_not_proven"}
		}
		return ctx.Err()
	})
	closed, err := s.runtime.CloseActions(caller).CancelAudited(guarded, audit.Target)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) && (r.Code == "close_not_proven" || r.Code == "session_not_found") {
			return &botsvc.BotRootCloseRefusal{Code: r.Code}
		}
		return err
	}
	if err := s.runtime.RecordRootClosure(ctx, a.ID, closed, "cancelled", true); err != nil {
		return err
	}
	s.resolveBotWorkCloseNotice(ctx, a.ID, closed)
	return nil
}

func (s *Service) cancelMatchesRootDelivery(ctx context.Context, a model.RootAssignment, row session.Session) bool {
	if a.BotOwner.DeliveredAt == 0 {
		return true
	}
	reports, err := s.runtime.Store.LatestEvents(ctx, daemonports.EventSessionDelivered, []string{row.ID})
	var delivery daemonports.WorkRootCloseIdentity
	return err == nil && json.Unmarshal(reports[row.ID].Payload, &delivery) == nil &&
		delivery.ID == a.BotOwner.DeliveryID && delivery.At == a.BotOwner.DeliveredAt &&
		delivery.MatchesExecution(row, a.BriefedAt)
}

// CloseBotChild is the broker's CloseBotChild: a Bot closing a settled child
// Session through the same closeability audit, viewer checks, and Git proof
// that automatic close requires, never forced. If a transient check blocks
// immediate close (for example someone is viewing the Session), the idle
// sweep will recheck it after its grace period.
func (s *Service) CloseBotChild(ctx context.Context, r brokerstate.Record) error {
	if r.ChildTerminalID == "" || r.ChildConversationID == "" {
		return nil
	}
	caller := "bot"
	if r.AssistantOwner != nil && r.AssistantOwner.Fence.Key.BotID != "" {
		caller = "bot:" + r.AssistantOwner.Fence.Key.BotID
	}
	terminal := r.ChildTerminalID
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		if refusal.code == "session_not_found" {
			return nil
		}
		s.runtime.WorkViewerChanged()
		return &botsvc.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.Target.ConversationID != r.ChildConversationID {
		return nil
	}
	if !daemonports.ExecutionPinned(audit.Target) {
		return &botsvc.BotRootCloseRefusal{Code: "close_blocked", Field: "work_report_execution_unknown"}
	}
	if onlyTerminalWorking(audit) {
		if code := s.explicitChildCloseProof(ctx, r, audit.Target); code != "" {
			return &botsvc.BotRootCloseRefusal{Code: "close_blocked", Field: code}
		}
		if err := s.runtime.Broker.Close.RequestBotChildClose(ctx, r); err != nil {
			return err
		}
		s.runtime.WorkViewerChanged()
		return &botsvc.BotRootCloseRefusal{Code: "close_scheduled"}
	}
	if audit.State != string(contract.CloseabilityStateSafe) || audit.Target.State != session.StateIdle {
		return botCloseAuditRefusal(audit)
	}
	ctx, more := context.WithTimeout(ctx, daemonports.CloseBudget)
	defer more()
	s.runtime.RefreshWorkViewer(ctx, audit.Target)
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, caller, terminal)
		if refusal != nil && refusal.code == "session_not_found" {
			return app.Refusal{Code: refusal.code, Detail: refusal.message}
		}
		if refusal != nil || next.Version != audit.Version || next.Target.ConversationID != r.ChildConversationID ||
			next.State != string(contract.CloseabilityStateSafe) || next.Target.State != session.StateIdle || !daemonports.ExecutionPinned(next.Target) {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read."}
		}
		latest, _, err := s.runtime.Broker.Ledger.Record(ctx, r.ID)
		if err != nil {
			return app.Refusal{Code: "work_task_changed"}
		}
		if !latest.WorkCloseReportAt().Equal(r.WorkCloseReportAt()) {
			return app.Refusal{Code: "work_report_changed_or_in_grace"}
		}
		if code := s.explicitChildCloseProof(ctx, latest, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.runtime.WorkAutoCloseViewer(ctx, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		return ctx.Err()
	})
	closed, err := s.runtime.CloseActions(caller).CloseAudited(guarded, audit.Target)
	if err != nil {
		s.runtime.WorkViewerChanged()
		var refusal app.Refusal
		if errors.As(err, &refusal) {
			if daemonports.CloseViewerDeferred(refusal.Code) {
				if err := s.runtime.Broker.Close.RequestBotChildClose(ctx, r); err != nil {
					return err
				}
				return &botsvc.BotRootCloseRefusal{Code: "close_scheduled"}
			}
			return &botsvc.BotRootCloseRefusal{Code: "close_blocked", Field: refusal.Code}
		}
		return err
	}
	s.resolveBotWorkCloseNotice(ctx, r.ID, closed)
	s.RecordCloseEvent(context.WithoutCancel(ctx), "session.bot_closed", terminal, map[string]any{
		"work_id": r.ID, "conversation": r.ChildConversationID, "reason": "dispatcher_closed_safe",
	})
	return nil
}

func (s *Service) resolveBotWorkCloseNotice(ctx context.Context, id string, closed session.Session) {
	outcome, cancel := context.WithTimeout(context.WithoutCancel(ctx), daemonports.CloseBudget)
	defer cancel()
	ledger := s.runtime.Broker.Ledger
	if err := botsvc.ResolveWorkCloseNotice(outcome, ledger.RootSweepJournal(), ledger.Now, closed.ID, id, closed.ConversationID); err != nil {
		log.Printf("session close: could not clear the Bot's close card: %v", err)
	}
}

func (s *Service) explicitChildCloseProof(ctx context.Context, r brokerstate.Record, row session.Session) string {
	acceptance, err := s.runtime.Store.Work.Items.WorkV2PendingAcceptanceForSessions(ctx, []string{row.ConversationID})
	if _, pending := acceptance[row.ConversationID]; err != nil || pending {
		return "work_acceptance_pending_or_unknown"
	}
	runs, err := s.runtime.Store.LatestEvents(ctx, app.EventRunLatest, []string{row.ConversationID})
	if err != nil {
		return "work_activity_unreadable"
	}
	return s.runtime.ChildCloseProof(ctx, r, row, runs[row.ConversationID])
}
