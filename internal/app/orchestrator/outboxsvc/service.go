// Package outboxsvc runs recorded effects and projects the durable broker ledger.
package outboxsvc

import (
	"context"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// Service owns the process-local state used to run durable effects, cache task
// heads and deliver progress. A zero Service is ready for use with a store.
type Service[R any] struct {
	effectsMu sync.Mutex
	held      map[int64]bool
	deferred  map[int64]time.Time
	snapshot  snapshot[R]
	progress  progressBus
	noticeMemory

	Notifications         NotificationPort
	ArchiveConversation   func(context.Context, string, string) error
	RecordPlanReview      func(context.Context, string) error
	WorkUnitEdge          func(taskID, edge, outcome string, at time.Time)
	TaskListChanged       func()
	RootAssignmentSettled func(context.Context, model.RootAssignment)
	EffectFault           func(point string, e ledger.Effect)

	afterDeadLetterPush func()
}

// ObserveDeadLetterPush installs a completion observer before running the
// notice pump. The observer is called after its asynchronous push attempt.
func (s *Service[R]) ObserveDeadLetterPush(fn func()) { s.afterDeadLetterPush = fn }

func (s *Service[R]) DeadLetterPushed() {
	if s.afterDeadLetterPush != nil {
		s.afterDeadLetterPush()
	}
}

// TaskChanged signals a write after it commits. The reader may read the
// ledger immediately, so this must never be called from a write transaction.
func (s *Service[R]) TaskChanged() {
	if s.TaskListChanged != nil {
		s.TaskListChanged()
	}
}

func (s *Service[R]) Fault(point string, e ledger.Effect) {
	if s.EffectFault != nil {
		s.EffectFault(point, e)
	}
}

// hold and release are this process's claim on an effect row: taken before
// the row is attempted and given up after its outcome is recorded, so the
// beat can tell a row somebody is running from one a departed request left
// behind. holding answers whether it is claimed now.
func (s *Service[R]) Hold(id int64) bool {
	s.effectsMu.Lock()
	defer s.effectsMu.Unlock()
	if s.held[id] {
		return false
	}
	if s.held == nil {
		s.held = map[int64]bool{}
	}
	s.held[id] = true
	return true
}

func (s *Service[R]) Release(id int64) {
	s.effectsMu.Lock()
	defer s.effectsMu.Unlock()
	delete(s.held, id)
}

func (s *Service[R]) Holding(id int64) bool {
	s.effectsMu.Lock()
	defer s.effectsMu.Unlock()
	return s.held[id]
}

func (s *Service[R]) deferEffect(id int64, until time.Time) {
	s.effectsMu.Lock()
	defer s.effectsMu.Unlock()
	if s.deferred == nil {
		s.deferred = map[int64]time.Time{}
	}
	s.deferred[id] = until
}

func (s *Service[R]) clearDeferred(id int64) {
	s.effectsMu.Lock()
	defer s.effectsMu.Unlock()
	delete(s.deferred, id)
}

func (s *Service[R]) deferredUntil(id int64) (time.Time, bool) {
	s.effectsMu.Lock()
	defer s.effectsMu.Unlock()
	t, ok := s.deferred[id]
	return t, ok
}
