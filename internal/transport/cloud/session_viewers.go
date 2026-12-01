package cloud

import adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"

// MayHaveSessionViewers uses the broad relay audience because an idle rich
// row does not receive a fresh per-Session subscriber count.
func (l *Link) MayHaveSessionViewers() bool {
	l.mu.Lock()
	enabled, connected := l.settings.Enabled && l.identity.Valid(), l.state == adaptercloud.StateConnected
	l.mu.Unlock()
	if !enabled {
		return false
	}
	if !connected || l.publisher == nil {
		return true
	}
	return l.publisher.mayHaveSessionViewers()
}

func (p *Publisher) mayHaveSessionViewers() bool {
	if p.DirectWatching != nil && p.DirectWatching() {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Quiet status rows restate on their heartbeat, on the next unwatched probe.
	return p.restate || p.emptyAt.IsZero() || !p.emptyAt.After(p.viewerAt) || p.now().Sub(p.emptyAt) > Heartbeat+UnwatchedProbe
}
