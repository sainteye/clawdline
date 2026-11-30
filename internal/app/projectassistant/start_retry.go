package projectassistant

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// startNotRecorded is a turn start whose storage write failed without a
// typed refusal. Nothing reached the agent: the prompt is sent only after
// that write. If the turn still reads as queued, the write did not land and
// the start may be tried again.
type startNotRecorded struct{ err error }

func (e *startNotRecorded) Error() string { return "turn start not recorded: " + e.err.Error() }
func (e *startNotRecorded) Unwrap() error { return e.err }

// retryUnrecordedStartLocked keeps a queued turn whose start was not
// recorded in the queue and wakes the Bot again after the cleanup retry
// delay, instead of failing a message the agent never saw on a passing
// storage failure. After MaximumBotUnrecordedStartRetries it lets the turn
// fail as before, so a write that keeps failing is seen. It reports whether
// it took the turn. The caller holds a.mu.
func (r *Engine) retryUnrecordedStartLocked(a *runtimeActor, latest pa.Turn, err error) bool {
	var notRecorded *startNotRecorded
	if latest.State != pa.TurnQueued || !errors.As(err, &notRecorded) || a.lifetime.Err() != nil {
		return false
	}
	r.mu.Lock()
	tries := r.startRetries[latest.ID]
	if tries >= capacity.MaximumBotUnrecordedStartRetries {
		delete(r.startRetries, latest.ID)
		r.mu.Unlock()
		return false
	}
	if r.startRetries == nil {
		r.startRetries = map[string]int{}
	}
	r.startRetries[latest.ID] = tries + 1
	r.mu.Unlock()
	key := a.key
	time.AfterFunc(r.steeringRetryDelay(), func() { r.wakeBot(key) })
	return true
}

// keptForRetryLocked reports whether a turn whose run failed stays in the
// queue for another try: a start that was never recorded, or a routine
// proved not to have started whose retry was recorded. A routine retry that
// could not be recorded is not kept: the run ends failed, never replayed,
// instead of staying running with no agent and holding the Bot's queue.
func (r *Engine) keptForRetryLocked(a *runtimeActor, latest pa.Turn, err error) bool {
	if r.retryUnrecordedStartLocked(a, latest, err) {
		return true
	}
	retried, _ := r.retryRoutineNotStartedLocked(context.Background(), a, latest, err)
	return retried
}

// startRecorded forgets a turn's unrecorded start retries once it starts.
func (r *Engine) startRecorded(turnID string) {
	r.mu.Lock()
	delete(r.startRetries, turnID)
	r.mu.Unlock()
}
