// Package outboxsvc runs recorded effects and projects the durable broker ledger.
package outboxsvc

import (
	"context"
	"log"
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

// PushHandler returns the outbox handler for self-contained push effects.
func (s *Service[R]) PushHandler(kind string) (Handler, bool) {
	switch kind {
	case EffectCapacityPush:
		return Handler{Run: s.RunCapacityPush}, true
	case EffectWaitingPush:
		return Handler{Run: s.RunWaitingPush}, true
	case EffectWorkItemCompletedPush:
		return Handler{Run: s.RunWorkItemCompletedPush}, true
	case EffectSessionDeliveryPush, EffectFanoutCompletedPush:
		return Handler{Run: s.RunCompletionPush}, true
	case EffectHumanInterventionPush:
		return Handler{Run: s.RunHumanInterventionPush}, true
	default:
		return Handler{}, false
	}
}

func (s *Service[R]) RunPlanReviewDocument(ctx context.Context, e ledger.Effect) Result {
	if s.RecordPlanReview == nil {
		return Result{State: ledger.EffectFailed, Outcome: "plan review document handler unavailable"}
	}
	if err := s.RecordPlanReview(ctx, e.Subject); err != nil {
		log.Printf("orchestrator: task %s: plan review document could not be recorded: %v", e.Subject, err)
		return Result{State: ledger.EffectFailed, Outcome: err.Error(), Err: err}
	}
	return Result{State: ledger.EffectDone, Outcome: "plan review document recorded"}
}
