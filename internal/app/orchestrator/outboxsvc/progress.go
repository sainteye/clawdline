package outboxsvc

import (
	"sync"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// progressBus hands each accepted note to every open stream.
//
// A subscriber that does not keep up loses notes rather than slowing the
// broker: the send is non-blocking, and the note is still in the store, where
// the stream's own reconnect snapshot and GET /tasks/:id both find it. A
// stream is a view; the store is the record.
type progressBus struct {
	mu   sync.Mutex
	next int
	subs map[int]chan ledger.BrokerNote
}

func (p *progressBus) publish(n ledger.BrokerNote) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ch := range p.subs {
		select {
		case ch <- n:
		default:
		}
	}
}

// SubscribeProgress opens a feed of accepted notes. The caller must call the
// returned function when it stops reading.
func (s *Service[R]) SubscribeProgress(ch chan ledger.BrokerNote) (<-chan ledger.BrokerNote, func()) {
	p := &s.progress
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.subs == nil {
		p.subs = map[int]chan ledger.BrokerNote{}
	}
	p.next++
	id := p.next
	p.subs[id] = ch
	return ch, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.subs, id)
	}
}

// PublishProgress distributes a note that has already been accepted by the store.
func (s *Service[R]) PublishProgress(n ledger.BrokerNote) {
	s.progress.publish(n)
}
