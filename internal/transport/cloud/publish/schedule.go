package publish

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type tickDecision uint8

const (
	tickRunPass tickDecision = iota
	tickEnterUnwatchedDescriptorOnly
	tickUnwatchedProbePass
	tickDescriptorOnly
)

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

func (p *Publisher) Snapshot(ctx context.Context) (cloudops.SessionsStated, *cloudops.Refusal) {
	return p.SnapshotFrom(ctx, "", true)
}

func (p *Publisher) SnapshotFrom(ctx context.Context, sender string, first bool) (cloudops.SessionsStated, *cloudops.Refusal) {
	answer := make(chan snapshotResult, 1)
	p.mu.Lock()
	if !p.sched.running {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_starting",
			Message: "This machine has not started publishing its Sessions yet; try again shortly."}
	}
	if len(p.sched.asks) >= SessionSnapshotWaitersLimit {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 429, Code: "cloud_read_busy",
			Message: "This machine is already stating its Sessions to many viewers; try again shortly.",
			Detail:  map[string]any{"limit": SessionSnapshotWaitersLimit, "retry_after": 5}}
	}
	p.sched.asks = append(p.sched.asks, answer)
	if first && !p.sched.stating {
		for viewer, last := range p.sched.firstBySender {
			if p.now().Sub(last) >= p.interval() {
				delete(p.sched.firstBySender, viewer)
			}
		}
		last := p.sched.firstBySender[sender]
		if last.IsZero() && len(p.sched.firstBySender) < SessionSnapshotWaitersLimit {
			p.sched.firstBySender[sender] = p.now()
			p.sched.urgent = true
		}
	}
	p.mu.Unlock()
	p.nudge()
	select {
	case result := <-answer:
		return result.stated, result.refusal
	case <-ctx.Done():
		p.mu.Lock()
		for i, waiting := range p.sched.asks {
			if waiting == answer {
				p.sched.asks = append(p.sched.asks[:i], p.sched.asks[i+1:]...)
				break
			}
		}
		if len(p.sched.asks) == 0 {
			p.sched.urgent = false
		}
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_reconnecting",
			Message: "This machine's Cloud line went down before its Sessions were stated."}
	}
}

func (p *Publisher) restatePass(ctx context.Context) {
	p.mu.Lock()
	asks := p.sched.asks
	p.sched.asks = nil
	p.sched.urgent = false
	p.sched.stating = true
	p.sched.stated = p.now()
	p.mu.Unlock()
	p.resetChangeHistory()
	p.index.unsent = 0
	inventory, reading, ok := p.pass(ctx)
	result := snapshotResult{stated: cloudops.SessionsStated{IDs: inventory, Complete: ok && reading.whole(),
		Generation: p.index.statusPass}}
	if ok && p.index.unsent > 0 {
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
	p.sched.stating = false
	p.mu.Unlock()
}

func (p *Publisher) open() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sched.wake = make(chan struct{}, 1)
	p.sched.settle = make(chan struct{}, 1)
	p.sched.rows = make(chan rowAsk, SessionRowAsksLimit)
	p.sched.rowAsked = map[string]time.Time{}
	p.sched.running = true
	p.sched.stated = time.Time{}
	p.sched.firstBySender = map[string]time.Time{}
	p.sched.urgent = false
	p.sched.stating = false
	return p.sched.wake
}

func (p *Publisher) close() {
	p.mu.Lock()
	asks := p.sched.asks
	rows := p.sched.rows
	p.sched.asks, p.sched.running = nil, false
	if p.audience.richAckCh != nil {
		close(p.audience.richAckCh)
		p.audience.richAckCh = nil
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

var SettleDelays = []time.Duration{200 * time.Millisecond, 1200 * time.Millisecond}

func (p *Publisher) Settle() {
	p.mu.Lock()
	settle := p.sched.settle
	p.mu.Unlock()
	if settle == nil {
		return
	}
	select {
	case settle <- struct{}{}:
	default:
	}
}

const SessionRowAsksLimit = 64
const SessionRowEvery = time.Second

func (p *Publisher) StateRow(ctx context.Context, sender, id string) (cloudops.SessionsStated, *cloudops.Refusal) {
	answer := make(chan snapshotResult, 1)
	p.mu.Lock()
	if !p.sched.running {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 503, Code: "cloud_starting",
			Message: "This machine has not started publishing its Sessions yet; try again shortly."}
	}
	key := sender + "\x00" + id
	now := p.now()
	if last, ok := p.sched.rowAsked[key]; ok && now.Sub(last) < SessionRowEvery {
		p.mu.Unlock()
		return cloudops.SessionsStated{}, &cloudops.Refusal{Status: 429, Code: "cloud_read_busy",
			Message: "This Session's row was asked for a moment ago; try again shortly.",
			Field:   "session_row_rate_limit",
			Detail:  map[string]any{"retry_after": 1}}
	}
	for asked, last := range p.sched.rowAsked {
		if now.Sub(last) >= SessionRowEvery {
			delete(p.sched.rowAsked, asked)
		}
	}
	select {
	case p.sched.rows <- rowAsk{id: id, answer: answer}:
		p.sched.rowAsked[key] = now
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

func (p *Publisher) stateRow(ctx context.Context, ask rowAsk) {
	if p.Look != nil {
		p.Look(ask.id)
	}
	p.forget(ask.id)
	p.forget(statusRowKey(ask.id))
	p.index.unsent = 0
	p.sched.fresh = true
	_, reading, ok := p.pass(ctx)
	p.sched.fresh = false
	if !ok {
		ask.answer <- snapshotResult{refusal: &cloudops.Refusal{Status: 503, Code: "reading_busy",
			Message: "This machine could not read its own Session list; try again shortly."}}
		return
	}
	stated := cloudops.SessionsStated{IDs: []string{}, Complete: true}
	for _, id := range reading.ids {
		if id == ask.id {
			stated.IDs = []string{id}
			if held, ok := p.index.held[id]; ok {
				stated.Row = append(json.RawMessage(nil), held.body...)
			}
			break
		}
	}
	ask.answer <- snapshotResult{stated: stated}
}

func (p *Publisher) nudge() {
	p.mu.Lock()
	wake := p.sched.wake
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
	return len(p.sched.asks) > 0
}

func (p *Publisher) urgentAsk() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sched.urgent && len(p.sched.asks) > 0
}

func (p *Publisher) interval() time.Duration {
	if p.Every > 0 {
		return p.Every
	}
	return SnapshotInterval
}

func (p *Publisher) windowOpen() bool { return p.windowLeft() <= 0 }

func (p *Publisher) windowLeft() time.Duration {
	every := p.interval()
	p.mu.Lock()
	stated := p.sched.stated
	p.mu.Unlock()
	if stated.IsZero() {
		return 0
	}
	return every - p.now().Sub(stated)
}

func (p *Publisher) Pass(ctx context.Context) { p.tick(ctx) }

func (p *Publisher) tick(ctx context.Context) {
	now := p.now()
	switch decideTick(now, p.audience.probedAt, p.Watched(), p.audience.unwatched) {
	case tickRunPass:
		p.wakeViewer()
		_, _, _ = p.pass(ctx)
	case tickEnterUnwatchedDescriptorOnly:
		p.audience.unwatched = true
		p.audience.probedAt = now
		p.logf("cloud: no viewer is connected; Session rows wait until one is, and the descriptor keeps its heartbeat")
		if afterLog := p.now(); afterLog.Sub(p.audience.probedAt) >= UnwatchedProbe {
			p.audience.probedAt = afterLog
			_, _, _ = p.pass(ctx)
			return
		}
		p.index.unsent = 0
		p.refreshTasks(ctx, nil)
		p.publishDescriptor(ctx)
	case tickUnwatchedProbePass:
		p.audience.probedAt = now
		_, _, _ = p.pass(ctx)
	case tickDescriptorOnly:
		p.index.unsent = 0
		p.refreshTasks(ctx, nil)
		p.publishDescriptor(ctx)
	}
}

func (p *Publisher) resetChangeHistory() {
	p.index.published = map[string][32]byte{}
	p.index.sent = map[string]time.Time{}
	p.index.steady = map[string][32]byte{}
}

func (p *Publisher) changed(key string, identity []byte) bool {
	return p.changedCoalesced(key, identity, identity)
}

func (p *Publisher) changedCoalesced(key string, identity, steady []byte) bool {
	return p.changedInWindow(key, identity, steady, p.volatileEvery())
}

func (p *Publisher) changedInWindow(key string, identity, steady []byte, window time.Duration) bool {
	sum := sha256.Sum256(identity)
	steadySum := sha256.Sum256(steady)
	now := p.now()
	last, sent := p.index.sent[key]
	if p.index.published[key] == sum && now.Sub(last) < Heartbeat {
		return false
	}
	if sent && p.index.steady[key] == steadySum && now.Sub(last) < window {
		return false
	}
	if p.index.published == nil {
		p.index.published = map[string][32]byte{}
	}
	if p.index.sent == nil {
		p.index.sent = map[string]time.Time{}
	}
	if p.index.steady == nil {
		p.index.steady = map[string][32]byte{}
	}
	p.index.published[key], p.index.sent[key], p.index.steady[key] = sum, now, steadySum
	return true
}

func (p *Publisher) forget(key string) {
	delete(p.index.published, key)
	delete(p.index.sent, key)
	delete(p.index.steady, key)
}

func (p *Publisher) volatileEvery() time.Duration {
	if p.VolatileEvery != 0 {
		return p.VolatileEvery
	}
	return SessionRowVolatileSecondsLimit * time.Second
}

const SessionRowVolatileSecondsLimit = 15

var volatileSessionRowFields = [][]string{
	{"activity", "at"},
	{"agents"},
}

var tokenCount = regexp.MustCompile(`[↑↓]?\s*\d[\d.,]*\s*[kKmM]?\s+tokens`)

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

func withoutTokenCount(line string) string {
	return tokenCount.ReplaceAllString(line, "tokens")
}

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

func unverified(row map[string]any) bool {
	source, _ := row["source"].(map[string]any)
	return source != nil && source["freshness"] == "unverified"
}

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

func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}
