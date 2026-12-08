package cloud

import (
	"context"
	"errors"
	"runtime"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// SetPublishIngress attaches the external snapshot publisher to this Link.
func (l *Link) SetPublishIngress(p cloudport.PublishIngress) {
	l.mu.Lock()
	l.publishIngress = p
	l.mu.Unlock()
}

func (l *Link) currentPublishIngress() cloudport.PublishIngress {
	l.mu.Lock()
	p := l.publishIngress
	l.mu.Unlock()
	return p
}

func (l *Link) publishTransport(fingerprint string, tr *adaptercloud.Transport) {
	l.mu.Lock()
	l.fingerprint = fingerprint
	l.transport = tr
	l.peerGen++
	l.mu.Unlock()
}

// PublishHost returns a live cloudport.PublishHost view backed by this Link,
// remaining current across signing-key rotations.
func (l *Link) PublishHost() cloudport.PublishHost { return linkPublishHost{link: l} }

// PublishSpec returns the non-adapter configuration needed to build a Publisher
// for this Link. ok is false when the Link has no usable identity.
func (l *Link) PublishSpec() (cloudport.PublishSpec, bool) {
	l.mu.Lock()
	id, settings := l.identity, l.settings
	l.mu.Unlock()
	if !settings.Enabled || !id.Valid() {
		return cloudport.PublishSpec{}, false
	}
	return cloudport.PublishSpec{
		MachineID:        id.MachineID,
		MachineName:      machineName(id, settings, HostName(), runtime.GOOS),
		Platform:         runtime.GOOS,
		Version:          l.opts.Version,
		APILevel:         l.opts.APILevel,
		ReadContentV1:    true,
		SessionCarrierV1: settings.TerminalDirect,
		Router:           Router{Handler: l.opts.Handler, Authorize: l.opts.Authorize, AppOrigin: settings.AppOrigin},
		Sessions:         l.opts.Sessions,
		PromptChanges:    l.opts.PromptChanges,
		Fresh:            l.opts.SessionsFresh,
		Look:             l.opts.SessionLook,
		Log:              l.opts.Log,
		Now:              l.opts.Now,
	}, true
}

type linkPublishHost struct{ link *Link }

func (h linkPublishHost) PublishSnapshot(ctx context.Context, frame cloudport.SnapshotFrame) error {
	h.link.mu.Lock()
	relay := h.link.relay
	h.link.mu.Unlock()
	if relay == nil {
		return errors.New("cloud relay unavailable")
	}
	return relay.Publish(ctx, Outbound{Channel: frame.Channel, Class: frame.Class, Payload: frame.Payload})
}

func (h linkPublishHost) ConnectionState() (enabled, connected bool) {
	h.link.mu.Lock()
	enabled = h.link.settings.Enabled && h.link.identity.Valid()
	state := h.link.state
	transport := h.link.transport
	h.link.mu.Unlock()
	if transport != nil {
		connected = transport.State() == adaptercloud.StateConnected
	} else {
		connected = state == adaptercloud.StateConnected
	}
	return enabled, connected
}

func (h linkPublishHost) WatchesTerminal(id string) bool {
	if t := h.link.currentTerminalIngress(); t != nil {
		return t.WatchesTerminal(id)
	}
	return false
}

func (h linkPublishHost) DirectWatching() bool {
	if t := h.link.currentTerminalIngress(); t != nil {
		return t.DirectWatching()
	}
	return false
}

func (h linkPublishHost) OperationAccess() (bool, bool) {
	return h.link.operationAccess()
}
