package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// routineDueMap returns the set of routine runs whose NotBefore time is still
// in the future, so future-scheduled routine turns never head-of-line block
// ready work-result reviews or direct user turns.
func (r *Engine) routineNotDueSet(key pa.BotKey) (map[string]bool, bool) {
	x, err := r.o.Repository.Export(context.Background(), key)
	if err != nil {
		return nil, false
	}
	now := r.o.Clock()
	out := map[string]bool{}
	for _, run := range x.RoutineRuns {
		if run.NotBefore.After(now) {
			out[run.ID] = true
		}
	}
	return out, true
}

// preferQueuedTurn reports whether candidate should run ahead of current.
func preferQueuedTurn(current, candidate pa.Turn) bool {
	if pa.IsWorkReminderTurn(current) && (pa.IsWorkResultTurn(candidate) || pa.DirectUserTurn(candidate)) {
		return true
	}
	return current.MainPeerRequest && pa.DirectUserTurn(candidate)
}
