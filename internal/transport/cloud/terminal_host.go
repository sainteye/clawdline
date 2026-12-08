package cloud

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// SetTerminalIngress attaches the external terminal and direct-carrier
// subsystem to this Link.
func (l *Link) SetTerminalIngress(t cloudport.TerminalIngress) {
	l.mu.Lock()
	l.ingress.terminal = t
	l.mu.Unlock()
}

// TerminalHost returns a live cloudport.TerminalHost view backed by this Link,
// remaining current across signing-key rotations.
func (l *Link) TerminalHost() cloudport.TerminalHost { return linkTerminalHost{link: l} }

func linkDirectLocalNetwork(l *Link) bool {
	if l.readSettings != nil {
		if settings, err := l.readSettings(); err == nil {
			return settings.DirectLocalNetwork
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settings.DirectLocalNetwork
}

type linkTerminalHost struct{ link *Link }

func (h linkTerminalHost) MachineID() string {
	h.link.mu.Lock()
	defer h.link.mu.Unlock()
	return h.link.identity.MachineID
}

func (h linkTerminalHost) DirectSettings() cloudport.DirectSettings {
	h.link.mu.Lock()
	s := h.link.settings
	h.link.mu.Unlock()
	return cloudport.DirectSettings{
		TerminalDirect:     s.TerminalDirect,
		DirectLocalNetwork: s.DirectLocalNetwork,
		DirectUDPPort:      s.DirectUDPPort,
		DirectPublicIP:     s.DirectPublicIP,
	}
}

func (h linkTerminalHost) DirectLocalNetworkEnabled() bool {
	return linkDirectLocalNetwork(h.link)
}

func (h linkTerminalHost) HasTransport() bool {
	return h.link.currentGeneration().transport != nil
}

func (h linkTerminalHost) HasRelay() bool {
	return h.link.currentGeneration().relay != nil
}

func (h linkTerminalHost) LockAuthority() func() {
	mu := h.link.currentGeneration().authorityMu
	if mu == nil {
		return nil
	}
	mu.Lock()
	return mu.Unlock
}

func (h linkTerminalHost) TerminalAuthority(viewer string, withKey bool) (cloudport.TerminalVerdict, string) {
	v, why := h.link.accessPolicy().terminalAuthority(viewer, withKey)
	return cloudport.TerminalVerdict(v), why
}

func (h linkTerminalHost) TerminalViewerAccess(viewer string) error {
	return h.link.TerminalViewerAccess(viewer)
}

func (h linkTerminalHost) PinnedViewerName(viewer string) (string, bool) {
	return h.link.accessPolicy().pinnedTerminalViewer(viewer)
}

func (h linkTerminalHost) ViewerScope(viewer string) (string, bool, error) {
	if h.link.pinned == nil {
		return "", false, nil
	}
	scope, err := h.link.pinned.ViewerScope(viewer)
	return scope, true, err
}

func (h linkTerminalHost) CarrierPairingRequired(viewer string) bool {
	epoch := h.link.currentGeneration().contentEpoch
	if epoch == nil {
		return false
	}
	if refused, err := h.link.pinned.Refused(viewer); err != nil || refused {
		return false
	}
	if _, pinned, err := h.link.pinned.PublicKeyFor(viewer); err != nil || pinned {
		return false
	}
	if _, ok := h.link.accessPolicy().publicKeyFor(viewer); !ok {
		return false
	}
	return true
}

func (h linkTerminalHost) DirectContentAdmitted(viewer string) error {
	if h.link.currentGeneration().contentEpoch == nil {
		return nil
	}
	if refused, err := h.link.pinned.Refused(viewer); err != nil || refused {
		return domaincloud.ErrRekey
	}
	if _, ok := h.link.accessPolicy().publicKeyFor(viewer); !ok {
		return domaincloud.ErrRekey
	}
	return nil
}

func (h linkTerminalHost) Publish(ctx context.Context, out cloudport.TerminalOutbound) error {
	_, err := h.PublishTracked(ctx, out)
	return err
}

func (h linkTerminalHost) PublishTracked(ctx context.Context, out cloudport.TerminalOutbound) (uint64, error) {
	relay := h.link.currentGeneration().relay
	if relay == nil {
		return 0, cloudport.ErrRelayNotReady
	}
	return relay.PublishTracked(ctx, Outbound{
		Channel:  out.Channel,
		Class:    out.Class,
		Payload:  out.Payload,
		Key:      out.Key,
		KeyID:    out.KeyID,
		Headroom: out.Headroom,
		Reply:    Reply{Name: out.Reply.Name, Status: out.Reply.Status, Code: out.Reply.Code},
	})
}

func (h linkTerminalHost) SealSigner() (domaincloud.DeviceKey, bool) {
	relay := h.link.currentGeneration().relay
	if relay == nil {
		return domaincloud.DeviceKey{}, false
	}
	return relay.Signer, true
}

func (h linkTerminalHost) SealCarrierMaterial() (domaincloud.DeviceKey, domaincloud.ContentKey, string, bool) {
	relay := h.link.currentGeneration().relay
	if relay == nil {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, "", false
	}
	return relay.Signer, relay.Secret, relay.keyID(), true
}

func (h linkTerminalHost) UseContentKey(fn func(domaincloud.ContentKeyState) error) (bool, error) {
	epoch := h.link.currentGeneration().contentEpoch
	if epoch == nil {
		return false, nil
	}
	return true, epoch.Use(fn)
}

func (h linkTerminalHost) TerminalConnection(ctx context.Context, action, viewer, connection string, expires time.Time) error {
	tr := h.link.currentGeneration().transport
	if tr == nil {
		return cloudport.ErrRelayNotReady
	}
	return tr.TerminalConnection(ctx, action, viewer, connection, expires)
}

func (h linkTerminalHost) AcceptDirect(viewer string, raw []byte) bool {
	tr := h.link.currentGeneration().transport
	if tr == nil {
		return false
	}
	return tr.AcceptDirect(viewer, raw)
}

func (h linkTerminalHost) TerminalService() (*terminals.Service, error) {
	if h.link.opts.TerminalService == nil {
		return nil, nil
	}
	return h.link.opts.TerminalService()
}

func (h linkTerminalHost) TerminalProject(ctx context.Context, id string) (string, bool) {
	if h.link.opts.TerminalProject == nil {
		return "", false
	}
	return h.link.opts.TerminalProject(ctx, id)
}

func (h linkTerminalHost) Now() time.Time {
	if h.link.opts.Now != nil {
		return h.link.opts.Now()
	}
	return time.Now()
}
func (h linkTerminalHost) Logf(format string, args ...any) {
	h.link.logf(format, args...)
}
