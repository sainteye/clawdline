package enrollment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	IdentityPairingIdle    = "idle"
	IdentityPairingWaiting = "waiting_viewer"
	IdentityPairingConfirm = "confirm_code"
	IdentityPairingHanding = "handing_over"
	IdentityPairingPaired  = "paired"
	IdentityPairingDenied  = "denied"
	IdentityPairingFailed  = "failed"
	IdentityPairingStopped = "cancelled"

	IdentityPairingLifetimeLimit = 11 * time.Minute
	IdentityPairingBeginTimeout  = 20 * time.Second
)

var (
	ErrIdentityPairingUnknown    = errors.New("no identity pairing with that id is waiting for a decision")
	ErrIdentityPairingNotWaiting = errors.New("the identity pairing is not waiting for a code decision")
)

type IdentityPairingState struct {
	Phase              string `json:"phase"`
	PairingID          string `json:"pairing_id,omitempty"`
	Link               string `json:"link,omitempty"`
	ExpiresAt          int64  `json:"expires_at,omitempty"`
	MachineFingerprint string `json:"machine_fingerprint,omitempty"`
	Code               string `json:"code,omitempty"`
	ViewerFingerprint  string `json:"viewer_fingerprint,omitempty"`
	ViewerDeviceID     string `json:"viewer_device_id,omitempty"`
	ContentKeyEpoch    int64  `json:"content_key_epoch,omitempty"`
	PairedAt           int64  `json:"paired_at,omitempty"`
	Error              string `json:"error,omitempty"`
	ErrorAt            int64  `json:"error_at,omitempty"`
}

// IdentityPairing drives one content-key identity pairing at a time.
type IdentityPairing struct {
	Authority    *sync.Mutex
	Generation   *atomic.Uint64
	ContentState func() (domaincloud.ContentKeyState, error)
	Pinned       cloudport.PinnedStore
	AccountID    string
	AppOrigin    string
	Keys         PairingKeys
	Now          func() time.Time
	Log          func(format string, args ...any)
	Run          cloudport.IdentityPairingRunner

	mu     sync.Mutex
	state  IdentityPairingState
	gen    uint64
	cancel context.CancelFunc
	decide chan bool
}

func (p *IdentityPairing) State() IdentityPairingState {
	if p == nil {
		return IdentityPairingState{Phase: IdentityPairingIdle}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.state
	if state.Phase == "" {
		state.Phase = IdentityPairingIdle
	}
	if (state.Phase == IdentityPairingWaiting || state.Phase == IdentityPairingConfirm) &&
		state.ExpiresAt > 0 && p.now().Unix() > state.ExpiresAt {
		return IdentityPairingState{Phase: IdentityPairingFailed, PairingID: state.PairingID, Error: "expired", ErrorAt: state.ExpiresAt}
	}
	return state
}

func (p *IdentityPairing) Begin(ctx context.Context) (IdentityPairingState, error) {
	if p == nil || p.Run == nil || p.Keys == nil || p.AccountID == "" {
		return IdentityPairingState{}, domaincloud.ErrPairingUnavailable
	}
	var authorityGen uint64
	if p.Generation != nil {
		authorityGen = p.Generation.Load()
	}
	key, _, err := p.Keys()
	if err != nil {
		return IdentityPairingState{}, err
	}
	if !key.Valid() {
		return IdentityPairingState{}, domaincloud.ErrPairingUnavailable
	}

	gen, runCtx, cancel, decide := p.resetRun(ctx, key.Fingerprint())
	shown := make(chan struct{})
	finished := make(chan error, 1)
	req := p.buildRunRequest(key, gen, authorityGen, decide, func(fragment string) {
		p.shown(gen, fragment)
		close(shown)
	})

	go func() {
		defer cancel()
		result, runErr := p.Run(runCtx, req)
		p.finish(gen, result, runErr)
		finished <- runErr
	}()

	wait := time.NewTimer(IdentityPairingBeginTimeout)
	defer wait.Stop()
	select {
	case <-shown:
		return p.State(), nil
	case err := <-finished:
		return p.State(), err
	case <-wait.C:
		cancel()
		return p.State(), context.DeadlineExceeded
	case <-ctx.Done():
		return p.State(), nil
	}
}

func (p *IdentityPairing) resetRun(ctx context.Context, fingerprint string) (uint64, context.Context, context.CancelFunc, chan bool) {
	if p.Authority != nil {
		p.Authority.Lock()
		defer p.Authority.Unlock()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		p.cancel()
	}
	p.gen++
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), IdentityPairingLifetimeLimit)
	decide := make(chan bool, 1)
	p.cancel, p.decide = cancel, decide
	p.state = IdentityPairingState{Phase: IdentityPairingWaiting, MachineFingerprint: fingerprint}
	return p.gen, runCtx, cancel, decide
}

func (p *IdentityPairing) buildRunRequest(key domaincloud.DeviceKey, gen, authorityGen uint64,
	decide chan bool, onShow func(string)) cloudport.IdentityPairingRun {
	req := cloudport.IdentityPairingRun{
		AccountID: p.AccountID, MachineKey: key, ContentState: p.ContentState, Now: p.Now,
		Show: onShow,
		Master: func() ([]byte, bool, error) {
			_, secret, err := p.Keys()
			if err != nil || !secret.Valid() {
				return nil, false, err
			}
			return bytes.Clone(secret.Bytes()), true, nil
		},
		Approve: func(ctx context.Context, viewerFingerprint, code string) (bool, error) {
			return p.awaitDecision(ctx, gen, decide, viewerFingerprint, code)
		},
		Authorize: func(ctx context.Context, fn func() error) error {
			return p.authorizeHandover(ctx, gen, authorityGen, fn)
		},
	}
	if p.ContentState != nil {
		req.Reserve = p.reserveOffer
		req.Complete = p.completePin
	}
	return req
}

func (p *IdentityPairing) authorizeHandover(ctx context.Context, gen, authorityGen uint64, fn func() error) error {
	if p.Authority != nil {
		p.Authority.Lock()
		defer p.Authority.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.Generation != nil && p.Generation.Load() != authorityGen {
		return domaincloud.ErrRekey
	}
	p.mu.Lock()
	current := p.gen == gen
	p.mu.Unlock()
	if !current {
		return context.Canceled
	}
	return fn()
}

func (p *IdentityPairing) reserveOffer(offer domaincloud.IdentityOffer) error {
	if p.Pinned == nil {
		return domaincloud.ErrViewerNotPinned
	}
	rows, err := p.Pinned.Devices()
	if err != nil {
		return err
	}
	scope := domaincloud.ScopeReadOnly
	for _, row := range rows {
		if row.DeviceID == offer.ViewerDeviceID {
			scope = row.EffectiveScope()
		}
	}
	if !domaincloud.ValidViewerScope(scope) {
		return domaincloud.ErrViewerScope
	}
	if scope == domaincloud.ScopeReadOnly {
		return p.Pinned.ReserveReadOnly(p.AccountID, domaincloud.PinnedDevice{
			DeviceID: offer.ViewerDeviceID, PublicKey: offer.ViewerSigningKey,
			Fingerprint: offer.ViewerFingerprint, PairedAt: p.now().Unix(),
		})
	}
	return nil
}

func (p *IdentityPairing) completePin(result domaincloud.IdentityPairingResult) error {
	if p.Pinned == nil {
		return domaincloud.ErrViewerNotPinned
	}
	_, err := p.Pinned.PinKeepingScope(p.AccountID, domaincloud.PinnedDevice{
		DeviceID: result.ViewerDeviceID, PublicKey: result.ViewerSigningKey,
		Fingerprint: result.ViewerFingerprint, PairedAt: p.now().Unix(),
	})
	return err
}

func (p *IdentityPairing) Decide(pairingID string, approve bool) (IdentityPairingState, error) {
	if p == nil {
		return IdentityPairingState{}, domaincloud.ErrPairingUnavailable
	}
	p.mu.Lock()
	if p.state.PairingID == "" || p.state.PairingID != pairingID {
		p.mu.Unlock()
		return p.State(), ErrIdentityPairingUnknown
	}
	if p.state.Phase != IdentityPairingConfirm || p.decide == nil {
		p.mu.Unlock()
		return p.State(), ErrIdentityPairingNotWaiting
	}
	decide := p.decide
	p.decide = nil
	if approve {
		p.state.Phase = IdentityPairingHanding
	}
	p.mu.Unlock()
	decide <- approve
	return p.State(), nil
}

func (p *IdentityPairing) Cancel() IdentityPairingState {
	if p == nil {
		return IdentityPairingState{Phase: IdentityPairingIdle}
	}
	if p.Authority != nil {
		p.Authority.Lock()
		defer p.Authority.Unlock()
	}
	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.gen++
	p.decide = nil
	switch p.state.Phase {
	case IdentityPairingWaiting, IdentityPairingConfirm, IdentityPairingHanding:
		p.state = IdentityPairingState{Phase: IdentityPairingStopped, PairingID: p.state.PairingID, ErrorAt: p.now().Unix()}
	}
	p.mu.Unlock()
	return p.State()
}

func (p *IdentityPairing) shown(gen uint64, fragment string) {
	link := trimOrigin(p.AppOrigin) + "/#" + domaincloud.IdentityPairingFragmentName + "=" + fragment
	var pairingID string
	var expires int64
	if raw, err := domaincloud.DecodeCanonicalBase64URL(fragment); err == nil {
		if q, err := domaincloud.DecodeIdentityPairingQR(raw, p.now().UnixMilli()); err == nil {
			pairingID, expires = q.PairingID, q.ExpiresAt/1000
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.gen {
		return
	}
	p.state.PairingID, p.state.Link, p.state.ExpiresAt = pairingID, link, expires
	p.logf("cloud: identity pairing %s is waiting for a viewer", pairingID)
}

func (p *IdentityPairing) awaitDecision(ctx context.Context, gen uint64, decide chan bool, viewerFingerprint, code string) (bool, error) {
	p.mu.Lock()
	if gen != p.gen {
		p.mu.Unlock()
		return false, context.Canceled
	}
	p.state.Phase, p.state.Code, p.state.ViewerFingerprint = IdentityPairingConfirm, code, viewerFingerprint
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case approved := <-decide:
		return approved, nil
	}
}

func (p *IdentityPairing) finish(gen uint64, result domaincloud.IdentityPairingResult, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.gen {
		return
	}
	p.cancel, p.decide = nil, nil
	now := p.now().Unix()
	switch {
	case err == nil:
		p.state = IdentityPairingState{
			Phase: IdentityPairingPaired, PairingID: result.PairingID,
			MachineFingerprint: p.state.MachineFingerprint, ViewerDeviceID: result.ViewerDeviceID,
			ViewerFingerprint: result.ViewerFingerprint, ContentKeyEpoch: result.ContentKeyEpoch, PairedAt: now,
		}
		p.logf("cloud: identity pairing %s handed content-key epoch %d to viewer %s",
			result.PairingID, result.ContentKeyEpoch, result.ViewerDeviceID)
	case errors.Is(err, domaincloud.ErrPairingNotApproved):
		p.state = IdentityPairingState{Phase: IdentityPairingDenied, PairingID: p.state.PairingID, ErrorAt: now}
		p.logf("cloud: identity pairing %s was not approved on this machine", p.state.PairingID)
	default:
		code := identityErrorCode(err)
		p.state = IdentityPairingState{
			Phase: IdentityPairingFailed, PairingID: p.state.PairingID,
			MachineFingerprint: p.state.MachineFingerprint, Error: code, ErrorAt: now,
		}
		p.logf("cloud: identity pairing %s did not complete: %s", p.state.PairingID, code)
	}
}

func identityErrorCode(err error) string {
	var refusal *domaincloud.CloudRefusal
	switch {
	case errors.As(err, &refusal):
		if refusal.Code == "" {
			return fmt.Sprintf("cloud_http_%d", refusal.Status)
		}
		return "cloud_" + refusal.Code
	case errors.Is(err, domaincloud.ErrIdentityPollExhausted), errors.Is(err, context.DeadlineExceeded):
		return "expired"
	case errors.Is(err, domaincloud.ErrIdentityGrantMissing):
		return "grant_not_recorded"
	case errors.Is(err, domaincloud.ErrIdentityNoMaster):
		return "no_master_secret"
	case errors.Is(err, domaincloud.ErrIdentityTranscript), errors.Is(err, domaincloud.ErrIdentityPhaseDigest):
		return "transcript_mismatch"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "unavailable"
	}
}

func (p *IdentityPairing) now() time.Time { return clockNow(p.Now) }
func (p *IdentityPairing) logf(format string, args ...any) {
	if p.Log != nil {
		p.Log(format, args...)
	}
}
