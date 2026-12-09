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
func (ar *attemptRunner) retryUnrecordedStartLocked(a *runtimeActor, latest pa.Turn, err error) bool {
	var notRecorded *startNotRecorded
	if latest.State != pa.TurnQueued || !errors.As(err, &notRecorded) || a.lifetime.Err() != nil {
		return false
	}
	ar.mu.Lock()
	tries := ar.startRetries[latest.ID]
	if tries >= capacity.MaximumBotUnrecordedStartRetries {
		delete(ar.startRetries, latest.ID)
		ar.mu.Unlock()
		return false
	}
	if ar.startRetries == nil {
		ar.startRetries = map[string]int{}
	}
	ar.startRetries[latest.ID] = tries + 1
	ar.mu.Unlock()
	key := a.key
	time.AfterFunc(steeringRetryDelay(*ar.o), func() { ar.collab.wakeBot(key) })
	return true
}

// keptForRetryLocked reports whether a turn whose run failed stays in the
// queue for another try: a start that was never recorded, or a routine
// proved not to have started whose retry was recorded. A routine retry that
// could not be recorded is not kept: the run ends failed, never replayed,
// instead of staying running with no agent and holding the Bot's queue.
func (ar *attemptRunner) keptForRetryLocked(a *runtimeActor, latest pa.Turn, err error) bool {
	if ar.retryUnrecordedStartLocked(a, latest, err) {
		return true
	}
	retried, _ := ar.routines.retryRoutineNotStartedLocked(context.Background(), a, latest, err)
	return retried
}

// startRecorded forgets a turn's unrecorded start retries once it starts.
func (ar *attemptRunner) startRecorded(turnID string) {
	ar.mu.Lock()
	delete(ar.startRetries, turnID)
	ar.mu.Unlock()
}
