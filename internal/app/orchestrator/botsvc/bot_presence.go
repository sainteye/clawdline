package botsvc

import (
	"sync"
	"time"
)

// BotPresence remembers, in memory only, which Bot chats a console reported
// as on screen. A restart forgets everything, which only means a push is not
// held; it is never a reason to drop one.
type BotPresence struct {
	mu   sync.Mutex
	seen map[botChat]time.Time
}

type botChat struct{ bot, conversation string }

// Report records that a console is (viewing) or is no longer looking at the chat.
func (p *BotPresence) Report(bot, conversation string, viewing bool, at time.Time, capacity int, freshness time.Duration) {
	if p == nil || bot == "" || conversation == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	key := botChat{bot, conversation}
	if !viewing {
		delete(p.seen, key)
		return
	}
	if p.seen == nil {
		p.seen = map[botChat]time.Time{}
	}
	if _, known := p.seen[key]; !known && len(p.seen) >= capacity {
		for k, last := range p.seen {
			if at.Sub(last) >= freshness {
				delete(p.seen, k)
			}
		}
		if len(p.seen) >= capacity {
			return
		}
	}
	p.seen[key] = at
}

// Viewing is whether some console reported the chat on screen within the configured duration.
func (p *BotPresence) Viewing(bot, conversation string, at time.Time, freshness time.Duration) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	last, ok := p.seen[botChat{bot, conversation}]
	return ok && at.Sub(last) < freshness
}

// Count is how many chats are remembered, fresh or not yet pruned.
func (p *BotPresence) Count() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}
