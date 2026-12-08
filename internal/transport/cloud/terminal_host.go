package cloud

import (
	"context"
	"crypto/ed25519"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// SetTerminalIngress attaches the external terminal and direct-carrier
// subsystem to this Link.
func (l *Link) SetTerminalIngress(t cloudport.TerminalIngress) {
	l.mu.Lock()
	l.terminalIngress = t
	l.mu.Unlock()
}

func (l *Link) currentTerminalIngress() cloudport.TerminalIngress {
	l.mu.Lock()
	t := l.terminalIngress
	l.mu.Unlock()
	return t
}

func (l *Link) authenticatedTerminalKey(viewer string) ed25519.PublicKey {
	if t := l.currentTerminalIngress(); t != nil {
		return t.AuthenticatedKey(viewer)
	}
	return nil
}

func (l *Link) onTerminalDisconnect() {
	if t := l.currentTerminalIngress(); t != nil {
		t.OnDisconnect()
	}
}

func (l *Link) onTerminalConnectionGone(viewer, connection string) {
	if t := l.currentTerminalIngress(); t != nil {
		t.ConnectionGone(viewer, connection)
	}
}

func (l *Link) onTerminalSettled(channel string, seq uint64, kind adaptercloud.SettleKind) {
	if t := l.currentTerminalIngress(); t != nil {
		t.ReceiptSettled(channel, seq, cloudport.SettleKind(kind))
	}
}

func (l *Link) deliverTerminalIngress(in Inbound) {
	if t := l.currentTerminalIngress(); t != nil {
		t.Deliver(cloudport.TerminalInbound{
			Channel:     in.Channel,
			Class:       in.Class,
			Sender:      in.Sender,
			Sequence:    in.Sequence,
			VerifiedKey: in.VerifiedKey,
			Plaintext:   in.Plaintext,
		})
	}
}

func (l *Link) sendCarrierIngress(viewer, channel string, class domaincloud.Class, payload []byte) error {
	if t := l.currentTerminalIngress(); t != nil {
		return t.SendCarrierEnvelope(viewer, channel, class, payload)
	}
	return cloudport.ErrNoDirectCarrier
}

func (l *Link) mirrorStatusIngress(channel string, sealed []byte) {
	if t := l.currentTerminalIngress(); t != nil {
		t.MirrorStatusRow(channel, sealed)
	}
}

// TerminalHost returns a live cloudport.TerminalHost view backed by this Link,
// remaining current across signing-key rotations.
func (l *Link) TerminalHost() cloudport.TerminalHost { return linkTerminalHost{link: l} }

type linkTerminalHost struct{ link *Link }

func (h linkTerminalHost) MachineID() string {
	h.link.mu.Lock()
	id := h.link.identity.MachineID
	h.link.mu.Unlock()
	return id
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

func (l *Link) directLocalNetwork() bool {
	if l.readSettings == nil {
		l.mu.Lock()
		v := l.settings.DirectLocalNetwork
		l.mu.Unlock()
		return v
	}
	settings, err := l.readSettings()
	return err == nil && settings.DirectLocalNetwork
}

func (h linkTerminalHost) DirectLocalNetworkEnabled() bool {
	return h.link.directLocalNetwork()
}

func (h linkTerminalHost) HasTransport() bool {
	h.link.mu.Lock()
	ok := h.link.transport != nil
	h.link.mu.Unlock()
	return ok
}

func (h linkTerminalHost) HasRelay() bool {
	h.link.mu.Lock()
	ok := h.link.relay != nil
	h.link.mu.Unlock()
	return ok
}

func (h linkTerminalHost) LockAuthority() func() {
	if h.link.authorityMu == nil {
		return nil
	}
	h.link.authorityMu.Lock()
	return h.link.authorityMu.Unlock
}

func (h linkTerminalHost) TerminalAuthority(viewer string, withKey bool) (cloudport.TerminalVerdict, string) {
	v, why := h.link.terminalAuthority(viewer, withKey)
	switch v {
	case TerminalAllowed:
		return cloudport.TerminalAllowed, why
	case TerminalDenied:
		return cloudport.TerminalDenied, why
	default:
		return cloudport.TerminalUnverified, why
	}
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
	h.link.mu.Lock()
	epoch := h.link.contentEpoch
	h.link.mu.Unlock()
	if epoch == nil {
		return false
	}
	refused, pinErr := h.link.pinned.Refused(viewer)
	_, pinned, keyErr := h.link.pinned.PublicKeyFor(viewer)
	_, admitted := h.link.publicKeyFor(viewer)
	return pinErr == nil && keyErr == nil && !refused && !pinned && !admitted
}

func (h linkTerminalHost) DirectContentAdmitted(viewer string) error {
	h.link.mu.Lock()
	epoch := h.link.contentEpoch
	h.link.mu.Unlock()
	if epoch == nil {
		return nil
	}
	if refused, err := h.link.pinned.Refused(viewer); err != nil || refused {
		return domaincloud.ErrRekey
	}
	// A legacy viewer already authenticated with the current content key
	// may use the roster fallback, just as it does on the relay. Local
	// revocations and unreadable pins still take precedence.
	if _, ok := h.link.publicKeyFor(viewer); !ok {
		return domaincloud.ErrRekey
	}
	return nil
}

func (h linkTerminalHost) Publish(ctx context.Context, out cloudport.TerminalOutbound) error {
	h.link.mu.Lock()
	relay := h.link.relay
	h.link.mu.Unlock()
	if relay == nil {
		return cloudport.ErrRelayNotReady
	}
	return relay.Publish(ctx, Outbound{
		Channel:  out.Channel,
		Class:    out.Class,
		Payload:  out.Payload,
		Key:      out.Key,
		KeyID:    out.KeyID,
		Headroom: out.Headroom,
		Reply:    Reply{Name: out.Reply.Name, Status: out.Reply.Status, Code: out.Reply.Code},
	})
}

func (h linkTerminalHost) PublishTracked(ctx context.Context, out cloudport.TerminalOutbound) (uint64, error) {
	h.link.mu.Lock()
	relay := h.link.relay
	h.link.mu.Unlock()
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
	h.link.mu.Lock()
	relay := h.link.relay
	h.link.mu.Unlock()
	if relay == nil {
		return domaincloud.DeviceKey{}, false
	}
	return relay.Signer, true
}

func (h linkTerminalHost) SealCarrierMaterial() (domaincloud.DeviceKey, domaincloud.ContentKey, string, bool) {
	h.link.mu.Lock()
	relay := h.link.relay
	h.link.mu.Unlock()
	if relay == nil {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, "", false
	}
	return relay.Signer, relay.Secret, relay.keyID(), true
}

func (h linkTerminalHost) UseContentKey(fn func(domaincloud.ContentKeyState) error) (bool, error) {
	h.link.mu.Lock()
	epoch := h.link.contentEpoch
	h.link.mu.Unlock()
	if epoch == nil {
		return false, nil
	}
	return true, epoch.Use(fn)
}

func (h linkTerminalHost) TerminalConnection(ctx context.Context, action, viewer, connection string, expires time.Time) error {
	h.link.mu.Lock()
	tr := h.link.transport
	h.link.mu.Unlock()
	if tr == nil {
		return cloudport.ErrRelayNotReady
	}
	return tr.TerminalConnection(ctx, action, viewer, connection, expires)
}

func (h linkTerminalHost) AcceptDirect(viewer string, raw []byte) bool {
	h.link.mu.Lock()
	tr := h.link.transport
	h.link.mu.Unlock()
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
