package http

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// closeBotRoot is the broker's CloseBotRoot: a Bot closing a Root it opened
// with message_work close. It is the ordinary agent close: the same audit,
// a safe Session only, rechecked inside the terminal's lane, never forced.
// The one Root-specific check is that the terminal still runs that Root, so
// the closure receipt is written to the right Root Assignment.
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
	switch audit.State {
	case string(contract.CloseabilityStateSafe):
	case string(contract.CloseabilityStateBlocked):
		return &orchestrator.BotRootCloseRefusal{Code: "close_blocked"}
	default:
		return &orchestrator.BotRootCloseRefusal{Code: "closeability_unknown"}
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
		return nil
	})
	closed, err := s.closeActionsAs(caller).CloseAudited(guarded, audit.Target)
	if err != nil {
		var r app.Refusal
		if errors.As(err, &r) && (r.Code == "close_not_proven" || r.Code == "session_not_found") {
			return &orchestrator.BotRootCloseRefusal{Code: r.Code}
		}
		return err
	}
	return s.recordAuditedRootClosure(ctx, audit, closed, "close")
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
	if audit.State != string(contract.CloseabilityStateSafe) || audit.Target.State != session.StateIdle || audit.Target.ExpectedStart.IsZero() {
		s.workClose.changed()
		return &orchestrator.BotRootCloseRefusal{Code: "close_blocked"}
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
			next.State != string(contract.CloseabilityStateSafe) || next.Target.State != session.StateIdle || next.Target.ExpectedStart.IsZero() {
			return app.Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read."}
		}
		if code := s.workAutoCloseViewer(ctx, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		latest, _, err := s.broker.Record(ctx, r.ID)
		if err != nil {
			return app.Refusal{Code: "work_task_changed"}
		}
		if code := s.broker.ProveWorkAutoCloseChild(ctx, latest); code != "" {
			return app.Refusal{Code: code}
		}
		return ctx.Err()
	})
	if _, err := s.closeActionsAs(caller).CloseAudited(guarded, audit.Target); err != nil {
		s.workClose.changed()
		return err
	}
	s.recordCloseEvent(context.WithoutCancel(ctx), "session.bot_closed", terminal, map[string]any{
		"work_id": r.ID, "conversation": r.ChildConversationID, "reason": "dispatcher_closed_safe",
	})
	return nil
}
