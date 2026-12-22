package projectassistant

import "time"

// A turn's lifecycle fields change only here: State, Steering, SteerFallback,
// QueueEditID, JoinedTurnID, Failure and StartedAt. A turn is created with
// its initial state (and, if it starts failed, its failure); every later
// change is one of the methods below, and
// each result is checked against TurnMoveAllowed, the table the store also
// applies to every written turn. TestOnlyTheTransitionFileWritesTurnLifecycle
// (internal/config) fails when another production file assigns these fields.
// docs/formal-verification/bot-steer-settlement models the steering moves.

// TurnMoveAllowed reports whether a turn may go from old to next. Beyond the
// state table in CanTransition, three moves depend on the turn itself:
//   - queued to unknown only when a steer's answer is lost, so a queued turn
//     that never reached the agent cannot be marked uncertain;
//   - running or waiting to queued only for bounded restart recovery, or a
//     running routine with a not-started proof checked by the store;
//   - queued to succeeded only when the turn names the turn it joined (the
//     store checks that the named turn is a started turn of this conversation).
func TurnMoveAllowed(old, next Turn) bool {
	if old.State == next.State {
		return true
	}
	switch {
	case old.State == TurnQueued && next.State == TurnUnknown:
		return old.Steering && !next.Steering || RestartRecoveryQueued(old)
	case (old.State == TurnRunning || old.State == TurnWaitingPermission) && next.State == TurnQueued && next.RestartAttempts > old.RestartAttempts:
		return old.StartedAt != nil && RestartableChatTurn(old) && next.RestartAttempts == old.RestartAttempts+1 && next.RestartAttempts <= MaxTurnRestartAttempts
	case old.State == TurnRunning && next.State == TurnQueued:
		return next.RoutineRunID != "" && len(old.Attempts) == 0
	}
	return CanTransition(old.State, next.State)
}

func (t Turn) moved(next Turn) (Turn, error) {
	if !TurnMoveAllowed(t, next) {
		return t, fail(StaleVersion, "turn_state")
	}
	return next, nil
}

// StartSteer records that a queued message is being steered into the
// running turn. It is durable before any native call.
func (t Turn) StartSteer() (Turn, error) {
	if t.State != TurnQueued || t.Steering {
		return t, fail(StaleVersion, "turn_state")
	}
	t.Steering = true
	return t, nil
}

// RecordSteerFallback says why an automatic steer left the message queued.
func (t Turn) RecordSteerFallback(reason SteerFallback) (Turn, error) {
	if t.State != TurnQueued || t.Steering {
		return t, fail(StaleVersion, "turn_state")
	}
	t.SteerFallback = reason
	return t, nil
}

// SettleSteer applies the agent's answer to a steer: joined into a running
// turn, or left queued with an optional reason.
func (t Turn) SettleSteer(joinedTurnID string, reason SteerFallback) (Turn, error) {
	if t.State != TurnQueued || !t.Steering {
		return t, fail(StaleVersion, "turn_state")
	}
	next := t
	next.Steering = false
	if reason != "" {
		next.SteerFallback = reason
	}
	if joinedTurnID != "" {
		next.State, next.JoinedTurnID, next.SteerFallback = TurnSucceeded, joinedTurnID, ""
	}
	return t.moved(next)
}

// Start begins an attempt of the turn; the first start records its time.
func (t Turn) Start(at time.Time) (Turn, error) {
	next := t
	next.State, next.SteerFallback = TurnRunning, ""
	if next.StartedAt == nil {
		next.StartedAt = &at
	}
	return t.moved(next)
}

// WaitForPermission marks a running turn as waiting for a permission answer.
func (t Turn) WaitForPermission() (Turn, error) {
	next := t
	next.State = TurnWaitingPermission
	return t.moved(next)
}

// ResumeAfterPermission returns a turn to running once no permission waits.
func (t Turn) ResumeAfterPermission() (Turn, error) {
	next := t
	next.State = TurnRunning
	return t.moved(next)
}

// Finish ends the turn in state, clearing every queue marker. A non-nil
// failure replaces the turn's failure.
func (t Turn) Finish(state TurnState, failure *Failure) (Turn, error) {
	next := t
	next.SupplementSteerUnknown = next.SupplementSteerUnknown || t.ExchangeSupplement && t.Steering && state == TurnUnknown
	next.State, next.QueueEditID, next.Steering, next.SteerFallback = state, "", false, ""
	if failure != nil {
		next.Failure = failure
	}
	return t.moved(next)
}

// Quiesce ends a turn that a stop, shutdown or disabled project interrupts.
// Its steer fallback reason is kept, as the stored row always kept it; the
// read view shows a reason only on a queued turn.
func (t Turn) Quiesce(state TurnState, failure Failure) (Turn, error) {
	next := t
	next.SupplementSteerUnknown = next.SupplementSteerUnknown || t.ExchangeSupplement && t.Steering && state == TurnUnknown
	next.State, next.QueueEditID, next.Steering = state, "", false
	next.Failure = &failure
	return t.moved(next)
}

// BeginQueueEdit holds a queued, never-started message for editing.
func (t Turn) BeginQueueEdit(editID string) Turn {
	t.QueueEditID = editID
	return t
}

// EndQueueEdit releases a message held for editing, saved or not.
func (t Turn) EndQueueEdit() Turn {
	t.QueueEditID = ""
	return t
}

// SettleUnknown closes an unknown turn as failed without running it again;
// field records why (acknowledged, restart resumed, not repeated).
func (t Turn) SettleUnknown(field string) (Turn, error) {
	if t.State != TurnUnknown {
		return t, fail(StaleVersion, "turn_state")
	}
	detail := ""
	if t.Failure != nil {
		detail = t.Failure.Detail
	}
	next := t
	next.State = TurnFailed
	next.Failure = &Failure{Code: ExecutionEffectUnknown, Field: field, Detail: detail}
	return t.moved(next)
}

// AcknowledgeUnknown is the person's acknowledgement of an unknown turn.
// Callers pass only unknown turns; any other turn is returned unchanged.
func (t Turn) AcknowledgeUnknown() Turn {
	if next, err := t.SettleUnknown("acknowledged"); err == nil {
		return next
	}
	return t
}

// RetryNotStarted puts a routine turn that never started back in the queue.
func (t Turn) RetryNotStarted() (Turn, error) {
	next := t
	next.State = TurnQueued
	return t.moved(next)
}

// RequeueAfterRestart reserves one recovery before any new provider effect.
func (t Turn) RequeueAfterRestart() (Turn, error) {
	next := t
	next.State = TurnQueued
	next.RestartAttempts++
	next.RestartFrom = t.Fence
	return t.moved(next)
}
