package projectassistant

import pa "github.com/sainteye/clawdline/internal/domain/projectassistant"

// finishFailure is the failure a turn ends with, or nil when nothing failed.
// An unknown outcome keeps a planned restart's recovery marker, and a turn
// whose steer was in flight says so; other failures keep allowlisted
// diagnostics without changing their effect state.
func (r *Engine) finishFailure(a *runtimeActor, t pa.Turn, state pa.TurnState, cause error) *pa.Failure {
	if cause == nil {
		return nil
	}
	wasSteering := t.Steering
	field := "execution"
	if state == pa.TurnUnknown {
		r.mu.Lock()
		retained := a.owner.isRetained()
		r.mu.Unlock()
		field = r.unknownField()
		if field == RestartField && restartOrigin(t) && !retained && a.sessionState.handle() == nil && !a.sessionState.isOpening() && !wasSteering {
			field = RestartConfirmedField
		}
	}
	// Preserve a planned restart's recovery marker. Other interruptions
	// retain allowlisted diagnostics without changing their effect state.
	if field == "execution" {
		field = executionFailureField(cause)
	}
	if state == pa.TurnUnknown && wasSteering {
		field = pa.SteerUnknownField
	}
	return &pa.Failure{Code: pa.Code(cause), Field: field}
}
