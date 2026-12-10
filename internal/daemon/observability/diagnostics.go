package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/logs"

	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The capacity register on this daemon (docs/limits.md §4, design-decisions
// D27): a beat that measures every registered row, `/v1/diagnostics.capacity`
// with the whole reading, and `/v1/health` saying `capacity_exhausted` — the
// reason only, never a name or a number — when an evidence or security-audit
// row is full with nothing making room.
//
// Both routes read what the last pass saw. A read measures nothing and writes
// nothing: the transitions and notices a reading causes are events in the
// store, and a GET that wrote them would be a read with a write's effect. The
// pass runs at start and on the scheduler's tick; `beat.at` says how old the
// reading is, and a beat that stops turns health red within three ticks, as
// the broker's does.
//
// A notice about a row whose register line tells a person by notice owes a
// push (C4). The `capacity.notify` event and that push are recorded in one
// transaction — the outbox's, so the broker that runs every other effect runs
// this one, and a daemon that dies between the commit and the push leaves a
// row the next one settles exactly once. The push is sent after the pass, off
// the beat, so a push service having a slow afternoon never makes the reading
// late. Its budget is the tracker's one notice per row a day, read back from
// the store when the beat starts so that a restart does not spend it again,
// and it is counted apart from everything the agents' notifications spend.

// capacityPushDeadline bounds one pass's pushes, retries and all, like the
// dead letter's.
const capacityPushDeadline = 2 * time.Minute

// capacityBeat is the loop that measures the register, and what its last pass
// saw.
type capacityBeat struct {
	resolved []capacity.Resolved
	problems []string
	tracker  *capacity.Tracker
	// measure builds one pass's readers, so a reading several rows share is
	// taken once per pass and never carried into the next.
	measure func() map[string]func() capacity.Reading
	record  func(context.Context, ledger.Event) error
	since   time.Time

	// intent records a notice's event with the push it owes, in one
	// transaction; run sends pushes so recorded; latest reads the last push
	// each row owed. With no intent or run a notice is only an event.
	intent func(context.Context, []ledger.Event, []ledger.Effect) ([]int64, error)
	run    func(context.Context, []int64)
	latest func(context.Context) ([]ledger.Effect, error)
	// loc is where a notice writes the day a row will be full.
	loc *time.Location
	// language is read when a push intent is recorded, then its text is fixed.
	language func() string
	// diskSources measures the largest disk users for a low free-space
	// notice, only when that notice is recorded (at most once per cooldown).
	diskSources func(context.Context) []capacity.DiskSource
	// sending is the pushes sent off the beat and not yet finished.
	sending sync.WaitGroup

	// poke asks for a pass now rather than at the next tick: a write that
	// failed, a picture stored. One slot, because two pokes before a pass are
	// one pass.
	poke chan struct{}
	// passMu is held for the length of one pass, so a poke and a tick never
	// measure at once and never record one transition twice.
	passMu sync.Mutex

	mu        sync.Mutex
	started   time.Time
	tick      time.Duration
	passes    int64
	at        time.Time
	rows      []capacity.Status
	eventErrs int64
	eventErr  string
	// seeded says the tracker has been told what earlier processes last
	// said about each row; pushes is the last push each row owed, by name.
	seeded bool
	pushes map[string]*contract.CapacityLastPush
}

// capacity returns the service's beat without measuring any rows.
func (s *capacityState) capacity() *capacityBeat {
	s.capacityBeatOnce.Do(func() {
		resolved, problems := httptransport.ResolvedCapacity()
		b := &capacityBeat{
			resolved: resolved, problems: problems, tracker: capacity.NewTracker(),
			measure: s.Measures, since: time.Now(), poke: make(chan struct{}, 1),
			loc: time.Local, language: func() string { return daemonports.ProductLanguage(s.owner.dir) },
		}
		if st := s.store(); st != nil {
			b.record = st.Append
			b.latest = func(ctx context.Context) ([]ledger.Effect, error) {
				return usagestore.NewResource(st.DB()).LatestEffects(ctx, outboxsvc.EffectCapacityPush)
			}
			if broker := s.owner.broker(); broker != nil && broker.Runner != nil {
				b.intent, b.run = st.Tasks.Outbox.RecordIntent, func(ctx context.Context, ids []int64) { broker.Runner.RunRecorded(ctx, ids) }
			}
		}
		s.capacityBeat = b
	})
	return s.capacityBeat
}

// nudge asks the beat to measure now. It never blocks: a pass already asked
// for is the pass this one wanted. A beat that is not running is not started
// by it; the next pass, whenever it comes, sees what happened.
func (b *capacityBeat) nudge() {
	select {
	case b.poke <- struct{}{}:
	default:
	}
}

// daemonLogs is the log file each state directory's daemon writes, set by
// `clawdline serve` once it has moved the log there. A process that never did
// (a test, a CLI command) has none, and the row says so.
var daemonLogs sync.Map // dir -> *logs.Writer

// SetDaemonLog records the log file this process writes for dir, so the
// register can measure it.
func SetDaemonLog(dir string, w *logs.Writer) {
	if w == nil {
		daemonLogs.Delete(dir)
		return
	}
	daemonLogs.Store(dir, w)
}

// HumanInterventionCapacityReading measures either the largest open queue
// or the total number of retained human intervention records.
func (s *capacityState) HumanInterventionCapacityReading(open bool) capacity.Reading {
	st := s.store()
	if st == nil {
		return capacity.Unmeasured("the store is not configured")
	}
	maxOpen, total, err := st.Work.Workflow.HumanInterventionCapacityCounts(context.Background())
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	if open {
		return capacity.Reading{Known: true, Used: maxOpen}
	}
	return capacity.Reading{Known: true, Used: total}
}

// StartCapacity runs the register's beat on the scheduler's tick, the first
// pass at once.
func (s *capacityState) StartCapacity(ctx context.Context) {
	b := s.capacity()
	tick := httptransport.SchedulerTick()
	b.mu.Lock()
	if !b.started.IsZero() {
		b.mu.Unlock()
		return
	}
	b.started, b.tick, b.diskSources = time.Now(), tick, s.capacityRuntime.LowDiskSources
	b.mu.Unlock()
	// A write the store refused is measured at once, not a tick later: the
	// store.db row turns failing, and /v1/health says so, on the pass this
	// starts (limits N2). A picture stored is measured at once for the same
	// reason, so the warning about a store that is filling comes before the
	// write that makes it let the oldest go (limits N15, N16).
	if st := s.store(); st != nil {
		st.ObserveFailing(func(bool) { b.nudge() })
	}
	if s.capacityRuntime.OnPicturesStored != nil {
		s.capacityRuntime.OnPicturesStored(b.nudge)
	}
	go func() {
		b.pass(ctx)
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				b.pass(ctx)
			case <-b.poke:
				b.pass(ctx)
			}
		}
	}()
	log.Printf("capacity: measuring %d rows every %s", len(b.resolved), tick)
}

// pass measures every row once and records what that caused. A pass that
// panics is logged and does not count as one: the next tick tries again, and
// a beat that keeps panicking is a stalled beat, which health says.
func (b *capacityBeat) pass(ctx context.Context) {
	b.passMu.Lock()
	defer b.passMu.Unlock()
	defer func() {
		if v := recover(); v != nil {
			log.Printf("capacity: a pass panicked: %v", v)
		}
	}()
	b.readPushes(ctx)
	now := time.Now()
	rows := make([]capacity.Status, len(b.resolved))
	var events []capacity.Event
	var notices []owedNotice
	measures := b.measure()
	for i, res := range b.resolved {
		measure := measures[res.Entry.Name]
		r := capacity.Unmeasured("nothing measures this row")
		if measure != nil {
			r = measure()
		}
		st, ev := b.tracker.Observe(res, r, now)
		rows[i] = st
		for _, e := range ev {
			if e.Kind == capacity.EventNotify && b.intent != nil && b.run != nil && capacity.Pushes(res.Entry) {
				notices = append(notices, owedNotice{status: st, event: e})
				continue
			}
			events = append(events, e)
		}
	}
	var failed int64
	var lastErr string
	for _, e := range events {
		payload, err := json.Marshal(e.Payload)
		if err == nil && b.record != nil {
			err = b.record(ctx, ledger.Event{Kind: e.Kind, Subject: e.Subject, Payload: payload})
		}
		if err != nil {
			failed++
			lastErr = err.Error()
			log.Printf("capacity: could not record %s for %s: %v", e.Kind, e.Subject, err)
		}
		if e.Kind == capacity.EventNotify {
			log.Printf("capacity: %s is %v (%v of %v)", e.Subject, e.Payload["state"], e.Payload["used"], e.Payload["limit"])
		}
	}
	var owed []int64
	for _, n := range notices {
		id, err := b.recordNotice(ctx, n)
		if err != nil {
			// Nothing is sent for a notice that could not be written down:
			// a push the store has no record of is one a restart would send
			// again, and one nobody could account for.
			failed++
			lastErr = err.Error()
			log.Printf("capacity: could not record the notice for %s: %v", n.event.Subject, err)
			continue
		}
		owed = append(owed, id)
		log.Printf("capacity: %s is %v (%v of %v); a push is owed", n.event.Subject,
			n.event.Payload["state"], n.event.Payload["used"], n.event.Payload["limit"])
	}
	b.mu.Lock()
	b.rows = rows
	b.passes++
	b.at = time.Now()
	b.eventErrs += failed
	if lastErr != "" {
		b.eventErr = lastErr
	}
	b.mu.Unlock()
	if len(owed) > 0 {
		b.send(owed)
	}
}

// owedNotice is a notice that owes a push, and the reading that caused it.
type owedNotice struct {
	status capacity.Status
	event  capacity.Event
}

// recordNotice writes one notice's `capacity.notify` event and the push it
// owes in one transaction, and answers the push's outbox id. The words are
// fixed here, from the reading that crossed the line.
func (b *capacityBeat) recordNotice(ctx context.Context, n owedNotice) (int64, error) {
	e, st := n.event, n.status
	state := capacity.State(fmt.Sprint(e.Payload["state"]))
	language := "en"
	if b.language != nil {
		language = productcopy.Resolve(b.language())
	}
	title, body := capacity.NoticeTextReading(language, st.Entry, state, st.Reading, st.Limit, st.ProjectedFullAt, b.loc)
	if st.Entry.Name == capacity.MachineDiskLow && state != capacity.OK {
		var sources []capacity.DiskSource
		if b.diskSources != nil {
			sources = b.diskSources(ctx)
		}
		title, body = capacity.LowDiskNoticeText(language, st.Reading.DiskFree, st.Limit, sources)
	}
	push, err := json.Marshal(outboxsvc.CapacityPush{
		Name: e.Subject, State: string(state), From: fmt.Sprint(e.Payload["from"]),
		Used: st.Reading.Used, Limit: st.Limit,
		Title: title, Body: body, Tag: capacity.PushTag(e.Subject),
	})
	if err != nil {
		return 0, err
	}
	e.Payload["push"] = outboxsvc.EffectCapacityPush
	payload, err := json.Marshal(e.Payload)
	if err != nil {
		return 0, err
	}
	ids, err := b.intent(ctx,
		[]ledger.Event{{Kind: e.Kind, Subject: e.Subject, Payload: payload}},
		[]ledger.Effect{{Kind: outboxsvc.EffectCapacityPush, Subject: e.Subject, Payload: push}})
	if err != nil {
		return 0, err
	}
	if len(ids) != 1 {
		return 0, fmt.Errorf("the notice recorded %d pushes, not one", len(ids))
	}
	return ids[0], nil
}

// send runs the pushes a pass recorded, off the beat, and reads back how they
// ended.
func (b *capacityBeat) send(ids []int64) {
	b.sending.Add(1)
	go func() {
		defer b.sending.Done()
		ctx, cancel := context.WithTimeout(context.Background(), capacityPushDeadline)
		defer cancel()
		b.run(ctx, ids)
		b.readPushes(ctx)
	}()
}

// readPushes reads the last push each row owed. The first read that succeeds
// also seeds the tracker with it, so that the one-a-day budget and a row's
// owed "back to ok" outlive the process that spent or owed them. A read that
// fails is logged and tried again on the next pass; until one succeeds the
// budget is this process's own.
func (b *capacityBeat) readPushes(ctx context.Context) {
	if b.latest == nil {
		return
	}
	effects, err := b.latest(ctx)
	if err != nil {
		log.Printf("capacity: the last pushes could not be read: %v", err)
		return
	}
	pushes := make(map[string]*contract.CapacityLastPush, len(effects))
	var seeds []outboxsvc.CapacityPush
	var at []time.Time
	for _, e := range effects {
		var p outboxsvc.CapacityPush
		if json.Unmarshal(e.Payload, &p) != nil || p.Name == "" {
			continue
		}
		pushes[p.Name] = lastPush(e, p)
		seeds, at = append(seeds, p), append(at, e.CreatedAt)
	}
	b.mu.Lock()
	first := !b.seeded
	b.seeded, b.pushes = true, pushes
	b.mu.Unlock()
	if first {
		for i, p := range seeds {
			b.tracker.Seed(p.Name, at[i], capacity.State(p.State))
		}
	}
}

// lastPush is one outbox row as the wire says it.
func lastPush(e ledger.Effect, p outboxsvc.CapacityPush) *contract.CapacityLastPush {
	out := &contract.CapacityLastPush{At: unix(e.CreatedAt), State: contract.CapacityState(p.State),
		FinishedAt: unix(e.FinishedAt)}
	switch e.State {
	case ledger.EffectPending:
		out.Push = contract.CapacityPushStatePending
	case ledger.EffectStarted:
		out.Push = contract.CapacityPushStateSending
	case ledger.EffectDone:
		out.Push = contract.CapacityPushStatePushed
		if e.Outcome == "not_subscribed" {
			out.Push = contract.CapacityPushStateNotSubscribed
		}
	case ledger.EffectUnknown:
		out.Push, out.Detail = contract.CapacityPushStateUnknown, e.Outcome
	default:
		out.Push, out.Detail = contract.CapacityPushStateFailed, e.Outcome
	}
	return out
}

// verdict is what the open health route may say about capacity: whether a row
// is exhausted, and whether the beat has stopped.
func (b *capacityBeat) verdict(now time.Time) (exhausted, stalled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.rows {
		if r.Exhausted {
			exhausted = true
		}
	}
	return exhausted, capacity.BeatStalled(b.started, b.at, b.tick, now)
}

// CapacityHealth adds capacity to an answer that is still ok. The broker's
// reason, when there is one, is given first.
func (s *capacityState) CapacityHealth(h *contract.Health) {
	if !h.OK {
		return
	}
	exhausted, stalled := s.capacity().verdict(time.Now())
	switch {
	case exhausted:
		h.OK, h.Reason = false, contract.HealthReasonCapacityExhausted
	case stalled:
		h.OK, h.Reason = false, contract.HealthReasonCapacityBeatStalled
	}
}

// CapacityDiagnostics returns /v1/diagnostics.capacity, and whether it lets the
// daemon call itself ok.
func (s *capacityState) CapacityDiagnostics() (contract.CapacityDiagnostics, bool) {
	b := s.capacity()
	now := time.Now()
	exhausted, stalled := b.verdict(now)
	b.mu.Lock()
	defer b.mu.Unlock()
	out := contract.CapacityDiagnostics{
		CountingSince:    b.since.Unix(),
		OverrideProblems: b.problems,
		Beat: contract.CapacityBeat{
			Running:        !b.started.IsZero(),
			TickSeconds:    int64(b.tick / time.Second),
			Passes:         b.passes,
			Stalled:        stalled,
			EventErrors:    b.eventErrs,
			LastEventError: b.eventErr,
			StartedAt:      unix(b.started),
			At:             unix(b.at),
		},
		Entries: make([]contract.CapacityEntry, 0, len(b.resolved)),
	}
	if b.rows == nil {
		// No pass yet: every row, and nothing known about any of them.
		why := "the capacity beat has not finished a pass"
		if b.started.IsZero() {
			why = "the capacity beat is not running in this process"
		}
		for _, res := range b.resolved {
			out.Entries = append(out.Entries, CapacityEntry(capacity.Status{
				Resolved: res, Reading: capacity.Unmeasured(why), State: capacity.Unknown,
			}))
		}
		return out, !stalled
	}
	for _, st := range b.rows {
		row := CapacityEntry(st)
		row.LastPush = b.pushes[st.Entry.Name]
		out.Entries = append(out.Entries, row)
	}
	return out, !exhausted && !stalled
}

const (
	diagnosticsPath = "/v1/diagnostics"
	capacityPath    = "/v1/capacity"
)

// capacityRoute serves the last measured rows and completion counts to paired devices.
func (s *capacityState) capacityRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The capacity panel is read with GET.")
		return
	}
	panel, _ := s.CapacityDiagnostics()
	out := contract.CapacityPanel{At: time.Now().Unix(), Capacity: panel}
	if st := s.store(); st != nil {
		if counts, err := st.Tasks.Notices.BrokerNoticeCounts(r.Context()); err != nil {
			out.CompletionsError = err.Error()
		} else {
			wire := daemonports.BrokerNoticeCountsWire(counts, time.Unix(out.At, 0))
			out.Completions = &wire
		}
	}
	httptransport.WriteJSON(w, out)
}

// diagnosticsRoute serves the machine-relative report to the local owner.
func (s *capacityState) diagnosticsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "Diagnostics are read with GET.")
		return
	}
	if !httptransport.RequireLocal(w, r) {
		return
	}
	panel, ok := s.CapacityDiagnostics()
	out := contract.Diagnostics{OK: ok, Capacity: panel, Dir: s.owner.dir, Usage: s.owner.UsageDiagnostics(), At: time.Now().Unix()}
	if populate := s.capacityRuntime.Diagnostics; populate != nil {
		populate(r.Context(), &out)
	}
	httptransport.WriteJSON(w, out)
}

// CapacityEntry is one row on the wire, as /v1/diagnostics.capacity and
// `clawdline doctor capacity --drill` both print it.
func CapacityEntry(st capacity.Status) contract.CapacityEntry {
	e := st.Entry
	out := contract.CapacityEntry{
		Name: e.Name, Class: contract.CapacityClass(e.Class), Unit: contract.CapacityUnit(e.Unit),
		Limit: st.Limit, WarnAt: e.Warn(), AtLimit: contract.CapacityAction(e.AtLimit),
		Deviation: e.Deviation, EvictedBy: contract.CapacityDecider(e.EvictedBy),
		Overridden: st.Overridden, State: contract.CapacityState(st.State),
		Exhausted: st.Exhausted, Failing: st.Reading.Failing,
		Error: st.Reading.Err, Note: st.Reading.Note,
		Refused: st.Reading.Counters.Refused, Evicted: st.Reading.Counters.Evicted,
		Expired: st.Reading.Counters.Expired, Rotated: st.Reading.Counters.Rotated,
		Dropped: st.Reading.Counters.Dropped, WriteErrors: st.Reading.Counters.WriteErrors,
		Coalesced: st.Reading.Counters.Coalesced, Disconnected: st.Reading.Counters.Disconnected,
		LastActionAt:    unix(st.Reading.Counters.LastActionAt),
		CountersDurable: st.Reading.DurableCounters,
		OldestAt:        unix(st.Reading.OldestAt),
		WindowSeconds:   st.Reading.WindowSeconds,
		MeasuredAt:      unix(st.MeasuredAt),
		Notices:         st.Notices, NoticesSuppressed: st.Suppressed,
		LastNoticeAt:    unix(st.LastNoticeAt),
		ProjectedFullAt: unix(st.ProjectedFullAt),
		Told:            make([]contract.CapacityChannel, 0, len(e.Told)),
	}
	for _, c := range e.Told {
		out.Told = append(out.Told, contract.CapacityChannel(c))
	}
	if st.Reading.Known {
		used, ratio := st.Reading.Used, st.Ratio
		out.Used, out.Ratio = &used, &ratio
	}
	if st.Reading.HasDiskFree {
		out.DiskFreeBytes = st.Reading.DiskFree
	}
	if st.HasGrowth {
		out.GrowthPerDay = st.GrowthPerDay
	}
	return out
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// MachineDiskSummary uses the capacity beat's existing statfs reading. An
// absent or stalled reading is unknown; zero free bytes is a known result.
func (s *capacityState) MachineDiskSummary() contract.MachineDiskSummary {
	b := s.capacity()
	_, stalled := b.verdict(time.Now())
	b.mu.Lock()
	defer b.mu.Unlock()
	return machineDiskFromCapacity(b.rows, b.at, stalled)
}

func machineDiskFromCapacity(rows []capacity.Status, at time.Time, stalled bool) contract.MachineDiskSummary {
	out := contract.MachineDiskSummary{}
	if stalled || at.IsZero() {
		return out
	}
	out.At = at.Unix()
	for _, row := range rows {
		if row.Entry.Name == capacity.StoreDB && row.Reading.Known && row.Reading.HasDiskFree {
			out.Known = true
			out.FreeBytes = row.Reading.DiskFree
			break
		}
	}
	return out
}
