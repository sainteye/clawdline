// Package enrollment owns Cloud viewer pairing, identity pairing, browser
// invitations, cutover preflight, and content-key rekey/revocation runtime.
package enrollment

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	PairingIdle    = "idle"
	PairingWaiting = "waiting"
	PairingSealing = "sealing"
	PairingPaired  = "paired"
	PairingFailed  = "failed"

	PairingPollInterval = 2 * time.Second
)

// PairingState is what a person is shown about the pairing in progress.
type PairingState struct {
	Scope              string `json:"scope,omitempty"`
	Phase              string `json:"phase"`
	InvitationID       string `json:"invitation_id,omitempty"`
	Link               string `json:"link,omitempty"`
	ExpiresAt          int64  `json:"expires_at,omitempty"`
	MachineFingerprint string `json:"machine_fingerprint,omitempty"`
	ViewerDeviceID     string `json:"viewer_device_id,omitempty"`
	ViewerFingerprint  string `json:"viewer_fingerprint,omitempty"`
	PairedAt           int64  `json:"paired_at,omitempty"`
	Error              string `json:"error,omitempty"`
	ErrorAt            int64  `json:"error_at,omitempty"`
}

// PairingKeys reads the current signing and content keys on demand.
type PairingKeys func() (domaincloud.DeviceKey, domaincloud.ContentKey, error)

// Pairing drives one browser pairing at a time.
type Pairing struct {
	AccountID       string
	MachineID       string
	Credential      string
	AppOrigin       string
	Client          cloudport.PairingClient
	Keys            PairingKeys
	Pinned          cloudport.PinnedStore
	Now             func() time.Time
	Log             func(format string, args ...any)
	Authority       *sync.Mutex
	Generation      *atomic.Uint64
	ContentState    func() (domaincloud.ContentKeyState, error)
	RevokeContent   func(string) (bool, error)
	OnRevoke        func(string) error
	OnScopeChange   func(string) error
	OnInvitedRevoke func(string) error

	mu         sync.Mutex
	state      PairingState
	invitation domaincloud.PairingInvitation
	cancel     context.CancelFunc
	closed     bool
}

var ErrViewerScopeApplied = errors.New("viewer scope was persisted but terminal lease revalidation failed")

func (p *Pairing) State() PairingState {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.state
	if state.Phase == PairingWaiting && state.ExpiresAt > 0 && p.now().Unix() > state.ExpiresAt {
		state.Phase = PairingFailed
		state.Error = domaincloud.ErrInvitationGone.Error()
	}
	return state
}

type pairingGenerationContext struct{}

func (p *Pairing) withGeneration(ctx context.Context) context.Context {
	if p != nil && p.Generation != nil {
		return context.WithValue(ctx, pairingGenerationContext{}, p.Generation.Load())
	}
	return ctx
}

func (p *Pairing) Begin(ctx context.Context, scopes ...string) (PairingState, error) {
	ctx = p.withGeneration(ctx)
	scope, err := pairingScope(scopes)
	if err != nil {
		return PairingState{}, err
	}
	if p == nil || p.Client == nil || p.Credential == "" || p.MachineID == "" {
		return PairingState{}, domaincloud.ErrPairingUnavailable
	}
	key, _, err := p.Keys()
	if err != nil {
		return PairingState{}, err
	}
	secret, err := domaincloud.NewPairingInvitationSecret(rand.Reader)
	if err != nil {
		return PairingState{}, err
	}
	invitation := domaincloud.PairingInvitation{Secret: secret}
	started, err := p.Client.StartInvitation(ctx, p.Credential, invitation.SecretHash())
	if err != nil {
		p.failed(err)
		return p.State(), err
	}
	invitation.InvitationID = started.InvitationID
	expires := p.now().Add(time.Duration(started.ExpiresIn) * time.Second)
	if parsed, err := time.Parse(time.RFC3339, started.ExpiresAt); err == nil {
		expires = parsed
	}
	if ceiling := p.now().Add(domaincloud.InvitationLifetime); expires.After(ceiling) {
		expires = ceiling
	}
	invitation.ExpiresAt = expires.UnixMilli()
	link, err := invitation.URL(p.appOrigin())
	if err != nil {
		p.failed(err)
		return p.State(), err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return PairingState{}, domaincloud.ErrPairingUnavailable
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.invitation = invitation
	p.state = PairingState{
		Scope: scope, Phase: PairingWaiting, InvitationID: invitation.InvitationID,
		Link: link, ExpiresAt: expires.Unix(), MachineFingerprint: key.Fingerprint(),
	}
	loop, cancel := context.WithDeadline(context.WithoutCancel(ctx), expires)
	p.cancel = cancel
	state := p.state
	p.mu.Unlock()

	go p.wait(loop, invitation, scope)
	p.logf("cloud: pairing invitation %s is waiting until %s", invitation.InvitationID, expires.Format(time.RFC3339))
	return state, nil
}

// Close retires this Pairing instance for a reload or shutdown, cancelling any
// in-flight invitation and refusing late Begin registrations.
func (p *Pairing) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if p.state.Phase == PairingWaiting || p.state.Phase == PairingSealing {
		p.state = PairingState{Phase: PairingIdle}
	}
	p.invitation = domaincloud.PairingInvitation{}
	p.mu.Unlock()
}

func (p *Pairing) Cancel() PairingState {
	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if p.state.Phase == PairingWaiting || p.state.Phase == PairingSealing {
		p.state = PairingState{Phase: PairingIdle}
	}
	p.invitation = domaincloud.PairingInvitation{}
	state := p.state
	p.mu.Unlock()
	return state
}

func (p *Pairing) wait(ctx context.Context, invitation domaincloud.PairingInvitation, scopes ...string) {
	defer func() {
		p.mu.Lock()
		if p.invitation.InvitationID == invitation.InvitationID {
			p.cancel = nil
		}
		p.mu.Unlock()
	}()
	ticker := time.NewTicker(PairingPollInterval)
	defer ticker.Stop()
	for {
		answer, err := p.Client.PollInvitation(ctx, p.Credential, invitation.InvitationID)
		switch {
		case err == nil:
			p.answer(ctx, invitation, answer, scopes...)
			return
		case errors.Is(err, domaincloud.ErrPairingPending):
		case ctx.Err() != nil:
			return
		default:
			p.failed(err)
			return
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				p.failed(domaincloud.ErrInvitationGone)
			}
			return
		case <-ticker.C:
		}
	}
}

func (p *Pairing) answer(ctx context.Context, invitation domaincloud.PairingInvitation, poll domaincloud.InvitationPoll, scopes ...string) {
	if poll.AccountID != p.AccountID || poll.MachineID != p.MachineID {
		p.failed(fmt.Errorf("that invitation was answered for %s/%s, not %s/%s",
			poll.AccountID, poll.MachineID, p.AccountID, p.MachineID))
		return
	}
	p.setPhase(PairingSealing)
	fragment, err := invitation.OpenEncryptedOffer(poll.EncryptedOffer, p.now().UnixMilli())
	if err != nil {
		p.failed(err)
		return
	}
	offer, err := domaincloud.DecodePairingOfferFragment(fragment, p.now().UnixMilli())
	if err != nil {
		p.failed(err)
		return
	}
	if offer.ViewerDeviceID != poll.ViewerDeviceID {
		p.failed(fmt.Errorf("the offer names viewer %s and the control plane named %s",
			offer.ViewerDeviceID, poll.ViewerDeviceID))
		return
	}
	if _, err := p.deliver(ctx, offer, scopes...); err != nil {
		p.failed(err)
	}
}

func (p *Pairing) Complete(ctx context.Context, offerFragment string, scopes ...string) (PairingState, error) {
	ctx = p.withGeneration(ctx)
	if _, err := pairingScope(scopes); err != nil {
		return PairingState{}, err
	}
	if p == nil || p.Client == nil || p.Credential == "" || p.MachineID == "" {
		return PairingState{}, domaincloud.ErrPairingUnavailable
	}
	offer, err := p.CheckOffer(offerFragment)
	if err != nil {
		p.failed(err)
		return p.State(), err
	}
	p.setPhase(PairingSealing)
	state, err := p.deliver(ctx, offer, scopes...)
	if err != nil {
		p.failed(err)
		return p.State(), err
	}
	return state, nil
}

func (p *Pairing) CheckOffer(offerFragment string) (domaincloud.PairingOffer, error) {
	if p == nil {
		return domaincloud.PairingOffer{}, domaincloud.ErrPairingUnavailable
	}
	offer, err := domaincloud.DecodePairingOfferFragment(offerFragment, p.now().UnixMilli())
	if err != nil {
		return domaincloud.PairingOffer{}, err
	}
	if offer.AccountID != p.AccountID {
		return domaincloud.PairingOffer{}, fmt.Errorf("that pairing code belongs to account %s, not %s", offer.AccountID, p.AccountID)
	}
	return offer, nil
}

func (p *Pairing) deliver(ctx context.Context, offer domaincloud.PairingOffer, scopes ...string) (PairingState, error) {
	var generation uint64
	if p.Generation != nil {
		generation = p.Generation.Load()
		if started, ok := ctx.Value(pairingGenerationContext{}).(uint64); ok {
			generation = started
		}
	}
	if p.Authority != nil {
		p.Authority.Lock()
		defer p.Authority.Unlock()
	}
	if p.Generation != nil && generation != p.Generation.Load() {
		return PairingState{}, domaincloud.ErrRekey
	}
	scope, err := pairingScope(scopes)
	if err != nil {
		return PairingState{}, err
	}
	key, secret, err := p.Keys()
	if err != nil {
		return PairingState{}, err
	}
	if !key.Valid() || !secret.Valid() {
		return PairingState{}, domaincloud.ErrPairingUnavailable
	}
	handover := domaincloud.PairingHandover{
		AccountID: p.AccountID, MachineID: p.MachineID,
		MachineSigningKey:  base64.StdEncoding.EncodeToString(key.PublicKey()),
		MachineFingerprint: key.Fingerprint(),
		KeyID:              domaincloud.MasterKeyID,
		MasterSecret:       base64.StdEncoding.EncodeToString(secret.Bytes()),
	}
	if p.ContentState != nil {
		state, err := p.ContentState()
		if err != nil {
			return PairingState{}, err
		}
		handover.KeyID, handover.MasterSecret = state.KeyID, base64.StdEncoding.EncodeToString(state.Key.Bytes())
	}
	ephemeral, err := domaincloud.NewX25519PrivateKey(rand.Reader)
	if err != nil {
		return PairingState{}, err
	}
	nonce := make([]byte, domaincloud.NonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return PairingState{}, err
	}
	wrapper, err := domaincloud.SealPairingHandover(handover, offer, p.MachineID, ephemeral, nonce, p.now().UnixMilli())
	if err != nil {
		return PairingState{}, err
	}
	kept, reserve := scope == "", scope
	if kept {
		if reserve, err = p.Pinned.RepairScope(offer.ViewerDeviceID); err != nil {
			return PairingState{}, err
		}
	}
	if reserve == domaincloud.ScopeReadOnly {
		if err := p.Pinned.ReserveReadOnly(p.AccountID, domaincloud.PinnedDevice{
			DeviceID: offer.ViewerDeviceID, PublicKey: offer.ViewerSigningKey,
			Fingerprint: offer.ViewerFingerprint, Scope: reserve, PairedAt: p.now().Unix(),
		}); err != nil {
			return PairingState{}, err
		}
		if p.OnScopeChange != nil {
			if err := p.OnScopeChange(offer.ViewerDeviceID); err != nil {
				return PairingState{}, err
			}
		}
	}
	delivery, err := p.Client.CompletePairing(ctx, p.Credential, offer.PairingID, wrapper.CanonicalJSON())
	if err != nil {
		return PairingState{}, err
	}
	if delivery.Fingerprint != offer.ViewerFingerprint {
		return PairingState{}, fmt.Errorf("the pairing service recorded fingerprint %s and this code carries %s",
			delivery.Fingerprint, offer.ViewerFingerprint)
	}

	now := p.now()
	pinned := domaincloud.PinnedDevice{
		Scope: scope, DeviceID: offer.ViewerDeviceID, PublicKey: offer.ViewerSigningKey,
		Fingerprint: offer.ViewerFingerprint, PairedAt: now.Unix(),
	}
	if kept {
		scope, err = p.Pinned.PinKeepingScope(p.AccountID, pinned)
	} else {
		err = p.Pinned.Pin(p.AccountID, pinned)
	}
	if err != nil {
		return PairingState{}, fmt.Errorf("the handover reached the browser but this machine could not pin it: %w", err)
	}

	p.mu.Lock()
	p.state.Scope, p.state.Phase = scope, PairingPaired
	p.state.ViewerDeviceID, p.state.ViewerFingerprint = offer.ViewerDeviceID, offer.ViewerFingerprint
	p.state.MachineFingerprint, p.state.PairedAt = handover.MachineFingerprint, now.Unix()
	p.state.Error, p.state.ErrorAt, p.state.Link = "", 0, ""
	state := p.state
	p.mu.Unlock()
	p.logf("cloud: paired viewer %s (%s)", offer.ViewerDeviceID, offer.ViewerFingerprint)
	return state, nil
}

func (p *Pairing) Revoke(deviceID string) (bool, error) {
	if p == nil || p.Pinned == nil {
		return false, domaincloud.ErrPairingUnavailable
	}
	invited := p.Pinned.IsInvited(deviceID)
	changed, err := p.revokeLocal(deviceID)
	if err == nil && invited && p.OnInvitedRevoke != nil {
		if cloudErr := p.OnInvitedRevoke(deviceID); cloudErr != nil {
			return changed, fmt.Errorf("the invited browser was refused here, but Cloud was not told: %w", cloudErr)
		}
	}
	return changed, err
}

func (p *Pairing) revokeLocal(deviceID string) (bool, error) {
	if p.RevokeContent != nil {
		return p.RevokeContent(deviceID)
	}
	changed, err := p.Pinned.Revoke(deviceID, p.now())
	if err == nil && changed {
		p.logf("cloud: viewer %s is no longer allowed on this machine", deviceID)
		if p.OnRevoke != nil {
			if dropErr := p.OnRevoke(deviceID); dropErr != nil {
				return true, fmt.Errorf("the viewer pin was revoked but its terminal grant could not be removed: %w", dropErr)
			}
		}
	}
	return changed, err
}

func (p *Pairing) SetViewerScope(device, scope string) error {
	if p == nil || p.Pinned == nil {
		return domaincloud.ErrPairingUnavailable
	}
	if err := p.Pinned.SetScope(device, scope); err != nil {
		return err
	}
	if p.OnScopeChange != nil {
		if err := p.OnScopeChange(device); err != nil {
			return fmt.Errorf("%w: %v", ErrViewerScopeApplied, err)
		}
	}
	return nil
}

func (p *Pairing) setPhase(phase string) {
	p.mu.Lock()
	p.state.Phase = phase
	p.mu.Unlock()
}

func (p *Pairing) failed(err error) {
	if err == nil {
		return
	}
	p.mu.Lock()
	p.state.Phase, p.state.Error, p.state.ErrorAt, p.state.Link = PairingFailed, err.Error(), p.now().Unix(), ""
	p.mu.Unlock()
	p.logf("cloud: pairing did not complete: %v", err)
}

func (p *Pairing) now() time.Time { return clockNow(p.Now) }
func (p *Pairing) appOrigin() string {
	if p.AppOrigin != "" {
		return p.AppOrigin
	}
	return domaincloud.DefaultAppOrigin
}
func (p *Pairing) logf(format string, args ...any) {
	if p.Log != nil {
		p.Log(format, args...)
	}
}

func clockNow(fn func() time.Time) time.Time {
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func pairingScope(scopes []string) (string, error) {
	if len(scopes) > 1 {
		return "", domaincloud.ErrViewerScope
	}
	if len(scopes) == 0 || scopes[0] == "" {
		return "", nil
	}
	if !domaincloud.ValidViewerScope(scopes[0]) {
		return "", domaincloud.ErrViewerScope
	}
	return scopes[0], nil
}

func trimOrigin(origin string) string {
	if origin == "" {
		origin = domaincloud.DefaultAppOrigin
	}
	return strings.TrimRight(origin, "/")
}
