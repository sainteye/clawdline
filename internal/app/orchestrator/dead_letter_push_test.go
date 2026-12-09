package orchestrator

import (
	"context"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
)

// Watch the durable write, including unsuccessful push attempts whose
// outcome is recorded without a push event.
type deadLetterPushStore struct {
	brokerstate.BrokerCoordinationRepository
	brokerstate.BrokerOutboxRepository
	mu      sync.Mutex
	pending map[int64]chan error
}

func watchDeadLetterPushes(b *Broker) *deadLetterPushStore {
	s := &deadLetterPushStore{
		BrokerCoordinationRepository: b.Ledger.Store.Coord,
		BrokerOutboxRepository:       b.Ledger.Store.Outbox,
		pending:                      make(map[int64]chan error),
	}
	b.Ledger.Store.Coord = s
	b.Ledger.Store.Outbox = s
	return s
}

func (s *deadLetterPushStore) UpdateBrokerNoticeWith(ctx context.Context, expect ledger.NoticeExpect, next ledger.BrokerNotice, events []ledger.Event, effects []ledger.Effect) (bool, []int64, error) {
	applied, ids, err := s.BrokerCoordinationRepository.UpdateBrokerNoticeWith(ctx, expect, next, events, effects)
	if err == nil && applied {
		s.mu.Lock()
		for i, id := range ids {
			if effects[i].Kind == outboxsvc.EffectDeadLetterPush {
				s.pending[id] = make(chan error, 1)
			}
		}
		s.mu.Unlock()
	}
	return applied, ids, err
}

func (s *deadLetterPushStore) FinishEffect(ctx context.Context, id int64, state, outcome string, events []ledger.Event, answer *receipt.Answer) error {
	err := s.BrokerOutboxRepository.FinishEffect(ctx, id, state, outcome, events, answer)
	s.mu.Lock()
	done := s.pending[id]
	s.mu.Unlock()
	if done != nil {
		done <- err
	}
	return err
}

func (s *deadLetterPushStore) wait(t *testing.T, want int) {
	t.Helper()
	s.mu.Lock()
	pending := maps.Clone(s.pending)
	s.mu.Unlock()
	if len(pending) != want {
		t.Errorf("recorded %d dead-letter push intents, want %d", len(pending), want)
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for id, done := range pending {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("recording dead-letter push %d: %v", id, err)
			}
		case <-timeout.C:
			t.Fatalf("dead-letter push %d did not finish", id)
		}
	}
	s.mu.Lock()
	for id := range pending {
		delete(s.pending, id)
	}
	s.mu.Unlock()
}
