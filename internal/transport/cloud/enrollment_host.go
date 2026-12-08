package cloud

import (
	"context"
	"crypto/rand"
	"errors"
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
	if l.contentEpoch != nil {
		state, err := l.contentEpoch.Current()
		return key, state.Key, err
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
	if l.keys == nil || !l.identity.Valid() {
		return EnrollmentInfo{}, false
	}
	info := EnrollmentInfo{
		Identity: cloudport.Identity{
			AccountID: l.identity.AccountID, MachineID: l.identity.MachineID,
			MachineCredential: l.identity.MachineCredential, Name: l.identity.Name,
			RelayURL: l.settings.RelayURL, APIBase: l.settings.APIBase,
		},
		AppOrigin: l.settings.AppOrigin,
		KeysDir:   l.keys.Dir(),
		Pinned:    l.pinned,
		OnRevoke: func(viewer string) error {
			if t := l.currentTerminalIngress(); t != nil {
				return t.RevokeViewer(viewer)
			}
			return nil
		},
		OnScopeChange: l.viewerScopeChanged,
	}
	if l.opts.ContentKeyRuntime {
		info.ContentState = func() (domaincloud.ContentKeyState, error) {
			l.mu.Lock()
			epoch := l.contentEpoch
			l.mu.Unlock()
			if epoch == nil {
				return domaincloud.ContentKeyState{}, domaincloud.ErrPairingUnavailable
			}
			return epoch.Current()
		}
	}
	return info, true
}

type linkRekeyHost struct{ link *Link }

func (h linkRekeyHost) Identity() cloudport.Identity {
	id, s := h.link.identity, h.link.settings
	return cloudport.Identity{
		AccountID: id.AccountID, MachineID: id.MachineID,
		MachineCredential: id.MachineCredential, Name: id.Name,
		RelayURL: s.RelayURL, APIBase: s.APIBase,
	}
}
func (h linkRekeyHost) Keys() cloudport.KeyStore { return h.link.keys }
func (h linkRekeyHost) Pinned() cloudport.PinnedStore {
	if h.link.pinned == nil {
		return nil
	}
	return h.link.pinned
}
func (h linkRekeyHost) ContentEpoch() *domaincloud.KeyEpoch {
	h.link.mu.Lock()
	epoch := h.link.contentEpoch
	h.link.mu.Unlock()
	return epoch
}
func (h linkRekeyHost) Now() time.Time { return h.link.opts.Now() }

func (h linkRekeyHost) RetireContent(old, next domaincloud.ContentKeyState) error {
	if err := h.link.relay.Spool.RetireForCutover(old, next); err != nil {
		return err
	}
	if t := h.link.currentTerminalIngress(); t != nil {
		return t.RetireDirectPeers()
	}
	return nil
}

func (h linkRekeyHost) RevokeTerminalViewer(viewer string) error {
	if t := h.link.currentTerminalIngress(); t != nil {
		return t.RevokeViewer(viewer)
	}
	return nil
}
func (h linkRekeyHost) CloseDirectPeerOf(viewer, reason string) {
	if t := h.link.currentTerminalIngress(); t != nil {
		t.CloseDirectPeerOf(viewer, reason)
	}
}
func (h linkRekeyHost) RestateContentKey() {
	if pub := h.link.currentPublishIngress(); pub != nil {
		pub.RestateContentKey()
	}
}

func (h linkRekeyHost) RefreshRosterDevices(ctx context.Context) ([]cloudport.RosterDevice, error) {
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
	if h.link.transport == nil {
		return errors.New("raw rekey sender unavailable")
	}
	return h.link.transport.PublishRekeyAnswer(answer)
}

func (h linkRekeyHost) RekeyPending() int {
	if h.link.transport == nil {
		return 0
	}
	return h.link.transport.RekeyPending()
}
