package cloud

import (
	"context"
	"crypto/rand"
	"errors"
	"runtime"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// PairingKeys reads this link's current signing and content keys on demand.
func (l *Link) PairingKeys() (domaincloud.DeviceKey, domaincloud.ContentKey, error) {
	if l.keys == nil {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, domaincloud.ErrPairingUnavailable
	}
	key, err := domaincloud.LoadOrCreateDeviceKey(l.keys, rand.Reader)
	if err != nil {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, err
	}
	if epoch := l.currentGeneration().contentEpoch; epoch != nil {
		state, err := epoch.Current()
		return key, state.Key, err
	}
	if l.opts.ContentKeyRuntime {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, domaincloud.ErrPairingUnavailable
	}
	secret, err := domaincloud.LoadOrCreateMasterSecret(l.keys, rand.Reader)
	if err != nil {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, err
	}
	return key, secret, nil
}

// RekeyHost returns a cloudport.RekeyHost view backed by this Link.
func (l *Link) RekeyHost() cloudport.RekeyHost { return linkRekeyHost{link: l} }

// EnrollmentInfo exposes the non-adapter enrollment inputs for daemon wiring.
type EnrollmentInfo struct {
	Identity      cloudport.Identity
	AppOrigin     string
	KeysDir       string
	Pinned        cloudport.PinnedStore
	ContentState  func() (domaincloud.ContentKeyState, error)
	OnRevoke      func(string) error
	OnScopeChange func(string) error
}

func (l *Link) EnrollmentInfo() (EnrollmentInfo, bool) {
	if l == nil || l.keys == nil || !l.identity.Valid() {
		return EnrollmentInfo{}, false
	}
	l.mu.Lock()
	openErr := l.lifecycle.openErr
	epoch := l.gen.contentEpoch
	l.mu.Unlock()
	if openErr != nil || (l.opts.ContentKeyRuntime && epoch == nil) {
		return EnrollmentInfo{}, false
	}
	info := EnrollmentInfo{
		Identity:  linkPortIdentity(l.identity, l.settings),
		AppOrigin: l.settings.AppOrigin,
		KeysDir:   l.keys.Dir(),
		Pinned:    l.pinned,
		OnRevoke: func(viewer string) error {
			if t := l.ingress.terminalOf(&l.mu); t != nil {
				return t.RevokeViewer(viewer)
			}
			return nil
		},
		OnScopeChange: func(_ string) error {
			if l.opts.TerminalService != nil {
				svc, err := l.opts.TerminalService()
				if err != nil {
					return err
				}
				if svc != nil {
					svc.Revalidate()
				}
			}
			return nil
		},
	}
	if l.opts.ContentKeyRuntime {
		info.ContentState = func() (domaincloud.ContentKeyState, error) {
			epoch := l.currentGeneration().contentEpoch
			if epoch == nil {
				return domaincloud.ContentKeyState{}, domaincloud.ErrPairingUnavailable
			}
			return epoch.Current()
		}
	}
	return info, true
}

func linkPortIdentity(id cloudport.Identity, s cloudport.Settings) cloudport.Identity {
	return cloudport.Identity{
		AccountID: id.AccountID, MachineID: id.MachineID,
		MachineCredential: id.MachineCredential, Name: id.Name,
		RelayURL: s.RelayURL, APIBase: s.APIBase,
	}
}

type linkRekeyHost struct{ link *Link }

func (h linkRekeyHost) Identity() cloudport.Identity {
	return linkPortIdentity(h.link.identity, h.link.settings)
}
func (h linkRekeyHost) Keys() cloudport.KeyStore { return h.link.keys }
func (h linkRekeyHost) Pinned() cloudport.PinnedStore {
	if h.link.pinned == nil {
		return nil
	}
	return h.link.pinned
}
func (l *Link) rekeyGeneration() linkGeneration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lifecycle.recovery != nil {
		return *l.lifecycle.recovery
	}
	return l.gen
}

func (h linkRekeyHost) ContentEpoch() *domaincloud.KeyEpoch {
	return h.link.rekeyGeneration().contentEpoch
}
func (h linkRekeyHost) Now() time.Time { return h.link.opts.Now() }

func (h linkRekeyHost) RetireContent(old, next domaincloud.ContentKeyState) error {
	if relay := h.link.rekeyGeneration().relay; relay != nil && relay.Spool != nil {
		if err := relay.Spool.RetireForCutover(old, next); err != nil {
			return err
		}
	}
	if t := h.link.ingress.terminalOf(&h.link.mu); t != nil {
		return t.RetireDirectPeers()
	}
	return nil
}

func (h linkRekeyHost) RevokeTerminalViewer(viewer string) error {
	if t := h.link.ingress.terminalOf(&h.link.mu); t != nil {
		return t.RevokeViewer(viewer)
	}
	return nil
}

func (h linkRekeyHost) CloseDirectPeerOf(viewer, reason string) {
	if t := h.link.ingress.terminalOf(&h.link.mu); t != nil {
		t.CloseDirectPeerOf(viewer, reason)
	}
}

func (h linkRekeyHost) RestateContentKey() {
	if pub := h.link.ingress.publishOf(&h.link.mu); pub != nil {
		pub.RestateContentKey()
	}
}

func (h linkRekeyHost) RefreshRosterDevices(ctx context.Context) ([]cloudport.RosterDevice, error) {
	if h.link.roster == nil {
		return nil, domaincloud.ErrPairingUnavailable
	}
	if err := h.link.roster.Refresh(ctx); err != nil {
		return nil, err
	}
	rows := h.link.roster.Devices()
	out := make([]cloudport.RosterDevice, len(rows))
	for i, row := range rows {
		pk, _ := h.link.roster.PublicKeyFor(row.ID)
		out[i] = cloudport.RosterDevice{
			ID: row.ID, Revoked: row.RevokedAt != nil && *row.RevokedAt != "",
			PublicKey: pk, Caps: row.Caps,
		}
	}
	return out, nil
}

func (h linkRekeyHost) SendRekeyAnswer(answer []byte) error {
	tr := h.link.currentGeneration().transport
	if tr == nil {
		return errors.New("raw rekey sender unavailable")
	}
	return tr.PublishRekeyAnswer(answer)
}

func (h linkRekeyHost) RekeyPending() int {
	tr := h.link.currentGeneration().transport
	if tr == nil {
		return 0
	}
	return tr.RekeyPending()
}

// SetPeerIngress attaches the peer subsystem for the lifetime of each socket pass.
func (l *Link) SetPeerIngress(p cloudport.PeerIngress) {
	l.mu.Lock()
	l.ingress.peer = p
	l.mu.Unlock()
}

// PeerRuntime returns a live cloudport.PeerRuntime view backed by this Link.
func (l *Link) PeerRuntime() cloudport.PeerRuntime { return linkPeerRuntime{link: l} }

type linkPeerRuntime struct{ link *Link }

func (r linkPeerRuntime) Snapshot() cloudport.PeerSnapshot {
	r.link.mu.Lock()
	gen := r.link.gen
	id, s := r.link.identity, r.link.settings
	keys := r.link.keys
	r.link.mu.Unlock()

	snap := cloudport.PeerSnapshot{
		Generation:    gen.peerGen,
		Identity:      linkPortIdentity(id, s),
		Fingerprint:   gen.fingerprint,
		AllowCommands: r.link.accessPolicy().allowCommands(),
	}
	if keys != nil {
		snap.Keys = keys
	}
	if gen.transport != nil {
		snap.Transport = gen.transport
	}
	return snap
}

func (r linkPeerRuntime) PeerFrameBytesLimit() int {
	if b := r.link.backend(); b != nil {
		return b.PeerFrameBytesLimit()
	}
	return 0
}

// SetPublishIngress attaches the external snapshot publisher to this Link.
func (l *Link) SetPublishIngress(p cloudport.PublishIngress) {
	l.mu.Lock()
	l.ingress.publish = p
	l.mu.Unlock()
}

// PublishHost returns a live cloudport.PublishHost view backed by this Link.
func (l *Link) PublishHost() cloudport.PublishHost { return linkPublishHost{link: l} }

// PublishSpec returns the non-adapter configuration needed to build a Publisher
// for this Link. ok is false when the Link is disabled, unsigned, or failed to
// finish wiring its relay.
func (l *Link) PublishSpec() (cloudport.PublishSpec, bool) {
	l.mu.Lock()
	id, settings := l.identity, l.settings
	wired := l.lifecycle.openErr == nil && l.gen.relay != nil
	readContent := l.gen.service.Bridge.TranscriptAuthority != nil
	l.mu.Unlock()
	if !settings.Enabled || !id.Valid() || !wired {
		return cloudport.PublishSpec{}, false
	}
	return cloudport.PublishSpec{
		MachineID:        id.MachineID,
		MachineName:      machineName(id, settings, HostName(), runtime.GOOS),
		Platform:         runtime.GOOS,
		Version:          l.opts.Version,
		APILevel:         l.opts.APILevel,
		ReadContentV1:    readContent,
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

func startPublishGeneration(ctx context.Context, l *Link, tr cloudport.WireTransport) func() {
	if pub := l.ingress.publishOf(&l.mu); pub != nil {
		pub.ResetGeneration()
	}
	pubCtx, stopPub := context.WithCancel(ctx)
	pubDone := make(chan struct{})
	go func() {
		defer close(pubDone)
		select {
		case <-pubCtx.Done():
			return
		case <-tr.Ready():
		}
		if pub := l.ingress.publishOf(&l.mu); pub != nil {
			_ = pub.Run(pubCtx)
		}
	}()
	return func() { stopPub(); <-pubDone }
}

type linkPublishHost struct{ link *Link }

func (h linkPublishHost) PublishSnapshot(ctx context.Context, frame cloudport.SnapshotFrame) error {
	relay := h.link.currentGeneration().relay
	if relay == nil {
		return errors.New("cloud relay unavailable")
	}
	return relay.Publish(ctx, Outbound{Channel: frame.Channel, Class: frame.Class, Payload: frame.Payload})
}

func (h linkPublishHost) ConnectionState() (enabled, connected bool) {
	h.link.mu.Lock()
	enabled = h.link.settings.Enabled && h.link.identity.Valid()
	state := h.link.lifecycle.state
	transport := h.link.gen.transport
	h.link.mu.Unlock()
	if transport != nil {
		connected = transport.State() == cloudport.StateConnected
	} else {
		connected = state == cloudport.StateConnected
	}
	return enabled, connected
}

func (h linkPublishHost) WatchesTerminal(id string) bool {
	if t := h.link.ingress.terminalOf(&h.link.mu); t != nil {
		return t.WatchesTerminal(id)
	}
	return false
}

func (h linkPublishHost) DirectWatching() bool {
	if t := h.link.ingress.terminalOf(&h.link.mu); t != nil {
		return t.DirectWatching()
	}
	return false
}

func (h linkPublishHost) OperationAccess() (bool, bool) {
	return h.link.accessPolicy().operationAccess()
}
