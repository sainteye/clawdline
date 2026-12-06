package http

import (
	"context"
	"errors"
	"strconv"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// closeBotRoot is the broker's CloseBotRoot: a Bot closing a Root it opened
// with message_work close. It is the ordinary agent close: the same audit,
// additionally verifies the current Root delivery and Git state. Only a
// Session with its final reply still in progress can be queued.
func (s *Server) closeBotRoot(ctx context.Context, a orchestrator.RootAssignment) error {
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	caller := "bot"
	if a.BotOwner != nil {
		caller = "bot:" + a.BotOwner.Fence.Key.BotID
	}
	terminal := a.Executor.TerminalID
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		return &orchestrator.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.RootAssignment != a.ID {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	if audit.State != string(contract.CloseabilityStateSafe) && !onlyTerminalWorking(audit) {
		return botCloseAuditRefusal(audit)
	}
	reportID, field := s.explicitBotRootCloseProof(ctx, a, audit.Target)
	if field != "" {
		return &orchestrator.BotRootCloseRefusal{Code: "close_blocked", Field: field}
	}
	if onlyTerminalWorking(audit) {
		if err := s.broker.RequestBotRootClose(ctx, a, reportID); err != nil {
			return err
		}
		s.workClose.changed()
		return &orchestrator.BotRootCloseRefusal{Code: "close_scheduled"}
	}
	ctx, more := context.WithTimeout(ctx, closeBudget)
	defer more()
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, caller, terminal)
		if refusal != nil && refusal.code == "session_not_found" {
			return app.Refusal{Code: refusal.code, Detail: refusal.message}
		}
		if refusal != nil || next.Version != audit.Version || next.RootAssignment != a.ID ||
			next.State != string(contract.CloseabilityStateSafe) {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read. Read its closeability again before closing."}
		}
		current, err := s.broker.RootAssignmentByID(ctx, a.ID)
		if err != nil || current.BotOwner == nil || current.Closure != nil {
			return app.Refusal{Code: "close_not_proven"}
		}
		id, field := s.explicitBotRootCloseProof(ctx, current, next.Target)
		if field != "" {
			return app.Refusal{Code: "close_blocked", Detail: field}
		}
		if id != reportID {
			return app.Refusal{Code: "close_not_proven"}
		}
		return nil
	})
	closed, err := s.closeActionsAs(caller).CloseAudited(guarded, audit.Target)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) {
			switch r.Code {
			case "close_not_proven", "session_not_found":
				return &orchestrator.BotRootCloseRefusal{Code: r.Code}
			case "close_blocked":
				return &orchestrator.BotRootCloseRefusal{Code: r.Code, Field: r.Detail}
			}
		}
		return err
	}
	return s.recordAuditedRootClosure(ctx, audit, closed, "close")
}

func (s *Server) explicitBotRootCloseProof(ctx context.Context, a orchestrator.RootAssignment, row session.Session) (string, string) {
	if a.BotOwner == nil || a.BotOwner.DeliveredAt == 0 {
		return "", "work_report_missing_or_superseded"
	}
	acceptance, err := s.store.WorkV2PendingAcceptanceForSessions(ctx, []string{row.ConversationID})
	if _, pending := acceptance[row.ConversationID]; err != nil || pending {
		return "", "work_acceptance_pending_or_unknown"
	}
	runs, err := s.store.LatestEvents(ctx, app.EventRunLatest, []string{row.ConversationID})
	if err != nil {
		return "", "work_activity_unreadable"
	}
	delivery, _, code := s.rootCloseReport(ctx, a, row, runs[row.ConversationID].Seq, row.State == session.StateIdle)
	if code != "" {
		return "", code
	}
	id := delivery.ID
	if id == "" {
		id = "legacy:" + strconv.FormatInt(delivery.Seq, 10)
	}
	return id, s.broker.ProveWorkAutoCloseRoot(ctx, a, row, delivery.Commit, delivery.Checkout, delivery.Evidence)
}

func botCloseAuditRefusal(audit agentCloseAudit) *orchestrator.BotRootCloseRefusal {
	code := "closeability_unknown"
	if audit.State == string(contract.CloseabilityStateBlocked) {
		code = "close_blocked"
	}
	for _, reason := range audit.Reasons {
		if reason.Code != "" && reason.Code != "terminal_working" {
			return &orchestrator.BotRootCloseRefusal{Code: code, Field: string(reason.Code)}
		}
	}
	return &orchestrator.BotRootCloseRefusal{Code: code}
}

// cancelBotRoot stops a running Root opened by a Bot via message_work cancel.
// It verifies the terminal still belongs to this exact Root Assignment, then
// pins the process identity on ClosePinned so a reused terminal is never stopped.
func (s *Server) cancelBotRoot(ctx context.Context, a orchestrator.RootAssignment, _ string) error {
	if a.Executor == nil || a.Executor.TerminalID == "" {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	caller := "bot"
	if a.BotOwner != nil {
		caller = "bot:" + a.BotOwner.Fence.Key.BotID
	}
	terminal := a.Executor.TerminalID
	audit, refusal := s.agentAuditClose(ctx, caller, terminal)
	if refusal != nil {
		return &orchestrator.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.RootAssignment != a.ID {
		return &orchestrator.BotRootCloseRefusal{Code: "session_not_found"}
	}
	ctx, more := context.WithTimeout(ctx, closeBudget)
	defer more()
	closed, err := s.closeActionsAs(caller).ClosePinned(ctx, audit.Target.ID, true, audit.Target.PID, audit.Target.ExpectedStart)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) && (r.Code == "close_not_proven" || r.Code == "session_not_found") {
			return &orchestrator.BotRootCloseRefusal{Code: r.Code}
		}
		return err
	}
	return s.recordRootClosure(ctx, a.ID, closed, "cancelled", true)
}

// closeBotChild is the broker's CloseBotChild: a Bot closing a settled child
// Session through the same closeability audit, viewer checks, and Git proof
// that automatic close requires, never forced. If a transient check blocks
// immediate close (for example someone is viewing the Session), the idle
// sweep will recheck it after its grace period.
func (s *Server) closeBotChild(ctx context.Context, r orchestrator.Record) error {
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
		s.workClose.changed()
		return &orchestrator.BotRootCloseRefusal{Code: refusal.code}
	}
	if audit.Target.ConversationID != r.ChildConversationID {
		return nil
	}
	if !executionPinned(audit.Target) {
		return &orchestrator.BotRootCloseRefusal{Code: "close_blocked", Field: "work_report_execution_unknown"}
	}
	if onlyTerminalWorking(audit) {
		if code := s.explicitChildCloseProof(ctx, r, audit.Target); code != "" {
			return &orchestrator.BotRootCloseRefusal{Code: "close_blocked", Field: code}
		}
		if err := s.broker.RequestBotChildClose(ctx, r); err != nil {
			return err
		}
		s.workClose.changed()
		return &orchestrator.BotRootCloseRefusal{Code: "close_scheduled"}
	}
	if audit.State != string(contract.CloseabilityStateSafe) || audit.Target.State != session.StateIdle {
		return botCloseAuditRefusal(audit)
	}
	ctx, more := context.WithTimeout(ctx, closeBudget)
	defer more()
	s.refreshWorkAutoCloseViewer(ctx, audit.Target)
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, caller, terminal)
		if refusal != nil && refusal.code == "session_not_found" {
			return app.Refusal{Code: refusal.code, Detail: refusal.message}
		}
		if refusal != nil || next.Version != audit.Version || next.Target.ConversationID != r.ChildConversationID ||
			next.State != string(contract.CloseabilityStateSafe) || next.Target.State != session.StateIdle || !executionPinned(next.Target) {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read."}
		}
		if code := s.workAutoCloseViewer(ctx, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		latest, _, err := s.broker.Record(ctx, r.ID)
		if err != nil {
			return app.Refusal{Code: "work_task_changed"}
		}
		if !latest.WorkCloseReportAt().Equal(r.WorkCloseReportAt()) {
			return app.Refusal{Code: "work_report_changed_or_in_grace"}
		}
		if code := s.explicitChildCloseProof(ctx, latest, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		return ctx.Err()
	})
	if _, err := s.closeActionsAs(caller).CloseAudited(guarded, audit.Target); err != nil {
		s.workClose.changed()
		var refusal app.Refusal
		if errors.As(err, &refusal) {
			return &orchestrator.BotRootCloseRefusal{Code: "close_blocked", Field: refusal.Code}
		}
		return err
	}
	s.recordCloseEvent(context.WithoutCancel(ctx), "session.bot_closed", terminal, map[string]any{
		"work_id": r.ID, "conversation": r.ChildConversationID, "reason": "dispatcher_closed_safe",
	})
	return nil
}

func (s *Server) explicitChildCloseProof(ctx context.Context, r orchestrator.Record, row session.Session) string {
	acceptance, err := s.store.WorkV2PendingAcceptanceForSessions(ctx, []string{row.ConversationID})
	if _, pending := acceptance[row.ConversationID]; err != nil || pending {
		return "work_acceptance_pending_or_unknown"
	}
	runs, err := s.store.LatestEvents(ctx, app.EventRunLatest, []string{row.ConversationID})
	if err != nil {
		return "work_activity_unreadable"
	}
	return s.childCloseProof(ctx, r, row, runs[row.ConversationID])
}
