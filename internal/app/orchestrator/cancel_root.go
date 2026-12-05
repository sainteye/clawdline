package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type rootLaunchEffortKey struct{}

func withRootLaunchEffort(ctx context.Context, effort string) context.Context {
	if effort == "" {
		return ctx
	}
	return context.WithValue(ctx, rootLaunchEffortKey{}, effort)
}

func rootLaunchEffort(ctx context.Context) string {
	v, _ := ctx.Value(rootLaunchEffortKey{}).(string)
	return v
}

// briefIfLive checks whether the task was already cancelled while its terminal
// was opening; if so, it closes the newly opened terminal without briefing.
func (b *Broker) briefIfLive(ctx context.Context, r Record) error {
	if cur, _, err := b.Record(ctx, r.ID); err == nil && cur.State.Terminal() {
		b.closeJustOpenedChild(ctx, r)
		return unbriefed{errors.New("task already terminal during launch")}
	}
	return b.brief(ctx, r)
}

func (b *Broker) finishRootAssignment(ctx context.Context, a RootAssignment, req RootAssignmentRequest, dir string) RootAssignment {
	id := a.ID
	if cur, err := b.RootAssignmentByID(ctx, id); err == nil && (cur.State == AssignmentFailed || cur.Closure != nil) {
		return cur
	}
	model := a.Model
	if model == "default" {
		model = ""
	}
	launchCtx := withRootLaunchEffort(ctx, a.ReasoningEffort)
	opened, err := b.openSession(launchCtx, a.ProjectDir, sessionName("root", id), a.Assistant, model, req.Persona, []string{dir})
	if err != nil {
		out, _ := b.recordAssignmentOutcome(ctx, id, "root_assignment.failed", func(x *RootAssignment) {
			if x.State == AssignmentFailed || x.Closure != nil {
				return
			}
			x.State, x.Failure = AssignmentFailed, "terminal_open_failed: "+err.Error()
		})
		return out
	}
	cancelledDuringLaunch := false
	a, _ = b.recordAssignmentOutcome(ctx, id, "root_assignment.terminal_opened", func(x *RootAssignment) {
		if x.State == AssignmentFailed || x.Closure != nil {
			cancelledDuringLaunch = true
			return
		}
		x.State, x.Executor = AssignmentTerminalOpened, &opened
	})
	if cancelledDuringLaunch {
		b.closeCancelledRootSession(ctx, a, opened)
		return a
	}
	if err := b.waitComposerOrDialog(ctx, opened.TerminalID, a.Assistant, composerWait); err != nil {
		if errors.Is(err, errShowingDialog) {
			a, _ = b.recordAssignmentOutcome(ctx, id, "root_assignment.awaiting_dialog", func(x *RootAssignment) {
				if x.State == AssignmentFailed || x.Closure != nil {
					return
				}
				x.State, x.AwaitingDialogSince = AssignmentAwaitingDialog, b.now().Unix()
			})
			return a
		}
		if cur, rerr := b.RootAssignmentByID(ctx, id); rerr == nil && (cur.State == AssignmentFailed || cur.Closure != nil) {
			return cur
		}
		return b.failAssignment(ctx, id, "brief_failed: "+err.Error())
	}
	if cur, rerr := b.RootAssignmentByID(ctx, id); rerr == nil && (cur.State == AssignmentFailed || cur.Closure != nil) {
		b.closeCancelledRootSession(ctx, cur, opened)
		return cur
	}
	if briefed, err := b.briefAssignment(ctx, a); err != nil {
		if cur, rerr := b.RootAssignmentByID(ctx, id); rerr == nil && (cur.State == AssignmentFailed || cur.Closure != nil) {
			return cur
		}
		a = b.failAssignment(ctx, id, "brief_failed: "+err.Error())
	} else {
		a = briefed
	}
	return a
}

// closeCancelledRootSession closes a Session that finishRootAssignment opened
// after cancellation had already won the durable assignment state.
func (b *Broker) closeCancelledRootSession(ctx context.Context, a RootAssignment, opened openedSession) {
	if opened.TerminalID == "" {
		return
	}
	target := a
	target.Executor = &opened
	if cancelBotRoot := b.cancelBotRootFn(); cancelBotRoot != nil {
		_ = cancelBotRoot(ctx, target, "cancelled during launch")
		return
	}
	if opened.Backend == "tmux" && b.Launcher != nil {
		_, _ = b.Launcher.CloseTmuxSession(ctx, opened.TerminalID, sessionName("root", a.ID))
	}
}

// closeJustOpenedChild closes a terminal tab opened by spawn after the task
// was already settled (e.g. cancelled mid-launch).
func (b *Broker) closeJustOpenedChild(ctx context.Context, r Record) {
	if b.Launcher == nil || r.ChildTerminalID == "" {
		return
	}
	switch r.ChildBackend {
	case "tmux":
		_, _ = b.Launcher.CloseTmuxSession(ctx, r.ChildTerminalID, ChildSessionName(r.ID))
	case "iterm":
		if closer, ok := b.Launcher.(itermCloser); ok {
			_, _ = closer.CloseITermChild(ctx, r.ChildTerminalID, b.now())
		}
	}
}

// stopChildBeforeCancel attempts to stop a live worker before settlement
// releases its claims. On error, the caller must keep the task live and claims
// intact rather than reporting an unconfirmed cancellation.
func (b *Broker) stopChildBeforeCancel(ctx context.Context, r Record) (stopped bool, err error) {
	if r.ChildTerminalID == "" || r.Callback != nil {
		return false, nil
	}
	switch r.ChildBackend {
	case "owned":
		if r.ChildConversationID == "" {
			// Still binding native conversation; owned_child.go checks
			// held.State.Terminal() and closes it as soon as OpenOwnedChild returns.
			return false, nil
		}
		if !b.canCloseOwnedChild() {
			return false, errors.New("owned_child_close_unavailable")
		}
		if err := b.OwnedChildren.CloseChild(ctx, r.ChildTerminalID, r.ChildConversationID, childCWD(r)); err != nil {
			return false, err
		}
		return true, nil
	case "tmux":
		if b.Launcher == nil {
			return false, errors.New("launcher_unavailable")
		}
		if _, err := b.Launcher.CloseTmuxSession(ctx, r.ChildTerminalID, ChildSessionName(r.ID)); err != nil {
			return false, err
		}
		return true, nil
	case "iterm":
		closer, ok := b.Launcher.(itermCloser)
		if !ok {
			return false, errors.New("iterm_close_unavailable")
		}
		if _, err := closer.CloseITermChild(ctx, r.ChildTerminalID, b.now()); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, nil
	}
}

// cancelRootAssignment is the shared Root cancellation path used by both MCP
// message_work(cancel=true) and CLI `clawdline task cancel`.
func (b *Broker) cancelRootAssignment(ctx context.Context, a RootAssignment, reason string) (updated RootAssignment, replayed bool, err error) {
	if a.State == AssignmentFailed && a.Closure != nil && a.Closure.Method == "cancelled" {
		return a, true, nil
	}
	if a.Closure != nil || a.State == AssignmentFailed || (a.BotOwner != nil && a.BotOwner.DeliveredAt > 0) {
		return RootAssignment{}, false, assistantFailure(pa.Expired, "work_finished")
	}
	if a.Executor == nil || a.Executor.TerminalID == "" {
		res, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *RootAssignment) {
			if x.Closure != nil || x.State == AssignmentFailed {
				return
			}
			x.State = AssignmentFailed
			x.Failure = "cancelled: " + reason
			x.Closure = &RootAssignmentClosure{Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.now().Unix()}
		})
		if recErr != nil {
			return RootAssignment{}, false, assistantFailure(pa.OutcomeUnknown, "root_cancel")
		}
		if res.Executor != nil && res.Executor.TerminalID != "" && res.Closure == nil {
			// Launcher bound Executor concurrently; fall through to stop it.
			a = res
		} else {
			return res, false, nil
		}
	}
	cancelBotRoot := b.cancelBotRootFn()
	if cancelBotRoot == nil {
		return RootAssignment{}, false, assistantFailure(pa.Unsupported, "root_cancel")
	}
	if err := cancelBotRoot(ctx, a, reason); err != nil {
		if closed, readErr := b.RootAssignmentByID(ctx, a.ID); readErr == nil && closed.State == AssignmentFailed && closed.Closure != nil && closed.Closure.Method == "cancelled" {
			return closed, true, nil
		}
		var refusal *BotRootCloseRefusal
		if errors.As(err, &refusal) && refusal.Code == "session_not_found" {
			res, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *RootAssignment) {
				if x.Closure != nil {
					return
				}
				x.State = AssignmentFailed
				x.Failure = "cancelled: " + reason
				x.Closure = &RootAssignmentClosure{TerminalID: a.Executor.TerminalID, Method: "cancelled", Forced: true, Safe: false, ClosedAt: b.now().Unix()}
			})
			if recErr == nil {
				return res, false, nil
			}
		}
		return RootAssignment{}, false, assistantFailure(pa.OutcomeUnknown, "root_cancel")
	}
	res, recErr := b.recordAssignmentOutcome(ctx, a.ID, "root_assignment.cancelled", func(x *RootAssignment) {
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
		return RootAssignment{}, false, assistantFailure(pa.OutcomeUnknown, "root_cancel")
	}
	return res, false, nil
}

// cancelRootViaCLI lets `clawdline task cancel <root-id> --reason ...` cancel
// a Bot-opened Root using the same owning-Bot / person authority as child cancel.
func (b *Broker) cancelRootViaCLI(ctx context.Context, a RootAssignment, reason string, c CancelCaller) (Cancelled, error) {
	if a.BotOwner == nil {
		return Cancelled{}, refuse(http.StatusNotFound, "task_not_found", "No task named "+a.ID+".")
	}
	who := ""
	switch {
	case c.Person:
		who = "the person"
	default:
		conversation := strings.TrimSpace(c.SessionID)
		if c.Capability != "" || conversation == "" {
			return Cancelled{}, refuse(http.StatusForbidden, "not_task_root",
				"Only the person, from the console, or the Bot that opened this Root may cancel it.")
		}
		bot, ok := b.runningBot(ctx, conversation)
		if !ok || bot.Key != a.BotOwner.Fence.Key {
			return Cancelled{}, refuse(http.StatusForbidden, "not_task_root",
				"Only the person, from the console, or the Bot that opened this Root may cancel it.")
		}
		who = strings.TrimSpace(bot.Name)
		if who == "" {
			who = "its Bot"
		} else {
			who = "Bot " + who
		}
	}
	updated, replayed, err := b.cancelRootAssignment(ctx, a, reason)
	if err != nil {
		if pa.Code(err) == pa.Expired {
			return Cancelled{}, refuseRawWith(http.StatusConflict, "task_already_terminal",
				"Root "+a.ID+" has already ended; there is nothing to cancel.", map[string]any{"state": a.State})
		}
		return Cancelled{}, refuse(http.StatusServiceUnavailable, "root_cancel_failed", err.Error())
	}
	return Cancelled{
		Record: Record{
			ID:        updated.ID,
			Title:     updated.Label,
			Assistant: updated.Assistant,
			State:     StateCancelled,
			Verdict:   "Cancelled by " + who + ": " + reason,
		},
		Replayed: replayed,
	}, nil
}
