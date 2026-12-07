package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// tickDecision classifies what one periodic Run/Pass tick should execute given
// the current audience state and probe clock.
type tickDecision uint8

const (
	tickRunPass tickDecision = iota
	tickEnterUnwatchedDescriptorOnly
	tickUnwatchedProbePass
	tickDescriptorOnly
)

// decideTick is the pure scheduling rule for periodic publisher ticks:
//   - When watched, always run a full pass.
//   - When transitioning into unwatched, record the transition and emit only
//     the descriptor heartbeat.
//   - While unwatched, run a full probe pass every UnwatchedProbe so stale
//     zero-fanout evidence cannot silence rows for a whole Heartbeat.
//   - Otherwise emit only the descriptor heartbeat.
func decideTick(now, probedAt time.Time, watched, unwatched bool) tickDecision {
	if watched {
		return tickRunPass
	}
	if !unwatched {
		return tickEnterUnwatchedDescriptorOnly
	}
	if now.Sub(probedAt) >= UnwatchedProbe {
		return tickUnwatchedProbePass
	}
	return tickDescriptorOnly
}

// Snapshot is `sessions.snapshot`: every Session row back on its own channel,
// then the inventory that names them, and — once those are handed to the
// relay — the ids that inventory named.
//
// **A page that has just connected may be holding nothing.** The relay
// replays each channel's last envelope from memory, the memory dies when the
// account's object is evicted, and `changed` re-sends an unchanged row only
// when its heartbeat comes due. `Seen` covers a device this socket has never
// heard from, but a phone that was heard from hours ago and comes back after
// an eviction is not new to it, and before this word it was shown whichever
// rows happened to change until each heartbeat came round (240 seconds). The
// page asks this on every connection that did not take over a live socket
// (`_recoverSessions` in `net/cloud-client.js`) and shows the machine as
// sending until the rows named here have arrived.
//
// Called on the Cloud service's goroutine; the pass itself runs on Run's, so
// the skip memory keeps a single owner.
func (p *Publisher) Snapshot(ctx context.Context) (cloudops.SessionsStated, *cloudops.Refusal) {
	return p.SnapshotFrom(ctx, "", true)
}

// SnapshotFrom lets a viewer's first recovery start a complete pass now. The
// sender is authenticated by the transport; one sender cannot buy another
// immediate pass inside the same window by repeating the first flag.
func (p *Publisher) SnapshotFrom(ctx context.Context, sender string, first bool) (cloudops.SessionsStated, *cloudops.Refusal) {
	answer := make(chan snapshotResult, 1)
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_starting",
			Message: "This machine has not started publishing its Sessions yet; try again shortly."}
	}
	if len(p.asks) >= SessionSnapshotWaitersLimit {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 429, Code: "cloud_read_busy",
			Message: "This machine is already stating its Sessions to many viewers; try again shortly.",
			Detail:  map[string]any{"limit": SessionSnapshotWaitersLimit, "retry_after": 5}}
	}
	p.asks = append(p.asks, answer)
	if first && !p.stating {
		for viewer, last := range p.firstBySender {
			if p.now().Sub(last) >= p.interval() {
				delete(p.firstBySender, viewer)
			}
		}
		last := p.firstBySender[sender]
		if last.IsZero() && len(p.firstBySender) < SessionSnapshotWaitersLimit {
			p.firstBySender[sender] = p.now()
			p.urgent = true
		}
	}
	p.mu.Unlock()
	p.nudge()
	select {
	case result := <-answer:
		return result.stated, result.refusal
	case <-ctx.Done():
		p.mu.Lock()
		for i, waiting := range p.asks {
			if waiting == answer {
				p.asks = append(p.asks[:i], p.asks[i+1:]...)
				break
			}
		}
		if len(p.asks) == 0 {
			p.urgent = false
		}
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_reconnecting",
			Message: "This machine's Cloud line went down before its Sessions were stated."}
	}
}

// restatePass forgets what the wire was told, publishes everything again and
// answers everybody waiting for that.
func (p *Publisher) restatePass(ctx context.Context) {
	p.mu.Lock()
	asks := p.asks
	p.asks = nil
	p.urgent = false
	p.stating = true
	p.stated = p.now()
	p.mu.Unlock()
	p.resetChangeHistory()
	p.unsent = 0
	inventory, reading, ok := p.pass(ctx)
	result := snapshotResult{stated: cloudops.SessionsStated{IDs: inventory, Complete: ok && reading.whole(),
		Generation: p.statusPass}}
	if ok && p.unsent > 0 {
		// A row that did not leave would be named and never arrive; the page
		// retries a busy answer once, five seconds on.
		result = snapshotResult{refusal: &cloudops.Refusal{Status: 503, Code: "reading_busy",
			Message: "This machine could not send every Session row just now; try again shortly."}}
	} else if !ok {
		result = snapshotResult{refusal: &cloudops.Refusal{Status: 503, Code: "reading_busy",
			Message: "This machine could not read its own Session list; try again shortly."}}
	}
	for _, answer := range asks {
		answer <- result
	}
	p.mu.Lock()
	p.stating = false
	p.mu.Unlock()
}

// open marks Run as up and returns the channel that wakes it.
func (p *Publisher) open() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wake = make(chan struct{}, 1)
	p.settle = make(chan struct{}, 1)
	p.rows = make(chan rowAsk, SessionRowAsksLimit)
	p.rowAsked = map[string]time.Time{}
	p.running = true
	p.stated = time.Time{}
	p.firstBySender = map[string]time.Time{}
	p.urgent = false
	p.stating = false
	return p.wake
}

// close answers everybody still waiting: the line they asked on is gone.
func (p *Publisher) close() {
	p.mu.Lock()
	asks := p.asks
	rows := p.rows
	p.asks, p.running = nil, false
	if p.richAckCh != nil {
		close(p.richAckCh)
		p.richAckCh = nil
	}
	p.mu.Unlock()
	refusal := &cloudops.Refusal{Status: 503, Code: "cloud_reconnecting",
		Message: "This machine's Cloud line went down before its Sessions were stated."}
	for _, answer := range asks {
		answer <- snapshotResult{refusal: refusal}
	}
	if rows != nil {
		for {
			select {
			case ask := <-rows:
				ask.answer <- snapshotResult{refusal: refusal}
			default:
				return
			}
		}
	}
}

// SettleDelays are when, after a person acted on a Session from a page, the
// publisher looks again instead of waiting for its next pass. The first catches
// the screen the press left; the second the one the session drew after it — an
// answered question's next question, a ticked box. Measured on 2026-10-12: a
// press was answered on the machine in well under a second, and the row that
// showed its effect then waited up to SnapshotInterval (five seconds) for the
// next pass, which is the wait a phone saw after every tap.
var SettleDelays = []time.Duration{200 * time.Millisecond, 1200 * time.Millisecond}

// Settle asks for SettleDelays' passes, with the session list built fresh for
// each. It never waits, and presses that come while a sequence is pending start
// it again rather than adding passes.
func (p *Publisher) Settle() {
	p.mu.Lock()
	settle := p.settle
	p.mu.Unlock()
	if settle == nil {
		return
	}
	select {
	case settle <- struct{}{}:
	default:
	}
}

// SessionRowAsksLimit is how many `sessions.row` asks may wait for Run. Past
// it the sender is answered 429 cloud_read_busy; each ask is one fresh pass,
// answered in order, so the lane drains as fast as the machine can read.
const SessionRowAsksLimit = 64

// SessionRowEvery is how often one viewer may ask for one row (StateRow).
// A page asks once per six seconds while it waits (`relay-reader.ts`
// QUESTION_RESTATE_MS); this only stops a page that misbehaves from buying a
// fresh session build on every envelope.
const SessionRowEvery = time.Second

// StateRow is `sessions.row`: one Session's row back on its channel now, built
// fresh, whether or not it changed. A page with a Session open and waiting asks
// it when the question has not come, because the machine sends a row only when
// it changes and a Session stopped on a question does not change — and the
// whole restatement it asked before waited for this machine's next pass, five
// seconds at worst, measured on 2026-10-12 as four seconds of "could not read
// the choices" between opening the Session and its options.
func (p *Publisher) StateRow(ctx context.Context, sender, id string) (cloudops.SessionsStated, *cloudops.Refusal) {
	answer := make(chan snapshotResult, 1)
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_starting",
			Message: "This machine has not started publishing its Sessions yet; try again shortly."}
	}
	key := sender + "\x00" + id
	now := p.now()
	if last, ok := p.rowAsked[key]; ok && now.Sub(last) < SessionRowEvery {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 429, Code: "cloud_read_busy",
			Message: "This Session's row was asked for a moment ago; try again shortly.",
			Field:   "session_row_rate_limit",
			Detail:  map[string]any{"retry_after": 1}}
	}
	for asked, last := range p.rowAsked {
		if now.Sub(last) >= SessionRowEvery {
			delete(p.rowAsked, asked)
		}
	}
	select {
	case p.rows <- rowAsk{id: id, answer: answer}:
		p.rowAsked[key] = now
		p.mu.Unlock()
	default:
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 429, Code: "cloud_read_busy",
			Message: "This machine is already stating its Sessions to many viewers; try again shortly.",
			Field:   "session_row_queue_full",
			Detail:  map[string]any{"limit": SessionRowAsksLimit, "retry_after": 1}}
	}
	select {
	case result := <-answer:
		return result.stated, result.refusal
	case <-ctx.Done():
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_reconnecting",
			Message: "This machine's Cloud line went down before the Session was stated."}
	}
}

// stateRow forgets that one row was sent, so the fresh pass sends it again,
// and answers with it named, and carried, only if the reading had it. Both of its rows: the
// list a page draws beside the opened pane reads the ss/ one, and a page that
// missed its last ss/ row would otherwise hear nothing until the row changed.
func (p *Publisher) stateRow(ctx context.Context, ask rowAsk) {
	if p.Look != nil {
		p.Look(ask.id)
	}
	p.forget(ask.id)
	p.forget(statusRowKey(ask.id))
	p.unsent = 0
	p.fresh = true
	_, reading, ok := p.pass(ctx)
	p.fresh = false
	if !ok {
		ask.answer <- snapshotResult{refusal: &cloudops.Refusal{Status: 503, Code: "reading_busy",
			Message: "This machine could not read its own Session list; try again shortly."}}
		return
	}
	stated := cloudops.SessionsStated{IDs: []string{}, Complete: true}
	for _, id := range reading.ids {
		if id == ask.id {
			stated.IDs = []string{id}
			// The bytes the s/ channel was just given, so a page that held no
			// subscription to it at that moment still has the question.
			if held, ok := p.held[id]; ok {
				stated.Row = append(json.RawMessage(nil), held.body...)
			}
			break
		}
	}
	ask.answer <- snapshotResult{stated: stated}
}

// nudge wakes Run without waiting for it.
func (p *Publisher) nudge() {
	p.mu.Lock()
	wake := p.wake
	p.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (p *Publisher) asked() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.asks) > 0
}

func (p *Publisher) urgentAsk() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.urgent && len(p.asks) > 0
}

func (p *Publisher) interval() time.Duration {
	if p.Every > 0 {
		return p.Every
	}
	return SnapshotInterval
}

func (p *Publisher) windowOpen() bool { return p.windowLeft() <= 0 }

// windowLeft is how long until the next re-statement may go out.
func (p *Publisher) windowLeft() time.Duration {
	every := p.interval()
	p.mu.Lock()
	stated := p.stated
	p.mu.Unlock()
	if stated.IsZero() {
		return 0
	}
	return every - p.now().Sub(stated)
}

// Pass publishes one round, for a caller that drives the clock itself. It is
// the round Run's ticker makes.
func (p *Publisher) Pass(ctx context.Context) { p.tick(ctx) }

// tick is one round of Run's clock. While nobody watches (Watched) it states
// only the descriptor: its heartbeat is what a viewer arriving later needs
// first, and the rows that viewer needs come from the `sessions.snapshot`
// it asks on connecting (`relay-reader.ts`), which restatePass answers with
// a list built then. Measured on 2026-10-17: 409 publications
// in ten minutes, every one fanned out to nobody, and with no local console
// open each pass built the whole list (about 90 ms of CPU) to send them.
func (p *Publisher) tick(ctx context.Context) {
	now := p.now()
	switch decideTick(now, p.probedAt, p.Watched(), p.unwatched) {
	case tickRunPass:
		p.wakeViewer()
		_, _, _ = p.pass(ctx)
	case tickEnterUnwatchedDescriptorOnly:
		p.unwatched = true
		p.probedAt = now
		p.logf("cloud: no viewer is connected; Session rows wait until one is, and the descriptor keeps its heartbeat")
		if afterLog := p.now(); afterLog.Sub(p.probedAt) >= UnwatchedProbe {
			p.probedAt = afterLog
			_, _, _ = p.pass(ctx)
			return
		}
		p.unsent = 0
		p.refreshTasks(ctx, nil)
		p.publishDescriptor(ctx)
	case tickUnwatchedProbePass:
		p.probedAt = now
		_, _, _ = p.pass(ctx)
	case tickDescriptorOnly:
		p.unsent = 0
		p.refreshTasks(ctx, nil)
		p.publishDescriptor(ctx)
	}
}

// Watched answers whether a viewer may be connected: nothing since this
// socket came up says otherwise, or the newest evidence of a viewer is no
// older than the newest status publication that reached nobody.
func (p *Publisher) Watched() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.restate || p.emptyAt.IsZero() || !p.emptyAt.After(p.viewerAt)
}

// Acked is the relay's receipt for one publication on ch, with how many
// sockets it was fanned out to. Only the status channels count: ss/ and
// orch/ reach every viewer socket that reads Sessions without a
// subscription, so a fan-out of zero there is nobody connected, where on s/
// it is only nobody subscribed. Called on the transport's read loop.
func (p *Publisher) Acked(ch string, fanout int) {
	if !strings.HasPrefix(ch, "ss/") && !strings.HasPrefix(ch, "orch/") {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if fanout > 0 {
		p.viewerAt = p.now()
	} else {
		p.emptyAt = p.now()
	}
}

func (p *Publisher) richRowWindow(ch string, direct bool) time.Duration {
	window := p.volatileEvery()
	if direct || window < 0 {
		return window
	}
	p.mu.Lock()
	receipt, seen := p.richAudiences[ch]
	p.mu.Unlock()
	if seen && receipt.fanout == 0 {
		// A new subscriber can arrive before the next receipt. Use the
		// existing probe interval so stale audience evidence can only delay
		// changes to volatile fields briefly.
		return max(window, UnwatchedProbe)
	}
	return window
}

func (p *Publisher) resetChangeHistory() {
	p.published = map[string][32]byte{}
	p.sent = map[string]time.Time{}
	p.steady = map[string][32]byte{}
}

// changed reports whether this key is due to be published: because what a
// viewer reads differs from last time, or because the heartbeat came due.
func (p *Publisher) changed(key string, identity []byte) bool {
	return p.changedCoalesced(key, identity, identity)
}

// changedCoalesced is changed for a value with volatile fields: steady is its
// identity without them. A change that leaves steady as last sent goes out
// only once the key's window (volatileEvery) has passed since it last went
// out; the next pass after that carries the newest value. Any change to steady
// goes at once, and every send starts the window again.
func (p *Publisher) changedCoalesced(key string, identity, steady []byte) bool {
	return p.changedInWindow(key, identity, steady, p.volatileEvery())
}

func (p *Publisher) changedInWindow(key string, identity, steady []byte, window time.Duration) bool {
	sum := sha256.Sum256(identity)
	steadySum := sha256.Sum256(steady)
	now := p.now()
	last, sent := p.sent[key]
	if p.published[key] == sum && now.Sub(last) < Heartbeat {
		return false
	}
	if sent && p.steady[key] == steadySum && now.Sub(last) < window {
		return false
	}
	if p.published == nil {
		p.published = map[string][32]byte{}
	}
	if p.sent == nil {
		p.sent = map[string]time.Time{}
	}
	if p.steady == nil {
		p.steady = map[string][32]byte{}
	}
	p.published[key], p.sent[key], p.steady[key] = sum, now, steadySum
	return true
}

// forget drops what was recorded of a key that did not leave, so the next
// pass sends it again.
func (p *Publisher) forget(key string) {
	delete(p.published, key)
	delete(p.sent, key)
	delete(p.steady, key)
}

func (p *Publisher) volatileEvery() time.Duration {
	if p.VolatileEvery != 0 {
		return p.VolatileEvery
	}
	return SessionRowVolatileSecondsLimit * time.Second
}

// SessionRowVolatileSecondsLimit is how often a row whose only change is in
// its volatile fields (volatileFree) is re-sent to Cloud. While a Session
// works its activity time, its sub-agents and the token count in its line move
// on nearly every five-second pass; on the running daemon (2026-10-09) those
// three made 268 of every 288 row changes once the clock was out. Any other
// change — state, work state, title, the line's words, attention, a pending
// question — goes out at once and starts the row's window again. The local
// event stream is not coalesced: a screen on this machine stays live.
const SessionRowVolatileSecondsLimit = 15

// volatileSessionRowFields are the row paths volatileFree removes.
// `activity.reply_at` is deliberately not one: it moves only when a person's
// message or an assistant's words land, and an open conversation on a phone
// waits for exactly that (TestAReplyIsNotHeldWithTheActivityTime).
var volatileSessionRowFields = [][]string{
	{"activity", "at"},
	{"agents"},
}

// tokenCount is the provider's running token count in a working line
// ("↓ 757 tokens", "↑ 3.2k tokens"): it moves with every chunk the assistant
// streams.
var tokenCount = regexp.MustCompile(`[↑↓]?\s*\d[\d.,]*\s*[kKmM]?\s+tokens`)

// volatileFree is an identity without the fields that move while a Session
// works and say nothing a viewer must see at once: the activity time, the
// sub-agent list and the line's token count. The row that goes out keeps
// them; a change to them alone waits for the row's window
// (changedCoalesced).
func volatileFree(row map[string]any) map[string]any {
	out := make(map[string]any, len(row))
	for key, value := range row {
		out[key] = value
	}
	for _, path := range volatileSessionRowFields {
		removePath(out, path)
	}
	if line, ok := out["line"].(string); ok {
		out["line"] = withoutTokenCount(line)
	}
	return out
}

// withoutTokenCount is a line with its token count cut out.
func withoutTokenCount(line string) string {
	return tokenCount.ReplaceAllString(line, "tokens")
}

// withoutFreshness copies a row with the freshness-only paths removed, and a
// working line with its clock cut out: the clock moves every second a session
// works, and a page that has `working_since` draws it from there
// (session.WithoutElapsed). A page that has not gets the line again with the
// next real change or the heartbeat.
func withoutFreshness(row map[string]any) map[string]any {
	out := make(map[string]any, len(row))
	for key, value := range row {
		out[key] = value
	}
	for _, path := range freshnessOnlySessionRowFields {
		removePath(out, path)
	}
	if line, ok := out["line"].(string); ok && out["state"] == "working" {
		out["line"] = session.WithoutElapsed(line)
	}
	return out
}

// unverified is whether a row is its source's last reading, held while that
// source's refresh is in progress.
func unverified(row map[string]any) bool {
	source, _ := row["source"].(map[string]any)
	return source != nil && source["freshness"] == "unverified"
}

// removePath deletes one nested key, copying each object it descends into so
// that the row about to be published is not the one being edited.
func removePath(object map[string]any, path []string) {
	if len(path) == 0 {
		return
	}
	if len(path) == 1 {
		delete(object, path[0])
		return
	}
	child, ok := object[path[0]].(map[string]any)
	if !ok {
		return
	}
	copied := make(map[string]any, len(child))
	for key, value := range child {
		copied[key] = value
	}
	removePath(copied, path[1:])
	object[path[0]] = copied
}

// mustJSON encodes for comparison only. An object that will not encode
// compares as the empty document, which makes it look unchanged — which is the
// safe direction: the row itself is encoded separately and a failure there is
// reported.
func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}

// Seen records that `device` is out there and has sent this machine something.
//
// **A viewer that has just arrived holds nothing, and the skip cannot know
// that.** `changed` remembers what this machine last *sent*, which is a fact
// about the wire and not about who was listening to it. The relay hands a
// viewer the latest value of each channel when it connects — but only the ones
// it still has: its Durable Object is evicted and its realign memory goes with
// it, which is exactly the case the hosted console's own recovery path was
// written for (`cloud-client.js`'s `_recoverSessions`: "may follow a relay
// eviction, whose replay holds no rows"). A viewer that arrives after that
// eviction and after this machine's last change is told nothing at all until
// the heartbeat comes due — 240 seconds of a session list that says only that
// it is waiting.
//
// So the machine listens for the one piece of evidence it already receives for
// free: every envelope addressed to it names its sender. A device this
// publisher has not stated its channels to since the socket came up is a
// viewer that needs them, and the next pass gives it the lot. Nothing extra is
// sent to ask the question and nothing is sent when no new device appears, so
// the unchanged-row skip keeps every byte it was saving on an idle machine.
//
// It is bounded by construction: a device is added once per socket, so the
// most this can cost is one full re-statement per paired device per
// connection, and a viewer that asks a hundred things costs exactly one.
//
// Called on the transport's read loop (`Relay.Deliver`), so it takes the lock,
// touches two fields and returns.
func (p *Publisher) Seen(device string) {
	if device == "" || device == p.MachineID {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.viewerAt = p.now()
	if p.audience[device] {
		return
	}
	if p.audience == nil {
		p.audience = map[string]bool{}
	}
	p.audience[device] = true
	p.restate = true
	p.logf("cloud: %s has been heard from and holds nothing this machine has stated; the next pass states it all again", device)
}

// takeRestate answers whether this pass owes the audience a full re-statement,
// and clears the debt.
func (p *Publisher) takeRestate() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	owed := p.restate
	p.restate = false
	return owed
}

// forgetAudience empties the audience, for a socket that is starting.
func (p *Publisher) forgetAudience() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.audience = map[string]bool{}
	p.richAudiences = nil
	if p.richAckCh != nil {
		close(p.richAckCh)
		p.richAckCh = nil
	}
	p.restate = false
	p.viewerAt, p.emptyAt = time.Time{}, time.Time{}
}
