package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

// readLaneLimiter owns the bounded read queue, Bot-chat follow slots,
// active-flight pressure diagnostics, and busy-refusal queue metrics under its
// own lock, decoupling read-lane backpressure from Link.mu.
type readLaneLimiter struct {
	mu             sync.Mutex
	reading        int
	queue          chan pending
	botFollow      chan struct{}
	flights        map[*readFlight]struct{}
	queueRefused   int64
	pressureAt     time.Time
	refusals       chan laneRefusal
	refusalDropped int64
}

func (r *readLaneLimiter) configure(reads chan pending, follows chan struct{}, refusals chan laneRefusal) {
	r.mu.Lock()
	r.queue = reads
	r.botFollow = follows
	r.refusals = refusals
	r.mu.Unlock()
}

func (r *readLaneLimiter) recordQueueRefused() {
	r.mu.Lock()
	r.queueRefused++
	r.mu.Unlock()
}

func (r *readLaneLimiter) recordRefusalDropped() {
	r.mu.Lock()
	r.refusalDropped++
	r.mu.Unlock()
}

func (r *readLaneLimiter) markHandled(f *readFlight, at time.Time) {
	r.mu.Lock()
	f.handledAt = at
	r.mu.Unlock()
}

// takeSlot records an active read worker slot and flags whether queue pressure
// was already present when it left the FIFO.
func (r *readLaneLimiter) takeSlot(next pending) *readFlight {
	word, rail := readKind(next.request)
	f := &readFlight{word: word, rail: rail, queuedAt: next.queuedAt, startedAt: time.Now()}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.flights == nil {
		r.flights = make(map[*readFlight]struct{})
	}
	r.reading++
	f.observed = len(r.queue) > 0 || (!r.pressureAt.IsZero() && !f.queuedAt.After(r.pressureAt))
	r.flights[f] = struct{}{}
	return f
}

// releaseSlot releases an active read worker slot and emits a timing log when
// the read saw pressure or exceeded slowReadAnswer.
func (r *readLaneLimiter) releaseSlot(f *readFlight, logf func(string, ...any)) {
	now := time.Now()
	r.mu.Lock()
	r.reading--
	delete(r.flights, f)
	observed, handledAt := f.observed, f.handledAt
	r.mu.Unlock()
	if observed || now.Sub(f.startedAt) > slowReadAnswer {
		if handledAt.IsZero() {
			handledAt = now
		}
		if logf != nil {
			logf("cloud: read slot released: operation=%s rail=%s queue_ms=%d handler_ms=%d publish_ms=%d slot_ms=%d",
				f.word, f.rail, f.startedAt.Sub(f.queuedAt).Milliseconds(), handledAt.Sub(f.startedAt).Milliseconds(),
				now.Sub(handledAt).Milliseconds(), now.Sub(f.startedAt).Milliseconds())
		}
	}
}

// observePressure snapshots all occupied read worker slots when the fixed pool
// is saturated and reads are waiting in the FIFO.
func (r *readLaneLimiter) observePressure(request Inbound, logf func(string, ...any)) {
	now := time.Now()
	r.mu.Lock()
	if r.reading != CloudReadConcurrencyLimit || len(r.queue) == 0 {
		r.mu.Unlock()
		return
	}
	var slots []string
	r.pressureAt = now
	for f := range r.flights {
		f.observed = true
		phase := "handler"
		if !f.handledAt.IsZero() {
			phase = "publish"
		}
		slots = append(slots, fmt.Sprintf("%s/%s:%s:%dms", f.rail, f.word, phase, now.Sub(f.startedAt).Milliseconds()))
	}
	waiting := len(r.queue)
	r.mu.Unlock()
	if logf != nil {
		word, rail := readKind(request)
		logf("cloud: read workers occupied: operation=%s rail=%s waiting=%d active=%d slots=[%s]",
			word, rail, waiting, CloudReadConcurrencyLimit, strings.Join(slots, ","))
	}
}

func (r *readLaneLimiter) readings() (active, waiting capacity.Reading) {
	r.mu.Lock()
	defer r.mu.Unlock()
	active = capacity.Reading{Known: true, Used: int64(r.reading)}
	waiting = capacity.Reading{Known: true, Used: int64(len(r.queue)), Counters: capacity.Counters{Refused: r.queueRefused}}
	if r.queue != nil && cap(r.queue) != CloudReadQueueLimit {
		waiting.Note = fmt.Sprintf("the read queue holds %d, not the register's %d", cap(r.queue), CloudReadQueueLimit)
	}
	return
}

func (r *readLaneLimiter) followReading() capacity.Reading {
	r.mu.Lock()
	defer r.mu.Unlock()
	return capacity.Reading{Known: true, Used: int64(len(r.botFollow))}
}

func (r *readLaneLimiter) refusalReading() capacity.Reading {
	r.mu.Lock()
	defer r.mu.Unlock()
	return capacity.Reading{Known: true, Used: int64(len(r.refusals)), Counters: capacity.Counters{Dropped: r.refusalDropped}}
}

func (r *readLaneLimiter) activeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reading
}

func (r *readLaneLimiter) queueConfigured() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.queue != nil
}

func (r *readLaneLimiter) queueCapacities() (reads, refusals int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cap(r.queue), cap(r.refusals)
}

type laneRefusal struct {
	service Service
	request Inbound
	lane    string
	limit   int
	ingress bool
}

// pending is one read or command waiting for its turn, with the service that was
// current when it arrived.
type pending struct {
	service  Service
	request  Inbound
	health   connectionhealth.Handle
	queuedAt time.Time
}

type readFlight struct {
	word, rail                     string
	queuedAt, startedAt, handledAt time.Time
	observed                       bool
}

// readKind logs catalog words and channel families only, never a body, Session
// identifier, request key, or arbitrary text supplied by a viewer.
func readKind(request Inbound) (word, rail string) {
	var body struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(request.Plaintext, &body) == nil && cloudops.Knows(body.Type) {
		word = body.Type
	} else {
		word = "unknown"
	}
	rail = "unknown"
	if strings.HasPrefix(request.Channel, "ctl/") {
		rail = "ctl"
	}
	if strings.HasPrefix(request.Channel, "r/") {
		rail = "r"
	}
	return
}

func (r *readLaneLimiter) runRefusals(ctx context.Context, queue <-chan laneRefusal, deliver func(context.Context, laneRefusal) bool, unanswered func(laneRefusal, string)) {
	for next := range queue {
		if ctx.Err() != nil {
			unanswered(next, "the Cloud line stopped before its busy reply")
			continue
		}
		if !deliver(ctx, next) {
			unanswered(next, "the busy reply could not be published")
		}
	}
}
