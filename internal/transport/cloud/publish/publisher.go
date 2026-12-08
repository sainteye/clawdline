// Package publish keeps Cloud machine descriptor, Session inventory/rows,
// status projections, and task-list snapshots current without adapter imports.
package publish

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	InventorySessionID = domaincloud.InventorySessionID
	InventoryLimit     = domaincloud.InventoryLimit
)

// SnapshotInterval matches the Swift bridge's refresh cadence (`CloudAppBridge.swift:1438`).
const SnapshotInterval = 5 * time.Second

// FeatureWords is `CloudAppBridge.swift:1436`'s `cloudFeatures`.
var FeatureWords = []string{"sessions.snapshot", "sessions.snapshot.initial", "sessions.row"}

// Features returns the subset of FeatureWords this daemon currently implements.
func Features() []string {
	var out []string
	for _, word := range FeatureWords {
		for _, implemented := range cloudops.Implemented() {
			if word == implemented {
				out = append(out, word)
				break
			}
		}
	}
	return out
}

// Descriptor carries the static machine metadata published in the orch/ snapshot.
type Descriptor struct {
	MachineID        string
	MachineName      string
	Platform         string
	Version          string
	APILevel         int
	ReadContentV1    bool
	SessionCarrierV1 bool
}

// SnapshotIndex holds single-goroutine deduplication, status-row memory, and
// carried-inventory state owned exclusively by Publisher.Run.
type SnapshotIndex struct {
	published   map[string][32]byte
	sent        map[string]time.Time
	steady      map[string][32]byte
	statusRows  map[string]SessionStatus
	statusPass  string
	inventoried map[string]inventoriedRow
	held        map[string]heldRow
	unsent      int
	listed      map[string]bool
}

// TaskCache holds cached task-route reads, projected task rows, root-resolution
// state, and atomic diagnostics counters.
type TaskCache struct {
	tasks          []map[string]any
	rows           []map[string]any
	readAt         time.Time
	stale          bool
	listed         map[string]bool
	roots          map[string]string
	rootsProjected map[string]string
	childCauses    map[string]string
	omitted        int
	readUnix       atomic.Int64
	reads          atomic.Int64
	passes         atomic.Int64
	moved          atomic.Bool
}

// Audience tracks viewer presence and rich-row fanout receipts shared between
// the relay read loop and Publisher.Run under Publisher.mu.
type Audience struct {
	audience      map[string]bool
	richAudiences map[string]richAudience
	richAckCh     chan struct{}
	restate       bool
	viewerAt      time.Time
	emptyAt       time.Time
	unwatched     bool
	probedAt      time.Time
}

// Scheduler coordinates on-demand snapshot/row asks and settle passes under
// Publisher.mu.
type Scheduler struct {
	asks          []chan snapshotResult
	wake          chan struct{}
	stated        time.Time
	running       bool
	urgent        bool
	stating       bool
	firstBySender map[string]time.Time
	settle        chan struct{}
	fresh         bool
	pressedAt     time.Time
	rowsSent      int
	rows          chan rowAsk
	rowAsked      map[string]time.Time
}

// Publisher keeps the snapshot channels (orch/, s/, ss/) current.
type Publisher struct {
	Descriptor

	OperationAccess func() (allowed bool, known bool)
	Router          cloudops.LocalRouter
	Sessions        func(context.Context) ([]byte, bool)
	PromptChanges   <-chan struct{}
	Fresh           func(context.Context) ([]byte, bool)
	Look            func(id string)
	Publish         func(context.Context, cloudport.SnapshotFrame) error
	Every           time.Duration
	Log             func(format string, args ...any)
	Now             func() time.Time
	VolatileEvery   time.Duration
	DirectWatching  func() bool
	ConnectionState func() (enabled, connected bool)
	WatchesTerminal func(id string) bool
	ProbeAckTimeout time.Duration

	mu       sync.Mutex
	index    SnapshotIndex
	tasks    TaskCache
	audience Audience
	sched    Scheduler
}

type rowAsk struct {
	id     string
	answer chan snapshotResult
}

type heldRow struct {
	identity []byte
	steady   []byte
	body     []byte
}

type snapshotResult struct {
	stated  cloudops.SessionsStated
	refusal *cloudops.Refusal
}

// SessionSnapshotWaitersLimit is how many `sessions.snapshot` requests may wait
// for one re-statement pass.
const SessionSnapshotWaitersLimit = 64

type inventoriedRow struct {
	tty     string
	backend string
}

// Heartbeat is how often an unchanged value is re-stated to keep viewer
// freshness windows open (staleness threshold is 300s).
const Heartbeat = 240 * time.Second

// UnwatchedProbe is how often an unwatched machine still runs a full pass.
const UnwatchedProbe = 30 * time.Second

// freshnessOnlySessionRowFields move on every local reading without changing
// session content (`CloudAppBridge.swift:1418-1422`).
var freshnessOnlySessionRowFields = [][]string{
	{"source", "observed_at"},
	{"closeability", "observed_at"},
	{"closeability", "session_generation"},
	{"closeability", "source", "observed_at"},
}

const descriptorKey = "orch"

// ResetGeneration clears per-connection audience receipts, snapshot caches, and
// task-list readings before a new socket generation (such as after signing-key
// rotation) becomes active, while preserving any pending TaskListChanged flag.
func (p *Publisher) ResetGeneration() {
	p.mu.Lock()
	p.sched.running = false
	p.audience.viewerAt = time.Time{}
	p.audience.emptyAt = time.Time{}
	p.audience.restate = false
	p.audience.unwatched = false
	p.audience.richAudiences = nil
	p.mu.Unlock()

	p.resetChangeHistory()
	p.index.inventoried = nil
	p.index.held = nil
	p.index.listed = nil
	p.index.statusRows = nil
	p.tasks.tasks = nil
	p.tasks.rows = nil
	p.tasks.roots = nil
	p.tasks.readAt = time.Time{}
	p.tasks.reads.Store(0)
	p.tasks.passes.Store(0)
	p.tasks.readUnix.Store(0)
}

// Run publishes until ctx is done.
func (p *Publisher) Run(ctx context.Context) error {
	every := p.interval()
	p.resetChangeHistory()
	p.index.inventoried = map[string]inventoriedRow{}
	p.index.held = map[string]heldRow{}
	p.index.listed = nil
	p.index.statusRows = nil
	p.tasks.tasks = nil
	p.tasks.rows = nil
	p.tasks.roots = nil
	p.tasks.readAt = time.Time{}
	p.tasks.reads.Store(0)
	p.tasks.passes.Store(0)
	p.tasks.readUnix.Store(0)
	wake := p.open()
	defer p.close()
	p.mu.Lock()
	settle, rows := p.sched.settle, p.sched.rows
	p.mu.Unlock()

	due := make(chan struct{}, 1)
	var settling []*time.Timer
	stopSettling := func() {
		for _, t := range settling {
			t.Stop()
		}
		settling = nil
	}
	defer stopSettling()

	p.forgetAudience()
	p.audience.unwatched = false
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	p.restatePass(ctx)
	var window *time.Timer
	for {
		select {
		case <-ctx.Done():
			if window != nil {
				window.Stop()
			}
			return ctx.Err()
		case <-ticker.C:
			if p.asked() && p.windowOpen() {
				p.restatePass(ctx)
				continue
			}
			p.tick(ctx)
		case <-p.PromptChanges:
			p.sched.fresh = true
			p.pass(ctx)
			p.sched.fresh = false
		case <-settle:
			p.sched.pressedAt = p.now()
			stopSettling()
			for _, d := range SettleDelays {
				settling = append(settling, time.AfterFunc(d, func() {
					select {
					case due <- struct{}{}:
					default:
					}
				}))
			}
		case <-due:
			sent := p.sched.rowsSent
			p.sched.fresh = true
			p.pass(ctx)
			p.sched.fresh = false
			p.logf("cloud: looked again %dms after a press: %d Session row(s) sent",
				p.now().Sub(p.sched.pressedAt).Milliseconds(), p.sched.rowsSent-sent)
		case ask := <-rows:
			p.stateRow(ctx, ask)
		case <-wake:
			if !p.asked() {
				continue
			}
			if wait := p.windowLeft(); wait > 0 && !p.urgentAsk() {
				if window != nil {
					window.Stop()
				}
				window = time.AfterFunc(wait, p.nudge)
				continue
			}
			p.restatePass(ctx)
		}
	}
}

func (p *Publisher) pass(ctx context.Context) ([]string, sessionReading, bool) {
	p.index.unsent = 0
	p.index.statusPass = ""
	if p.takeRestate() {
		p.resetChangeHistory()
	}
	reading, ok := p.readSessions(ctx)
	var inventory []string
	if ok {
		inventory = p.inventoryIDs(reading, append([]string(nil), reading.ids...))
		sort.Strings(inventory)
		p.noteListed(inventory, len(inventory) <= InventoryLimit)
	}
	var rows map[string]map[string]any
	if ok && reading.whole() {
		rows = sessionRowsByID(reading.sessions)
	}
	p.refreshTasks(ctx, rows)
	p.publishDescriptor(ctx)
	if ok {
		p.publishSessions(ctx, reading, inventory)
	}
	return inventory, reading, ok
}

func (p *Publisher) publishDescriptor(ctx context.Context) {
	appStamp := map[string]any{"version": p.Version, "build": p.Version, "protocol": domaincloud.EnvelopeVersion}
	if p.APILevel > 0 {
		appStamp["api_level"] = p.APILevel
	}
	machine := map[string]any{
		"name":     p.MachineName,
		"platform": p.platform(),
		"commands": cloudops.Implemented(),
	}
	if p.ReadContentV1 {
		for _, cap := range []string{
			"read_content_v1", "info_summary_v1", "image_thumbnails_v1",
			"transcript_tools_v1", "transcript_tools_v2", "transcript_delta_v1",
			"read_compression_v1", "bot_read_compression_v1", "bot_direct_reads_v1",
			"bot_catalog_fast_reads_v1", "bot_output_fast_reads_v1", "persona_display_v1",
		} {
			machine[cap] = true
		}
	}
	if p.SessionCarrierV1 {
		machine["session_carrier_v1"] = true
	}
	snapshot := map[string]any{
		"at":      time.Now().Unix(),
		"app":     appStamp,
		"machine": machine,
	}
	if p.OperationAccess != nil {
		if allowed, known := p.OperationAccess(); known {
			machine["operation_allowed"] = allowed
		}
	}
	if len(p.tasks.tasks) > 0 {
		snapshot["tasks"] = p.tasks.tasks
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		p.logf("cloud: the machine descriptor could not be encoded: %v", err)
		return
	}
	identity := map[string]any{"app": snapshot["app"], "machine": snapshot["machine"], "tasks": snapshot["tasks"]}
	if !p.changed(descriptorKey, mustJSON(identity)) {
		return
	}
	p.send(ctx, descriptorKey, "orch/"+cloudops.ChannelSegment(p.MachineID), body, "orch")
}

type sessionReading struct {
	sessions                     []map[string]any
	at, scan                     json.RawMessage
	ids                          []string
	rows                         map[string]inventoriedRow
	ttys                         map[string]bool
	complete, emptyAuthoritative bool
	sources                      map[string]bool
	onlyTurnedOff                bool
}

func (r sessionReading) whole() bool { return r.complete || r.emptyAuthoritative || r.onlyTurnedOff }

func (p *Publisher) readSessions(ctx context.Context) (sessionReading, bool) {
	var res cloudops.LocalResponse
	var err error
	if body, ok := p.readProduct(ctx); ok {
		res = cloudops.LocalResponse{Status: http.StatusOK, Body: body}
	} else {
		res, err = p.Router.Do(ctx, cloudops.LocalRequest{Method: http.MethodGet, Path: "/v1/sessions"})
	}
	if err != nil || res.Status != http.StatusOK {
		p.logf("cloud: this machine's own session list could not be read: status=%d err=%v", res.Status, err)
		return sessionReading{}, false
	}
	var root struct {
		Sessions []map[string]any `json:"sessions"`
		At       json.RawMessage  `json:"at"`
		Scan     json.RawMessage  `json:"scan"`
	}
	var scan struct {
		Complete           bool `json:"complete"`
		EmptyAuthoritative bool `json:"emptyAuthoritative"`
		Sources            []struct {
			Source   string `json:"source"`
			Complete bool   `json:"complete"`
			Disabled string `json:"disabled"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(res.Body, &root); err != nil {
		p.logf("cloud: this machine's own session list was unreadable: %v", err)
		return sessionReading{}, false
	}
	_ = json.Unmarshal(root.Scan, &scan)
	reading := sessionReading{sessions: root.Sessions, at: root.At, scan: root.Scan,
		complete: scan.Complete, emptyAuthoritative: scan.EmptyAuthoritative,
		rows: map[string]inventoriedRow{}, ttys: map[string]bool{}, sources: map[string]bool{}}
	turnedOff, failed := 0, 0
	for _, source := range scan.Sources {
		if source.Source == "" {
			continue
		}
		reading.sources[source.Source] = source.Complete
		switch {
		case source.Complete:
		case source.Disabled != "":
			turnedOff++
		default:
			failed++
		}
	}
	reading.onlyTurnedOff = turnedOff > 0 && failed == 0
	for _, s := range root.Sessions {
		id, _ := s["id"].(string)
		if id == "" || id == InventorySessionID {
			continue
		}
		reading.ids = append(reading.ids, id)
		tty, _ := s["tty"].(string)
		backend, _ := s["backend"].(string)
		reading.rows[id] = inventoriedRow{tty: tty, backend: backend}
		if tty != "" {
			reading.ttys[tty] = true
		}
	}
	return reading, true
}

func (p *Publisher) readProduct(ctx context.Context) ([]byte, bool) {
	if p.sched.fresh && p.Fresh != nil {
		return p.Fresh(ctx)
	}
	if p.Sessions == nil {
		return nil, false
	}
	return p.Sessions(ctx)
}

func owningSource(id string, row inventoriedRow) string {
	if source := session.OwningSource(session.Session{ID: id, Backend: session.Backend(row.backend), TTY: row.tty}); source != "" {
		return source
	}
	return session.ProcessSource
}

func (p *Publisher) publishSessions(ctx context.Context, reading sessionReading, ids []string) {
	direct := p.DirectWatching != nil && p.DirectWatching()
	prefix := "s/" + cloudops.ChannelSegment(p.MachineID) + "/"
	for _, s := range reading.sessions {
		id, _ := s["id"].(string)
		if id == "" || id == InventorySessionID {
			continue
		}
		row, err := json.Marshal(map[string]any{"session": s, "at": reading.at, "scan": reading.scan})
		if err != nil {
			continue
		}
		stripped := withoutFreshness(s)
		identity := mustJSON(stripped)
		steady := mustJSON(volatileFree(stripped))
		if p.index.held == nil {
			p.index.held = map[string]heldRow{}
		}
		if prior, ok := p.index.held[id]; ok && unverified(s) {
			identity, steady = prior.identity, prior.steady
		}
		p.index.held[id] = heldRow{identity: identity, steady: steady, body: row}
		channel := prefix + cloudops.ChannelSegment(id)
		if !p.changedInWindow(id, identity, steady, p.richRowWindow(channel, direct)) {
			continue
		}
		p.send(ctx, id, channel, row, "session "+id)
	}
	for _, id := range ids {
		if _, read := reading.rows[id]; read {
			continue
		}
		held, ok := p.index.held[id]
		channel := prefix + cloudops.ChannelSegment(id)
		if !ok || !p.changedInWindow(id, held.identity, held.steady, p.richRowWindow(channel, direct)) {
			continue
		}
		p.send(ctx, id, channel, held.body, "session "+id)
	}
	if len(ids) > InventoryLimit {
		p.logf("cloud: inventory not published: %d sessions is past the %d it may name", len(ids), InventoryLimit)
		for id := range p.index.held {
			_, read := reading.rows[id]
			_, named := p.index.inventoried[id]
			if !read && !named {
				delete(p.index.held, id)
			}
		}
		return
	}
	if p.index.unsent > 0 {
		return
	}
	p.publishStatuses(ctx, reading, ids)
	retained := p.rememberInventory(reading, ids)
	marker := map[string]any{
		// `inventory` holds exactly `version` and `sessions`; `features` sits beside
		// it, never inside it (`CloudAppBridge.swift:1881-1888`).
		"inventory": map[string]any{"version": 1, "sessions": ids},
	}
	if words := Features(); len(words) > 0 {
		marker["features"] = words
	}
	inventory, err := json.Marshal(marker)
	if err != nil {
		return
	}
	if !p.changed(InventorySessionID, inventory) {
		return
	}
	p.logf("cloud: inventory published: complete=%v ids=%d unseen_kept=%d incomplete_sources=[%s]",
		reading.whole(), len(ids), retained, strings.Join(incompleteSources(reading.sources), " "))
	p.send(ctx, InventorySessionID, "s/"+cloudops.ChannelSegment(p.MachineID)+"/"+InventorySessionID, inventory, "inventory")
}

func (p *Publisher) inventoryIDs(reading sessionReading, seen []string) []string {
	if reading.whole() {
		return seen
	}
	ids := seen
	for id, row := range p.index.inventoried {
		if _, still := reading.rows[id]; still {
			continue
		}
		source := owningSource(id, row)
		if complete, answered := reading.sources[source]; answered && complete {
			continue
		}
		if row.tty != "" && reading.ttys[row.tty] {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

func (p *Publisher) rememberInventory(reading sessionReading, ids []string) int {
	retained := 0
	for _, id := range ids {
		if _, seen := reading.rows[id]; !seen {
			retained++
		}
	}
	kept := make(map[string]inventoriedRow, len(ids))
	for _, id := range ids {
		if row, seen := reading.rows[id]; seen {
			kept[id] = row
			continue
		}
		kept[id] = p.index.inventoried[id]
	}
	p.index.inventoried = kept
	p.mu.Lock()
	for id := range p.index.held {
		if _, still := kept[id]; !still {
			delete(p.index.held, id)
			delete(p.audience.richAudiences, "s/"+cloudops.ChannelSegment(p.MachineID)+"/"+cloudops.ChannelSegment(id))
		}
	}
	p.mu.Unlock()
	return retained
}

func incompleteSources(sources map[string]bool) []string {
	var out []string
	for source, complete := range sources {
		if !complete {
			out = append(out, source)
		}
	}
	sort.Strings(out)
	return out
}

func (p *Publisher) send(ctx context.Context, key, channel string, body []byte, what string) {
	if p.Publish == nil {
		return
	}
	out := cloudport.SnapshotFrame{Channel: channel, Class: string(domaincloud.ClassStream), Payload: body}
	if strings.HasPrefix(channel, "s/") && key != InventorySessionID {
		p.sched.rowsSent++
	}
	if err := p.Publish(ctx, out); err != nil {
		p.logf("cloud: the %s snapshot was not published: %v", what, err)
		p.forget(key)
		p.index.unsent++
	}
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Publisher) platform() string {
	if p.Platform != "" {
		return p.Platform
	}
	return "unknown"
}

func (p *Publisher) logf(format string, args ...any) {
	if p.Log != nil {
		p.Log(format, args...)
	}
}
