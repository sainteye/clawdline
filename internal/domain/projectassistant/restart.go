package projectassistant

import "strings"

const RestartContinuationPrefix = "runtime-resume-"
const RestartResumedField = "restart_resumed"
const RoutineRestartInterrupted = "routine_restart_interrupted"
const NoticeRoutineUnknown = "routine_unknown"
const SteerUnknownField = "steer_unknown"

// MaxTurnRestartAttempts bounds automatic recovery of one logical turn.
const MaxTurnRestartAttempts = 1

// RestartableChatTurn covers work whose ownership is durable in the Bot chat.
// Room, routine, network and decision work have distinct execution contracts.
func RestartableChatTurn(t Turn) bool {
	if t.Room != nil || t.Network != nil || t.RoutineRunID != "" || t.DecisionExchangeID != "" || t.Steering {
		return false
	}
	return DirectUserTurn(t) || IsLeadCallTurn(t) || t.Origin == BotRequestOrigin || t.Origin == BotReplyOrigin
}

// RoutineUnknownTurnUnresolved reports whether a routine run's owning turn
// still holds the per-routine unknown barrier. Settled turns (such as failed
// after AcknowledgeUnknown) and prior worker turns recorded as TurnUnknown
// with RoutineRestartInterrupted (confirmed closed on a planned restart) do
// not block subsequent scheduled runs or webhooks.
func RoutineUnknownTurnUnresolved(t Turn) bool {
	field := ""
	if t.Failure != nil {
		field = t.Failure.Field
	}
	return RoutineUnknownStateUnresolved(t.State, field)
}

// RoutineUnknownStateUnresolved evaluates the per-routine unknown barrier from
// projected turn state and failure field without loading a full Turn aggregate.
func RoutineUnknownStateUnresolved(state TurnState, failureField string) bool {
	return state == TurnUnknown && failureField != RoutineRestartInterrupted
}

// RestartRecoveryQueued keeps the original admission and start time visible.
func RestartRecoveryQueued(t Turn) bool {
	return t.State == TurnQueued && t.RestartAttempts > 0
}

// HasExecutionFence checks durable provenance. Only Fence can admit a new
// execution or authorize a model or tool call.
func (t Turn) HasExecutionFence(f Fence) bool {
	return t.Fence == f || t.RestartAttempts > 0 && t.RestartFrom == f
}

// RestartSessionMode is the restricted native mode required for recovery.
func RestartSessionMode(agent Agent) string {
	switch agent {
	case ClaudeCode, Gemini:
		return "plan"
	case Codex:
		return "read-only"
	default:
		return ""
	}
}

// RestartNotRepeatedField marks a turn a restart interrupted that was settled
// without a continuation so the queue behind it could run. Its effect stays
// unknown; it was never repeated.
const RestartNotRepeatedField = "restart_not_repeated"

// NoticeRestartNotRepeated is the key of the chat notice for such a turn;
// Cause is the interrupted turn's ID.
const NoticeRestartNotRepeated = "restart_not_repeated"

func RestartSourceTurn(turn Turn) string {
	if turn.Origin != HostNoticeOrigin || turn.RoutineRunID != "" || turn.Room != nil || turn.Network != nil {
		return ""
	}
	id, ok := strings.CutPrefix(turn.IdempotencyKey, RestartContinuationPrefix)
	if !ok {
		return ""
	}
	return id
}

// RestartReadOnlyTurn reports whether a turn is a daemon-restart recovery
// attempt (either an in-place retry with RestartAttempts > 0 or a
// runtime-resume-* host-notice continuation) and must therefore stay read-only
// across native session mode, tool binding, broker actor signing, callbacks,
// and runtime event handling.
func RestartReadOnlyTurn(turn Turn) bool {
	return turn.RestartAttempts > 0 || RestartSourceTurn(turn) != "" && !turn.ManualResume
}

// QueuedChatRestartWork is already admitted work whose original execution
// has not begun. Other origins have their own recovery and authority rules.
func QueuedChatRestartWork(turn Turn) bool {
	if turn.State != TurnQueued || turn.StartedAt != nil || turn.Steering {
		return false
	}
	return turn.ExchangeSupplement ||
		turn.Origin == BotRequestOrigin && turn.MainPeerRequest && turn.Room == nil && turn.Network == nil && turn.DecisionExchangeID == "" && turn.RoutineRunID == "" ||
		QueuedWorkCompletion(turn) || DiscoveryHandoffWork(turn) != "" || RestartSourceTurn(turn) != "" ||
		(turn.Origin == UserOrigin || turn.Origin == "") && turn.Room == nil && turn.Network == nil && turn.DecisionExchangeID == "" && turn.RoutineRunID == ""
}

// HeldAutomaticWork is queued automatic work a person's message that
// released a restart hold may run ahead of: a host notice such as a work
// review, or another Bot's request or reply. It never names the person's own
// messages, a restart continuation, room or network work, or a held edit.
func HeldAutomaticWork(t Turn) bool {
	if t.State != TurnQueued && t.State != TurnAccepted || t.StartedAt != nil || t.Steering || t.QueueEditID != "" ||
		t.Room != nil || t.Network != nil || RestartSourceTurn(t) != "" {
		return false
	}
	return t.Origin == HostNoticeOrigin || t.Origin == BotRequestOrigin || t.Origin == BotReplyOrigin
}

// OrderQueue moves each queued turn that released a restart hold ahead of
// the automatic work directly before it, keeping every other relative order.
// turns must already be in admission order.
func OrderQueue(turns []Turn) []Turn {
	for i := range turns {
		t := turns[i]
		if !t.ReleasedRestart || t.State != TurnQueued && t.State != TurnAccepted || t.StartedAt != nil {
			continue
		}
		j := i
		for j > 0 && HeldAutomaticWork(turns[j-1]) {
			j--
		}
		if j < i {
			copy(turns[j+1:i+1], turns[j:i])
			turns[j] = t
		}
	}
	return turns
}
