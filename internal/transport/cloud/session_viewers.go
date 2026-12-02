package cloud

import (
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/cloudops"
)

// MayHaveSessionViewer protects native terminal watches and rich Session
// subscriptions. A machine-list viewer or a direct carrier by itself does
// not say which Session is open.
func (l *Link) MayHaveSessionViewer(id string, maxAge time.Duration) bool {
	l.mu.Lock()
	enabled, connected := l.settings.Enabled && l.identity.Valid(), l.state == adaptercloud.StateConnected
	l.mu.Unlock()
	if !enabled {
		return false
	}
	if !connected || l.publisher == nil {
		return true
	}
	return l.watchesTerminal(id) || l.publisher.mayHaveSessionViewer(id, maxAge)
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
}
