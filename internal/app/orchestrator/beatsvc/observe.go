package beatsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// StallFactor is how many ticks may pass without a finished pass before the
// beat is called stalled. Three: one late pass is a slow terminal, three is a
// loop that is not coming back by itself.
const StallFactor = 3

// Restart backoff after a panic: 1, 2, 4 … seconds, at most 30. A beat that
// panics on every pass must not spin, and one that panicked once must not wait
// long to be back. The first rung is a variable so a test can reach the
// restart without waiting a real second — a limit a test cannot inject is a
// limit whose test stops testing it.
const restartBase = time.Second

const (
	restartCeiling = 30 * time.Second
	panicsKept     = 5
	passesSampled  = 128
)

// PanicTrace is one death of the beat: a recovered panic, or — with Exited —
// a goroutine that left without being asked to, which has no value and no
// stack but is a death all the same.
type PanicTrace struct {
	At     time.Time
	Pass   int64
	Value  string
	Stack  string
	Exited bool
}

type beatState struct {
	mu        sync.Mutex
	running   bool
	tick      time.Duration
	started   time.Time
	passes    int64
	inPass    int
	began     time.Time
	ended     time.Time
	last      time.Duration
	durations [passesSampled]time.Duration
	sampled   int
	next      int
	overlaps  int64
	restarts  int64
	backoff   time.Time
	panics    []PanicTrace
	pulse     brokerstate.Pulse
	storeErr  string
	storeAt   time.Time
}

// begin opens one pass and answers its number. An overlapping pass is not
// refused, only counted: the Swift app's beat was re-entered once through a
// run loop, and the counter it kept afterwards is kept here for the same
// reason — a second cause would look exactly like the first one did, and
// silence is not evidence.
func (s *beatState) begin(at time.Time) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inPass > 0 {
		s.overlaps++
	}
	s.inPass++
	s.passes++
	s.began = at
	return s.passes
}

func (s *beatState) end(at time.Time, p brokerstate.Pulse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inPass > 0 {
		s.inPass--
	}
	s.ended = at
	s.last = at.Sub(s.began)
	s.durations[s.next] = s.last
	s.next = (s.next + 1) % passesSampled
	if s.sampled < passesSampled {
		s.sampled++
	}
	s.pulse = p
	if p.StoreErr == "" {
		s.storeErr = ""
	} else {
		s.storeErr, s.storeAt = p.StoreErr, at
	}
}

// abandon closes a pass that panicked, so the next one is not counted as an
// overlap with a pass that will never finish.
func (s *beatState) abandon() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inPass > 0 {
		s.inPass--
	}
}

// Run is the beat under a supervisor: Watch, recovered when it panics, and
// started again with backoff.
//
// The supervisor does one thing, the one thing it can prove is safe (§6.6
// rule 4, and the Swift app's C3): it restarts **this broker's own loop**. It
// does not restart the daemon, does not touch anybody's session, and does not
// start a second loop beside one that is merely slow — a hung pass cannot be
// killed from outside in Go, and a second loop beside it is two beats the day
// the first one wakes. A hang is reported (Stalled), not repaired.
func (b *Service) Run(ctx context.Context, tick time.Duration, report func(brokerstate.Pulse)) {
	if tick <= 0 {
		tick = 5 * time.Second
	}
	b.beat.mu.Lock()
	b.beat.running = true
	b.beat.tick = tick
	b.beat.started = b.tasks.Now()
	b.beat.mu.Unlock()
	// A start owes the to-do list its reconcile (todos.go): whatever was
	// recorded while no broker kept it is made now, on the first pass.
	b.todosOwed.Store(true)
	delay := restartBase
	for {
		b.beat.mu.Lock()
		endedBefore := b.beat.ended
		b.beat.mu.Unlock()
		trace, died := b.runOnce(ctx, tick, report)
		if ctx.Err() != nil || !died {
			return
		}
		b.beat.mu.Lock()
		// A loop that finished passes before it died is back on the first
		// rung; one that dies before finishing any climbs the ladder.
		if b.beat.ended.After(endedBefore) {
			delay = restartBase
		}
		b.beat.restarts++
		restarts := b.beat.restarts
		if trace != nil && !trace.Exited {
			b.beat.panics = append(b.beat.panics, *trace)
			if len(b.beat.panics) > panicsKept {
				b.beat.panics = b.beat.panics[len(b.beat.panics)-panicsKept:]
			}
		}
		b.beat.backoff = b.tasks.Now().Add(delay)
		b.beat.mu.Unlock()
		b.recordDeath(ctx, trace, restarts, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay *= 2
		if delay > restartCeiling {
			delay = restartCeiling
		}
	}
}

// runOnce runs Watch in a goroutine of its own and waits for it. It answers
// whether that goroutine died — by a panic, which comes back as a trace, or by
// leaving without its context having ended, which is a death with no value to
// report — as opposed to stopping because it was asked to.
func (b *Service) runOnce(ctx context.Context, tick time.Duration, report func(brokerstate.Pulse)) (*PanicTrace, bool) {
	type exit struct {
		trace *PanicTrace
		died  bool
	}
	done := make(chan exit, 1)
	go func() {
		finished := false
		defer func() {
			if v := recover(); v != nil {
				b.beat.abandon()
				b.beat.mu.Lock()
				pass := b.beat.passes
				b.beat.mu.Unlock()
				done <- exit{trace: &PanicTrace{
					At: b.tasks.Now(), Pass: pass, Value: fmt.Sprint(v), Stack: trimStack(debug.Stack()),
				}, died: true}
				return
			}
			// runtime.Goexit, or a return nobody asked for: still a death.
			if !finished || ctx.Err() == nil {
				b.beat.abandon()
				if ctx.Err() != nil {
					done <- exit{}
					return
				}
				b.beat.mu.Lock()
				pass := b.beat.passes
				b.beat.mu.Unlock()
				done <- exit{trace: &PanicTrace{
					At: b.tasks.Now(), Pass: pass, Exited: true,
					Value: "the beat goroutine exited without being asked to",
				}, died: true}
				return
			}
			done <- exit{}
		}()
		b.Watch(ctx, tick, report)
		finished = true
	}()
	out := <-done
	return out.trace, out.died
}

// recordDeath leaves the trace a panic owes: a log line a person reads and a
// typed event a program can count, both before the loop is started again.
func (b *Service) recordDeath(ctx context.Context, trace *PanicTrace, restarts int64, delay time.Duration) {
	value, pass, stack, kind := "the beat goroutine exited without being asked to", int64(0), "", "broker.beat.exited"
	if trace != nil {
		value, pass, stack = trace.Value, trace.Pass, trace.Stack
		if !trace.Exited {
			kind = "broker.beat.panicked"
		}
	}
	log.Printf("orchestrator: beat died on pass %d (%s); restart %d in %s", pass, value, restarts, delay)
	if b.tasks.Store == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"pass": pass, "value": value, "restarts": restarts,
		"restart_in_ms": delay.Milliseconds(), "stack": stack,
	})
	// A fresh context: the death is a fact whatever the caller's deadline.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := b.tasks.Store.Events.Append(writeCtx, ledger.Event{Kind: kind, Subject: "broker", Payload: payload}); err != nil {
		log.Printf("orchestrator: the beat's death could not be recorded: %v", err)
	}
}

func trimStack(stack []byte) string {
	const limit = 4096
	if len(stack) > limit {
		return string(stack[:limit])
	}
	return string(stack)
}

// Stalled answers whether the beat has gone more than three ticks without
// finishing a pass, and for how long. A beat that was never started is not
// stalled: there is nothing that should be running, and "not started" has its
// own sentence in the diagnostics.
func (b *Service) Stalled() (bool, time.Duration) {
	b.beat.mu.Lock()
	defer b.beat.mu.Unlock()
	return b.stalledLocked(b.tasks.Now())
}

func (b *Service) stalledLocked(now time.Time) (bool, time.Duration) {
	if !b.beat.running {
		return false, 0
	}
	since := b.beat.started
	if b.beat.ended.After(since) {
		since = b.beat.ended
	}
	quiet := now.Sub(since)
	return quiet > b.beat.tick*StallFactor, quiet
}

// BeatReport is the beat's account of itself, for /v1/diagnostics.
type BeatReport struct {
	Running  bool
	Tick     time.Duration
	Started  time.Time
	At       time.Time // the last finished pass; zero before the first
	Began    time.Time // the pass in progress, when InPass
	InPass   bool
	Passes   int64
	Last     time.Duration
	P99      time.Duration
	Overlaps int64
	Restarts int64
	Backoff  time.Time
	Stalled  bool
	Quiet    time.Duration
	Panics   []PanicTrace
	Pulse    brokerstate.Pulse
	StoreErr string
	StoreAt  time.Time
}

// Beat reads the beat's account.
func (b *Service) Beat() BeatReport {
	b.beat.mu.Lock()
	defer b.beat.mu.Unlock()
	stalled, quiet := b.stalledLocked(b.tasks.Now())
	out := BeatReport{
		Running: b.beat.running, Tick: b.beat.tick, Started: b.beat.started, At: b.beat.ended,
		Began: b.beat.began, InPass: b.beat.inPass > 0, Passes: b.beat.passes, Last: b.beat.last,
		Overlaps: b.beat.overlaps, Restarts: b.beat.restarts, Backoff: b.beat.backoff,
		Stalled: stalled, Quiet: quiet, Pulse: b.beat.pulse,
		StoreErr: b.beat.storeErr, StoreAt: b.beat.storeAt,
		Panics: append([]PanicTrace(nil), b.beat.panics...),
	}
	if b.beat.sampled > 0 {
		sample := make([]time.Duration, b.beat.sampled)
		copy(sample, b.beat.durations[:b.beat.sampled])
		sort.Slice(sample, func(i, j int) bool { return sample[i] < sample[j] })
		idx := (len(sample)*99 + 99) / 100
		if idx > len(sample) {
			idx = len(sample)
		}
		out.P99 = sample[idx-1]
	}
	return out
}

// Executor statuses. Only a change into or out of `executor_missing` is a fact
// worth an event; everything else is the reading of the moment.
const (
	ExecutorObserved = "observed"
	ExecutorNotSeen  = "not_seen"
	ExecutorMissing  = "executor_missing"
	ExecutorUnknown  = "unknown"
)

// missingAfter is how far apart two complete readings that both lack a child's
// terminal must be before it is called missing: the Swift app's rule (E6), two
// observations in one process epoch at least a minute apart.
const missingAfter = time.Minute

// Executor is what the beat last saw of the session running one task.
type Executor struct {
	Status        string
	TerminalID    string
	SessionState  string
	ObservedAt    time.Time // the last reading that showed it
	Generation    int64     // the reading that showed it
	FirstUnseenAt time.Time // the first complete reading that did not
}

// Observations is the beat's in-memory reading, for /v1/diagnostics.
type Observations struct {
	Generation int64
	At         time.Time
	Complete   bool
	// Sources is each source's own completeness in that reading (D05 ③).
	Sources   map[string]bool
	Sessions  int
	Executors map[string]Executor
	Deferred  int
}

type observations struct {
	mu         sync.Mutex
	generation int64
	at         time.Time
	complete   bool
	sources    map[string]bool
	sessions   int
	executors  map[string]Executor
	progress   map[string]string
	accepted   map[string]string
	// seen is who the last reading showed, for a pending landing's owner
	// (landing.go). Replaced whole by every pass.
	seen presence
}

// presence is the last reading's account of who is here.
func (o *observations) presence() presence {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.seen
}

// progressKnown answers whether this exact progress.json body was already
// settled for this task — taken, or refused for good. Re-reading an unchanged
// file is an observation; only a body not settled before is offered to the
// ledger.
func (o *observations) progressKnown(taskID, body string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.progress[taskID] == body && body != ""
}

// settleProgress remembers a body as settled. It is called only for outcomes
// that another read would reach again — accepted, already held, refused by
// secret or length — and never after a store error, so a note is not lost to
// a moment the store could not answer.
func (o *observations) settleProgress(taskID, body string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.progress == nil {
		o.progress = map[string]string{}
	}
	o.progress[taskID] = body
}

// acceptedKnown and settleAccepted are progressKnown and settleProgress for
// accepted.json: a receipt body refused once is not re-checked every pass.
func (o *observations) acceptedKnown(taskID, secret string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	v, ok := o.accepted[taskID]
	return ok && v == secret
}

func (o *observations) settleAccepted(taskID, secret string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.accepted == nil {
		o.accepted = map[string]string{}
	}
	o.accepted[taskID] = secret
}

// Observed reads the beat's current observations.
func (b *Service) Observed() Observations {
	o := &b.observed
	o.mu.Lock()
	defer o.mu.Unlock()
	out := Observations{
		Generation: o.generation, At: o.at, Complete: o.complete, Sessions: o.sessions,
		Executors: make(map[string]Executor, len(o.executors)), Deferred: b.tasks.Outbox.DeferredNotices(),
		Sources: make(map[string]bool, len(o.sources)),
	}
	for name, complete := range o.sources {
		out.Sources[name] = complete
	}
	for id, e := range o.executors {
		out.Executors[id] = e
	}
	return out
}

// ExecutorOf is the live observation for one task, if the beat has one.
func (b *Service) ExecutorOf(taskID string) (Executor, bool) {
	b.observed.mu.Lock()
	defer b.observed.mu.Unlock()
	e, ok := b.observed.executors[taskID]
	return e, ok
}

// Read takes one reading for a pass. Completeness is the reading's own claim;
// a fallback reading with no sessions at all is never complete, because "a
// reading with no terminals in it at all" is not allowed to decide anybody is
// gone (the Swift app's `3a7adb8e`). A fallback also carries no per-source
// completeness, so nothing about one tab's absence is decided from it.
func (b *Service) Read(ctx context.Context) brokerstate.Reading {
	out := brokerstate.Reading{Sessions: map[string]session.Session{}, At: b.tasks.Now()}
	var rows []session.Session
	switch {
	case b.Reading != nil:
		inv := b.Reading(ctx)
		rows, out.Complete = inv.Sessions, inv.Complete
		out.Sources = inv.Sources
		inv.Sessions = nil // Presence is indexed once below.
		out.Inventory = inv
	case b.host.Live != nil:
		rows = b.host.Live(ctx)
		out.Complete = true
	}
	if len(rows) == 0 {
		out.Complete = false
	}
	for _, s := range rows {
		out.Sessions[s.ID] = s
	}
	return out
}

// observe updates the in-memory executor reading for every live task, and
// forgets the tasks that are no longer live. It writes nothing unless a
// child's status crosses into or out of executor_missing — a conclusion the
// broker reached, which is a fact — and then writes one event, never the
// record.
func (b *Service) observe(ctx context.Context, rd brokerstate.Reading, live []brokerstate.Record) {
	o := &b.observed
	type crossing struct {
		task, from, to string
		e              Executor
	}
	crossings := []crossing{}
	o.mu.Lock()
	o.generation++
	o.at = rd.At
	o.complete = rd.Complete
	o.sources = rd.Sources
	o.sessions = len(rd.Sessions)
	o.seen = presenceOf(rd)
	if o.executors == nil {
		o.executors = map[string]Executor{}
	}
	keep := map[string]bool{}
	for _, r := range live {
		if r.ChildTerminalID == "" || (r.State != model.StateSpawning && r.State != model.StateBriefed) {
			continue
		}
		keep[r.ID] = true
		prev, had := o.executors[r.ID]
		next := prev
		next.TerminalID = r.ChildTerminalID
		if s, ok := rd.Session(r.ChildTerminalID); ok && s.IsAssistant() {
			next.Status = ExecutorObserved
			next.SessionState = string(s.State)
			next.ObservedAt = rd.At
			next.Generation = o.generation
			next.FirstUnseenAt = time.Time{}
		} else if rd.Complete {
			next.SessionState = ""
			if next.FirstUnseenAt.IsZero() {
				next.FirstUnseenAt = rd.At
			}
			if rd.At.Sub(next.FirstUnseenAt) >= missingAfter {
				next.Status = ExecutorMissing
			} else if next.Status != ExecutorMissing {
				next.Status = ExecutorNotSeen
			}
		} else if !had {
			// An incomplete reading decides nothing, and a first look that
			// cannot see is not a look.
			next.Status = ExecutorUnknown
		}
		o.executors[r.ID] = next
		if (prev.Status == ExecutorMissing) != (next.Status == ExecutorMissing) {
			crossings = append(crossings, crossing{r.ID, prev.Status, next.Status, next})
		}
	}
	for id := range o.executors {
		if !keep[id] {
			delete(o.executors, id)
		}
	}
	for id := range o.progress {
		if !keep[id] {
			delete(o.progress, id)
		}
	}
	for id := range o.accepted {
		if !keep[id] {
			delete(o.accepted, id)
		}
	}
	o.mu.Unlock()

	for _, c := range crossings {
		payload, _ := json.Marshal(map[string]any{
			"task": c.task, "from": c.from, "to": c.to, "terminal": c.e.TerminalID,
			"first_unseen_at": c.e.FirstUnseenAt.Unix(),
		})
		_ = b.tasks.Store.Events.Append(ctx, ledger.Event{Kind: "task.executor." + c.to, Subject: c.task, Payload: payload})
	}
}

// SubscribeProgress opens a feed of accepted notes. The caller must call the
// returned function when it stops reading.
func (b *Service) SubscribeProgress() (<-chan ledger.BrokerNote, func()) {
	return b.tasks.Outbox.SubscribeProgress(make(chan ledger.BrokerNote, 64))
}

// RecentProgress is the newest notes of every live task, oldest first, for a
// stream that has just connected: a page that reconnects is level without
// replaying anything, as the Swift app's stream is on attach.
func (b *Service) RecentProgress(ctx context.Context) ([]ledger.BrokerNote, error) {
	live, err := b.tasks.LiveTasks(ctx)
	if err != nil {
		return nil, err
	}
	out := []ledger.BrokerNote{}
	for _, r := range live {
		notes, err := b.tasks.Store.Tasks.BrokerNotes(ctx, r.ID, brokerstate.ProgressKept)
		if err != nil {
			return nil, err
		}
		out = append(out, notes...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}
