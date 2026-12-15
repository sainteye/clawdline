package publish

import (
	"context"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
)

type richAudience struct {
	sequence uint64
	fanout   int
	at       time.Time
}

func (p *Publisher) wakeViewer() {
	if !p.audience.unwatched {
		return
	}
	p.audience.unwatched = false
	delete(p.index.published, descriptorKey)
	p.logf("cloud: a viewer is connected; Session rows are published again")
}

// Watched reports whether a viewer may be connected.
func (p *Publisher) Watched() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.audience.restate || p.audience.emptyAt.IsZero() || !p.audience.emptyAt.After(p.audience.viewerAt)
}

// Acked records a relay fanout receipt for status/descriptor channels.
func (p *Publisher) Acked(ch string, fanout int) {
	if !strings.HasPrefix(ch, "ss/") && !strings.HasPrefix(ch, "orch/") {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if fanout > 0 {
		p.audience.viewerAt = p.now()
	} else {
		p.audience.emptyAt = p.now()
	}
}

// RichRowAcked records a relay fanout receipt for one rich Session channel.
func (p *Publisher) RichRowAcked(ch string, seq uint64, fanout int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prior, exists := p.audience.richAudiences[ch]
	if (exists && seq <= prior.sequence) || (!exists && len(p.audience.richAudiences) >= InventoryLimit) {
		return
	}
	if p.audience.richAudiences == nil {
		p.audience.richAudiences = make(map[string]richAudience)
	}
	p.audience.richAudiences[ch] = richAudience{sequence: seq, fanout: fanout, at: p.now()}
	if p.audience.richAckCh != nil {
		close(p.audience.richAckCh)
		p.audience.richAckCh = nil
	}
}

// Seen records that device sent an authenticated envelope to this machine.
func (p *Publisher) Seen(device string) {
	if device == "" || device == p.MachineID {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.audience.viewerAt = p.now()
	if p.audience.audience[device] {
		return
	}
	if p.audience.audience == nil {
		p.audience.audience = map[string]bool{}
	}
	p.audience.audience[device] = true
	p.audience.restate = true
	p.logf("cloud: %s has been heard from and holds nothing this machine has stated; the next pass states it all again", device)
}

// RestateContentKey schedules a full re-statement after a content-key rotation.
func (p *Publisher) RestateContentKey() {
	p.mu.Lock()
	p.audience.restate = true
	p.audience.viewerAt = p.now()
	p.mu.Unlock()
}

func (p *Publisher) takeRestate() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	owed := p.audience.restate
	p.audience.restate = false
	return owed
}

func (p *Publisher) forgetAudience() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.audience.audience = map[string]bool{}
	p.audience.richAudiences = nil
	if p.audience.richAckCh != nil {
		close(p.audience.richAckCh)
		p.audience.richAckCh = nil
	}
	p.audience.restate = false
	p.audience.viewerAt, p.audience.emptyAt = time.Time{}, time.Time{}
}

func (p *Publisher) richRowWindow(ch string, direct bool) time.Duration {
	window := p.volatileEvery()
	if direct || window < 0 {
		return window
	}
	p.mu.Lock()
	receipt, seen := p.audience.richAudiences[ch]
	p.mu.Unlock()
	if seen && receipt.fanout == 0 {
		return max(window, UnwatchedProbe)
	}
	return window
}

// MayHaveSessionViewer also protects against missing evidence for callers that
// do not have an explicit grace period.
func (p *Publisher) MayHaveSessionViewer(id string, maxAge time.Duration) bool {
	watching, known := p.SessionViewer(id, maxAge)
	return watching || !known
}

// SessionViewer distinguishes a target viewer from unavailable evidence.
func (p *Publisher) SessionViewer(id string, maxAge time.Duration) (watching, known bool) {
	enabled, connected := true, true
	if p.ConnectionState != nil {
		enabled, connected = p.ConnectionState()
	}
	if !enabled {
		return false, true
	}
	if p.WatchesTerminal != nil && p.WatchesTerminal(id) {
		return true, true
	}
	direct := p.DirectWatching != nil && p.DirectWatching()
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	channel := "s/" + cloudops.ChannelSegment(p.MachineID) + "/" + cloudops.ChannelSegment(id)
	receipt, seen := p.audience.richAudiences[channel]
	fresh := seen && now.Sub(receipt.at) <= maxAge
	if fresh && receipt.fanout > 0 {
		return true, true
	}
	if !connected || p.audience.restate {
		return false, false
	}
	if fresh {
		return false, true
	}
	empty := !direct && !p.audience.emptyAt.IsZero() && p.audience.emptyAt.After(p.audience.viewerAt) &&
		now.Sub(p.audience.emptyAt) <= Heartbeat+UnwatchedProbe
	return false, empty
}

// ProbeSessionViewer refreshes one Session's rich-row audience receipt when
// Cloud is connected with active viewers and its last receipt is stale.
func (p *Publisher) ProbeSessionViewer(ctx context.Context, id string, maxAge time.Duration) {
	if p.ConnectionState != nil {
		enabled, connected := p.ConnectionState()
		if !enabled || !connected {
			return
		}
	}
	if p.WatchesTerminal != nil && p.WatchesTerminal(id) {
		return
	}
	direct := p.DirectWatching != nil && p.DirectWatching()
	channel := "s/" + cloudops.ChannelSegment(p.MachineID) + "/" + cloudops.ChannelSegment(id)
	p.mu.Lock()
	if p.audience.restate || !p.sched.running {
		p.mu.Unlock()
		return
	}
	now := p.now()
	prior, seen := p.audience.richAudiences[channel]
	if seen && now.Sub(prior.at) <= maxAge {
		p.mu.Unlock()
		return
	}
	if !direct && !p.audience.emptyAt.IsZero() && p.audience.emptyAt.After(p.audience.viewerAt) && now.Sub(p.audience.emptyAt) <= Heartbeat+UnwatchedProbe {
		p.mu.Unlock()
		return
	}
	priorSeq := prior.sequence
	p.mu.Unlock()

	timeout := p.ProbeAckTimeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, refusal := p.StateRow(probeCtx, "daemon:work-auto-close", id); refusal != nil {
		return
	}
	for {
		p.mu.Lock()
		if !p.sched.running {
			p.mu.Unlock()
			return
		}
		if receipt, ok := p.audience.richAudiences[channel]; ok && receipt.sequence > priorSeq && p.now().Sub(receipt.at) <= maxAge {
			p.mu.Unlock()
			return
		}
		waitCh := p.richAckWaitLocked()
		p.mu.Unlock()
		select {
		case <-waitCh:
		case <-probeCtx.Done():
			return
		}
	}
}

func (p *Publisher) richAckWaitLocked() <-chan struct{} {
	if p.audience.richAckCh == nil {
		p.audience.richAckCh = make(chan struct{})
	}
	return p.audience.richAckCh
}
