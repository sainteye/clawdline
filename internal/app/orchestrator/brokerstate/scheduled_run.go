package brokerstate

import (
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ScheduledRunStillWorking is whether a scheduled run past its timeout is
// still at work in its tab, and so is not ended by that timeout. A tab this
// reading did not see, or one at rest at its prompt, is not: such a run never
// wrote its result, and is ended as before so the schedule's next occurrence
// is not held behind it forever. A tab holding a question for the person is
// still the run's, and waits for them.
func ScheduledRunStillWorking(rd Reading, r Record) bool {
	if r.ScheduleID == "" || r.Root != nil || r.ChildTerminalID == "" {
		return false
	}
	s, ok := rd.Session(r.ChildTerminalID)
	if !ok || !s.IsAssistant() {
		return false
	}
	return s.State == session.StateWorking || s.State == session.StateWaiting
}
