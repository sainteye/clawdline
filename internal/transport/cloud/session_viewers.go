package cloud

import (
	"context"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/cloudops"
)

// MayHaveSessionViewer protects native terminal watches and rich Session
// subscriptions. A machine-list viewer or a direct carrier by itself does
// not say which Session is open.
func (l *Link) MayHaveSessionViewer(id string, maxAge time.Duration) bool {
	enabled, connected, pub := l.viewerPresenceState()
	if !enabled {
		return false
	}
	if !connected || pub == nil {
		return true
	}
	return l.watchesTerminal(id) || pub.mayHaveSessionViewer(id, maxAge)
}

// ProbeSessionViewer refreshes one Session's rich-row audience receipt when
// Cloud is connected with active viewers and this Session's last receipt is
// missing or older than maxAge. Callers run this outside any terminal write
// lane and re-check MayHaveSessionViewer inside the guarded close.
func (l *Link) ProbeSessionViewer(ctx context.Context, id string, maxAge time.Duration) {
	enabled, connected, pub := l.viewerPresenceState()
	if !enabled || !connected || pub == nil || l.watchesTerminal(id) {
		return
	}
	pub.probeSessionViewer(ctx, id, maxAge)
}

func (l *Link) setTransport(tr *adaptercloud.Transport) {
	l.mu.Lock()
	l.transport = tr
	l.mu.Unlock()
}

func (l *Link) viewerPresenceState() (enabled, connected bool, pub *Publisher) {
	l.mu.Lock()
	enabled = l.settings.Enabled && l.identity.Valid()
	state := l.state
	transport := l.transport
	pub = l.publisher
	l.mu.Unlock()
	if transport != nil {
		connected = transport.State() == adaptercloud.StateConnected
	} else {
		connected = state == adaptercloud.StateConnected
	}
	return enabled, connected, pub
}

func (l *Link) watchesTerminal(id string) bool {
	l.terminalMu.Lock()
	defer l.terminalMu.Unlock()
	now := l.opts.Now()
	for _, watch := range l.terminalConnections {
		if string(watch.terminalID) == id && !watch.denied && watch.expires.After(now) {
			return true
		}
	}
	return false
}

func (p *Publisher) mayHaveSessionViewer(id string, maxAge time.Duration) bool {
	direct := p.DirectWatching != nil && p.DirectWatching()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restate {
		return true
	}
	now := p.now()
	channel := "s/" + cloudops.ChannelSegment(p.MachineID) + "/" + cloudops.ChannelSegment(id)
	if receipt, seen := p.richAudiences[channel]; seen && now.Sub(receipt.at) <= maxAge {
		return receipt.fanout != 0
	}
	return direct || p.emptyAt.IsZero() || !p.emptyAt.After(p.viewerAt) || now.Sub(p.emptyAt) > Heartbeat+UnwatchedProbe
}

func (p *Publisher) probeSessionViewer(ctx context.Context, id string, maxAge time.Duration) {
	direct := p.DirectWatching != nil && p.DirectWatching()
	channel := "s/" + cloudops.ChannelSegment(p.MachineID) + "/" + cloudops.ChannelSegment(id)
	p.mu.Lock()
	if p.restate || !p.running {
		p.mu.Unlock()
		return
	}
	now := p.now()
	prior, seen := p.richAudiences[channel]
	if seen && now.Sub(prior.at) <= maxAge {
		p.mu.Unlock()
		return
	}
	if !direct && !p.emptyAt.IsZero() && p.emptyAt.After(p.viewerAt) && now.Sub(p.emptyAt) <= Heartbeat+UnwatchedProbe {
		p.mu.Unlock()
		return
	}
	priorSeq := prior.sequence
	p.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, CloudTerminalDirectAckSecondsLimit*time.Second)
	defer cancel()
	if _, refusal := p.StateRow(probeCtx, "daemon:work-auto-close", id); refusal != nil {
		return
	}
	for {
		p.mu.Lock()
		if !p.running {
			p.mu.Unlock()
			return
		}
		if receipt, ok := p.richAudiences[channel]; ok && receipt.sequence > priorSeq && p.now().Sub(receipt.at) <= maxAge {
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
	if p.richAckCh == nil {
		p.richAckCh = make(chan struct{})
	}
	return p.richAckCh
}

type richAudience struct {
	sequence uint64
	fanout   int
	at       time.Time
}

func (p *Publisher) richRowAcked(ch string, seq uint64, fanout int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prior, exists := p.richAudiences[ch]
	if (exists && seq <= prior.sequence) || (!exists && len(p.richAudiences) >= InventoryLimit) {
		return
	}
	if p.richAudiences == nil {
		p.richAudiences = make(map[string]richAudience)
	}
	p.richAudiences[ch] = richAudience{sequence: seq, fanout: fanout, at: p.now()}
	if p.richAckCh != nil {
		close(p.richAckCh)
		p.richAckCh = nil
	}
}
