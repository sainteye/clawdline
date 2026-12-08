package enrollment

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	InvitePhaseWaiting   = "waiting"
	InvitePhaseExchange  = "exchanging"
	InvitePhaseConfirm   = "confirm_code"
	InvitePhaseAdmitting = "admitting"
	InvitePhaseAdmitted  = "admitted"
	InvitePhaseDenied    = "denied"
	InvitePhaseCancelled = "cancelled"
	InvitePhaseFailed    = "failed"

	BrowserInvitesLiveLimit   = 3
	BrowserInviteHistoryLimit = 8
	BrowserInvitePollInterval = 2 * time.Second
	BrowserInviteNameLimit    = 64

	browserInviteGrace = time.Minute
)

var (
	ErrInviteNoRoom     = errors.New("this machine already has the most live browser invitations it keeps")
	ErrInviteExpiry     = errors.New("an invitation's expiry is 8h, 7d or never")
	ErrInviteUnknown    = errors.New("no browser invitation with that id")
	ErrInviteNotWaiting = errors.New("that browser invitation is not waiting for a decision")
)

type BrowserInviteView struct {
	InviteID        string `json:"invite_id"`
	Phase           string `json:"phase"`
	Expiry          string `json:"expiry"`
	Code            string `json:"code,omitempty"`
	CodeExpiresAt   int64  `json:"code_expires_at,omitempty"`
	ComparisonCode  string `json:"comparison_code,omitempty"`
	BrowserName     string `json:"browser_name,omitempty"`
	DeviceID        string `json:"device_id,omitempty"`
	AdmissionEndsAt int64  `json:"admission_ends_at,omitempty"`
	Error           string `json:"error,omitempty"`
}

type InvitedBrowser struct {
	DeviceID    string `json:"device_id"`
	Name        string `json:"name,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	PairedAt    int64  `json:"paired_at"`
	ExpiresAt   int64  `json:"expires_at"`
	Active      bool   `json:"active"`
	RevokedAt   int64  `json:"revoked_at,omitempty"`
}

type BrowserInvites struct {
	AccountID    string
	MachineID    string
	Credential   string
	Client       cloudport.BrowserInviteClient
	Keys         PairingKeys
	ContentState func() (domaincloud.ContentKeyState, error)
	Pinned       cloudport.PinnedStore
	Authority    *sync.Mutex
	Random       io.Reader
	Now          func() time.Time
	Log          func(format string, args ...any)
	PollInterval time.Duration
	Revoke       func(deviceID string) (bool, error)

	mu      sync.Mutex
	live    map[string]*browserInvite
	history []BrowserInviteView
	closed  bool
}

type browserInvite struct {
	view      BrowserInviteView
	secret    string
	expires   time.Time
	cancel    context.CancelFunc
	decide    chan bool
	keys      domaincloud.InviteKeys
	deviceID  string
	publicKey string
	name      string
	cancelled bool
}

func (b *BrowserInvites) Start(ctx context.Context, expiry string) (BrowserInviteView, error) {
	if b == nil || b.Client == nil || b.Credential == "" || b.MachineID == "" || b.Pinned == nil {
		return BrowserInviteView{}, domaincloud.ErrPairingUnavailable
	}
	if _, ok := domaincloud.InviteExpirySeconds(expiry); !ok {
		return BrowserInviteView{}, ErrInviteExpiry
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return BrowserInviteView{}, domaincloud.ErrPairingUnavailable
	}
	full := len(b.live) >= BrowserInvitesLiveLimit
	b.mu.Unlock()
	if full {
		return BrowserInviteView{}, ErrInviteNoRoom
	}
	secret, err := domaincloud.NewInviteSecret(b.random())
	if err != nil {
		return BrowserInviteView{}, err
	}
	started, err := b.Client.StartBrowserInvite(ctx, b.Credential, expiry)
	if err != nil {
		return BrowserInviteView{}, err
	}
	if !domaincloud.ValidInviteID(started.InviteID) {
		return BrowserInviteView{}, fmt.Errorf("Cloud answered an invitation id that is not one: %q", started.InviteID)
	}
	expires := time.UnixMilli(started.ExpiresAt)
	if ceiling := b.now().Add(domaincloud.InvitationLifetime); expires.After(ceiling) {
		expires = ceiling
	}
	run, cancel := context.WithDeadline(context.WithoutCancel(ctx), expires.Add(browserInviteGrace))
	inv := &browserInvite{
		view: BrowserInviteView{
			InviteID: started.InviteID, Phase: InvitePhaseWaiting, Expiry: expiry,
			Code: domaincloud.FormatInviteCode(started.InviteID, secret), CodeExpiresAt: expires.Unix(),
		},
		secret: secret, expires: expires, cancel: cancel, decide: make(chan bool, 1),
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		cancel()
		return BrowserInviteView{}, domaincloud.ErrPairingUnavailable
	}
	if b.live == nil {
		b.live = map[string]*browserInvite{}
	}
	if len(b.live) >= BrowserInvitesLiveLimit {
		b.mu.Unlock()
		cancel()
		return BrowserInviteView{}, ErrInviteNoRoom
	}
	b.live[started.InviteID] = inv
	view := inv.view
	b.mu.Unlock()
	go b.run(run, inv)
	b.logf("cloud: browser invitation %s is waiting until %s", started.InviteID, expires.Format(time.RFC3339))
	return view, nil
}

// CancelAll retires this BrowserInvites instance on Cloud reload or shutdown,
// cancelling every active invitation poll and refusing late admissions.
func (b *BrowserInvites) CancelAll() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	cancels := make([]context.CancelFunc, 0, len(b.live))
	for _, inv := range b.live {
		inv.cancelled = true
		if inv.cancel != nil {
			cancels = append(cancels, inv.cancel)
		}
	}
	b.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (b *BrowserInvites) List() []BrowserInviteView {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]BrowserInviteView, 0, len(b.live)+len(b.history))
	for _, inv := range b.live {
		out = append(out, b.viewLocked(inv))
	}
	return append(out, b.history...)
}

func (b *BrowserInvites) InvitedBrowsers() ([]InvitedBrowser, error) {
	if b == nil || b.Pinned == nil {
		return nil, domaincloud.ErrPairingUnavailable
	}
	rows, err := b.Pinned.Devices()
	if err != nil {
		return nil, err
	}
	out := []InvitedBrowser{}
	for _, row := range rows {
		if row.Invited {
			out = append(out, InvitedBrowser{
				DeviceID: row.DeviceID, Name: row.Name, Fingerprint: row.Fingerprint,
				PairedAt: row.PairedAt, ExpiresAt: row.ExpiresAt, Active: row.Active(), RevokedAt: row.RevokedAt,
			})
		}
	}
	return out, nil
}

func (b *BrowserInvites) Counts() (live, kept int) {
	if b == nil {
		return 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.live), len(b.history)
}

func (b *BrowserInvites) Status(id string) (BrowserInviteView, error) {
	if b == nil {
		return BrowserInviteView{}, ErrInviteUnknown
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if inv, ok := b.live[id]; ok {
		return b.viewLocked(inv), nil
	}
	for _, v := range b.history {
		if v.InviteID == id {
			return v, nil
		}
	}
	return BrowserInviteView{}, ErrInviteUnknown
}

func (b *BrowserInvites) viewLocked(inv *browserInvite) BrowserInviteView {
	v := inv.view
	if v.Phase == InvitePhaseWaiting && b.now().After(inv.expires) {
		v.Code = ""
	}
	return v
}

func (b *BrowserInvites) Decide(id string, approve bool) (BrowserInviteView, error) {
	if b == nil {
		return BrowserInviteView{}, ErrInviteUnknown
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	inv, ok := b.live[id]
	if !ok {
		return BrowserInviteView{}, ErrInviteUnknown
	}
	if inv.view.Phase != InvitePhaseConfirm {
		return BrowserInviteView{}, ErrInviteNotWaiting
	}
	select {
	case inv.decide <- approve:
	default:
		return BrowserInviteView{}, ErrInviteNotWaiting
	}
	if approve {
		inv.view.Phase = InvitePhaseAdmitting
	}
	return inv.view, nil
}

func (b *BrowserInvites) Cancel(ctx context.Context, id string) (BrowserInviteView, error) {
	if b == nil {
		return BrowserInviteView{}, ErrInviteUnknown
	}
	b.mu.Lock()
	inv, ok := b.live[id]
	if !ok || inv.view.Phase == InvitePhaseAdmitting {
		b.mu.Unlock()
		if ok {
			return BrowserInviteView{}, ErrInviteNotWaiting
		}
		return BrowserInviteView{}, ErrInviteUnknown
	}
	inv.cancelled = true
	inv.cancel()
	b.mu.Unlock()
	if err := b.Client.DenyBrowserInvite(ctx, b.Credential, id); err != nil && !errors.Is(err, domaincloud.ErrInviteUnusable) {
		b.logf("cloud: browser invitation %s was cancelled here but Cloud was not told: %v", id, err)
	}
	return b.finish(inv, InvitePhaseCancelled, ""), nil
}

func (b *BrowserInvites) RevokeInvited(deviceID string) (bool, error) {
	if b == nil || b.Pinned == nil || b.Revoke == nil {
		return false, domaincloud.ErrPairingUnavailable
	}
	rows, err := b.Pinned.Devices()
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.DeviceID == deviceID && row.Invited {
			return b.Revoke(deviceID)
		}
	}
	return false, ErrInviteUnknown
}

func (b *BrowserInvites) run(ctx context.Context, inv *browserInvite) {
	defer inv.cancel()
	id := inv.view.InviteID
	poll, err := b.waitFor(ctx, id, domaincloud.InviteStatusJoined)
	if err != nil {
		b.end(inv, err)
		return
	}
	b.setPhase(inv, InvitePhaseExchange)
	browserMessage, err := base64.StdEncoding.DecodeString(poll.BrowserMessage)
	if err != nil {
		b.end(inv, fmt.Errorf("the browser's CPace message is not base64"))
		return
	}
	prs, ci, sid := domaincloud.InviteCPaceInputs(id, inv.secret)
	party, err := domaincloud.NewCPaceParty(b.random(), prs, ci, sid, domaincloud.InviteMachineAD, false)
	if err != nil {
		b.end(inv, err)
		return
	}
	isk, err := party.Finish(browserMessage, domaincloud.InviteBrowserAD)
	if err != nil {
		_ = b.Client.DenyBrowserInvite(context.WithoutCancel(ctx), b.Credential, id)
		b.end(inv, err)
		return
	}
	keys, err := domaincloud.DeriveInviteKeys(isk, id)
	if err != nil {
		b.end(inv, err)
		return
	}
	if err := b.Client.AnswerBrowserInvite(ctx, b.Credential, id, base64.StdEncoding.EncodeToString(party.Message())); err != nil {
		b.end(inv, err)
		return
	}
	poll, err = b.waitFor(ctx, id, domaincloud.InviteStatusConfirmed)
	if err != nil {
		b.end(inv, err)
		return
	}
	confirm, err := domaincloud.OpenInviteConfirm(keys, poll.BrowserConfirm, id, b.MachineID, poll.DeviceID, poll.DevicePublicKey)
	if err != nil {
		_ = b.Client.DenyBrowserInvite(context.WithoutCancel(ctx), b.Credential, id)
		b.end(inv, err)
		return
	}
	b.mu.Lock()
	inv.keys, inv.deviceID, inv.publicKey, inv.name = keys, confirm.DeviceID, confirm.PublicKey, inviteBrowserName(confirm.Name)
	inv.view.Phase, inv.view.Code, inv.view.ComparisonCode = InvitePhaseConfirm, "", keys.Code
	inv.view.BrowserName, inv.view.DeviceID = inv.name, confirm.DeviceID
	b.mu.Unlock()

	var approve bool
	select {
	case approve = <-inv.decide:
	case <-ctx.Done():
		_ = b.Client.DenyBrowserInvite(context.WithoutCancel(ctx), b.Credential, id)
		b.end(inv, ctx.Err())
		return
	}
	if !approve {
		if err := b.Client.DenyBrowserInvite(context.WithoutCancel(ctx), b.Credential, id); err != nil && !errors.Is(err, domaincloud.ErrInviteUnusable) {
			b.logf("cloud: browser invitation %s was denied here but Cloud was not told: %v", id, err)
		}
		b.finish(inv, InvitePhaseDenied, "")
		return
	}
	ends, err := b.admit(context.WithoutCancel(ctx), inv)
	if err != nil {
		b.finish(inv, InvitePhaseFailed, inviteErrorCode(err))
		b.logf("cloud: browser invitation %s could not admit its browser: %v", id, err)
		return
	}
	b.mu.Lock()
	inv.view.AdmissionEndsAt = ends
	b.mu.Unlock()
	b.finish(inv, InvitePhaseAdmitted, "")
	b.logf("cloud: browser invitation %s admitted %s", id, inv.deviceID)
}

func (b *BrowserInvites) admit(ctx context.Context, inv *browserInvite) (int64, error) {
	if b.Authority != nil {
		b.Authority.Lock()
		defer b.Authority.Unlock()
	}
	b.mu.Lock()
	retired := b.closed || inv.cancelled
	b.mu.Unlock()
	if retired || ctx.Err() != nil {
		return 0, domaincloud.ErrInviteUnusable
	}
	seconds, _ := domaincloud.InviteExpirySeconds(inv.view.Expiry)
	now := b.now()
	var ends int64
	if seconds > 0 {
		ends = now.Unix() + seconds
	}
	key, secret, err := b.Keys()
	if err != nil {
		return 0, err
	}
	if !key.Valid() || !secret.Valid() {
		return 0, domaincloud.ErrPairingUnavailable
	}
	keyID, master := domaincloud.MasterKeyID, secret.Bytes()
	if b.ContentState != nil {
		state, err := b.ContentState()
		if err != nil {
			return 0, err
		}
		keyID, master = state.KeyID, state.Key.Bytes()
	}
	if err := b.Pinned.Pin(b.AccountID, domaincloud.PinnedDevice{
		Scope: domaincloud.ScopeOperate, DeviceID: inv.deviceID, PublicKey: inv.publicKey,
		Fingerprint: domaincloud.Fingerprint(mustKey(inv.publicKey)), PairedAt: now.Unix(),
		Name: inv.name, Invited: true, ExpiresAt: ends,
	}); err != nil {
		return 0, fmt.Errorf("the browser was not pinned, so nothing was handed over: %w", err)
	}
	nonce := make([]byte, domaincloud.NonceBytes)
	if _, err := io.ReadFull(b.random(), nonce); err != nil {
		return 0, b.unpin(inv, err)
	}
	sealed, err := domaincloud.SealInviteHandover(inv.keys, domaincloud.InviteHandover{
		InviteID: inv.view.InviteID, AccountID: b.AccountID, MachineID: b.MachineID,
		MachineSigningKey: base64.StdEncoding.EncodeToString(key.PublicKey()), MachineFingerprint: key.Fingerprint(),
		KeyID: keyID, MasterSecret: base64.StdEncoding.EncodeToString(master),
		DeviceID: inv.deviceID, Scope: domaincloud.ScopeOperate, ExpiresAt: ends,
	}, nonce)
	if err != nil {
		return 0, b.unpin(inv, err)
	}
	if _, err := b.Client.AdmitBrowserInvite(ctx, b.Credential, inv.view.InviteID, inv.deviceID, sealed, ends); err != nil {
		return 0, b.unpin(inv, err)
	}
	return ends, nil
}

func (b *BrowserInvites) unpin(inv *browserInvite, cause error) error {
	if _, err := b.Pinned.Revoke(inv.deviceID, b.now()); err != nil {
		return fmt.Errorf("%v; and the pin could not be taken back: %w", cause, err)
	}
	return cause
}

func mustKey(public string) []byte {
	raw, _ := base64.StdEncoding.DecodeString(public)
	return raw
}

func (b *BrowserInvites) waitFor(ctx context.Context, id, want string) (domaincloud.BrowserInvitePoll, error) {
	interval := b.PollInterval
	if interval <= 0 {
		interval = BrowserInvitePollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		poll, err := b.Client.PollBrowserInvite(ctx, b.Credential, id)
		switch {
		case err != nil && ctx.Err() != nil:
			return poll, ctx.Err()
		case err != nil:
			return poll, err
		case poll.MachineID != "" && poll.MachineID != b.MachineID:
			return poll, fmt.Errorf("Cloud answered invitation %s for machine %s", id, poll.MachineID)
		case poll.Status == want:
			return poll, nil
		case poll.Status == domaincloud.InviteStatusExpired, poll.Status == domaincloud.InviteStatusDenied:
			return poll, domaincloud.ErrInviteUnusable
		}
		select {
		case <-ctx.Done():
			return poll, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (b *BrowserInvites) setPhase(inv *browserInvite, phase string) {
	b.mu.Lock()
	inv.view.Phase = phase
	if phase != InvitePhaseWaiting {
		inv.view.Code = ""
	}
	b.mu.Unlock()
}

func (b *BrowserInvites) end(inv *browserInvite, err error) {
	b.mu.Lock()
	_, live := b.live[inv.view.InviteID]
	cancelled := inv.cancelled
	b.mu.Unlock()
	if !live || cancelled {
		return
	}
	b.finish(inv, InvitePhaseFailed, inviteErrorCode(err))
}

func (b *BrowserInvites) finish(inv *browserInvite, phase, code string) BrowserInviteView {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, live := b.live[inv.view.InviteID]; !live {
		return inv.view
	}
	delete(b.live, inv.view.InviteID)
	inv.secret, inv.keys = "", domaincloud.InviteKeys{}
	inv.view.Phase, inv.view.Error, inv.view.Code, inv.view.ComparisonCode = phase, code, "", ""
	b.history = append([]BrowserInviteView{inv.view}, b.history...)
	if len(b.history) > BrowserInviteHistoryLimit {
		b.history = b.history[:BrowserInviteHistoryLimit]
	}
	return inv.view
}

func inviteErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case strings.Contains(err.Error(), "device_limit_reached"):
		return "device_limit"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, domaincloud.ErrInviteUnusable):
		return "expired"
	case errors.Is(err, domaincloud.ErrInviteSealed), errors.Is(err, domaincloud.ErrInviteMismatch),
		errors.Is(err, domaincloud.ErrCPaceInvalidPeer):
		return "code_mismatch"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "failed"
}

func inviteBrowserName(name string) string {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > BrowserInviteNameLimit {
		return "Browser"
	}
	var out strings.Builder
	for _, r := range name {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			r = ' '
		}
		out.WriteRune(r)
	}
	if s := strings.TrimSpace(out.String()); s != "" {
		return s
	}
	return "Browser"
}

func (b *BrowserInvites) random() io.Reader {
	if b.Random != nil {
		return b.Random
	}
	return rand.Reader
}
func (b *BrowserInvites) now() time.Time { return clockNow(b.Now) }
func (b *BrowserInvites) logf(format string, args ...any) {
	if b.Log != nil {
		b.Log(format, args...)
	}
}
