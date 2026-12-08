package cloud

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// Settings keys for the Cloud line.
const (
	KeyEnabled   = "cloud_enabled"
	KeyRelayURL  = "cloud_relay_url"
	KeyAPIBase   = "cloud_api_base"
	KeyAppOrigin = "cloud_app_origin"
)

// The production endpoints, `CloudBridgeLifecycle.swift:397`.
const (
	DefaultRelayURL  = "wss://relay.clawdline.com/v1/connect"
	DefaultAPIBase   = "https://api.clawdline.com"
	DefaultAppOrigin = "https://app.clawdline.com"
)

// MasterKeyID is the key id this machine seals with, `CloudBridgeLifecycle.swift:396`.
const MasterKeyID = "ms-1"

// InvitationLifetime is how long this machine will keep polling one invitation.
const InvitationLifetime = 10 * time.Minute

// RosterRefresh is how stale a cached viewer roster may become before the next
// lookup or periodic refresh fetches it again.
const RosterRefresh = 60 * time.Second

// Viewer authority scopes enforced locally on the machine.
const (
	ScopeReadOnly = "readonly"
	ScopeOperate  = "operate"
)

func ValidViewerScope(scope string) bool { return scope == ScopeReadOnly || scope == ScopeOperate }

// Browser invitation statuses Cloud reports to the inviting machine.
const (
	InviteStatusWaiting   = "waiting"
	InviteStatusJoined    = "joined"
	InviteStatusConfirmed = "confirmed"
	InviteStatusAdmitted  = "admitted"
	InviteStatusClaimed   = "claimed"
	InviteStatusDenied    = "denied"
	InviteStatusExpired   = "expired"
)

// Typed enrollment, pairing, pinning, and rekey refusals.
var (
	ErrPairingPending        = errors.New("the browser has not answered this invitation yet")
	ErrInvitationGone        = errors.New("that pairing invitation has expired or was already used")
	ErrPairingRefused        = errors.New("the control plane refused this pairing")
	ErrPairingUnknown        = errors.New("the control plane holds no such pairing")
	ErrInviteUnusable        = errors.New("that browser invitation can no longer be used")
	ErrViewerScope           = errors.New("viewer scope must be readonly or operate")
	ErrViewerNotPinned       = errors.New("the viewer has no active local pin")
	ErrIdentityPollExhausted = errors.New("the identity pairing phase did not arrive before the poll bound")
	ErrIdentityGrantMissing  = errors.New("Cloud did not record the content_key_grant this machine attested")
	ErrIdentityNoMaster      = errors.New("this machine holds no account master secret to hand over")
	ErrRekeyOverload         = errors.New("content_key_offer_overloaded")
	ErrPairingUnavailable    = errors.New("this machine is not connected to a Clawdline Cloud account")
)

// CloudRefusal is a typed Cloud error: status and stable code, never the message.
type CloudRefusal struct {
	Status int
	Code   string
}

func (e *CloudRefusal) Error() string { return fmt.Sprintf("cloud refused: %d %s", e.Status, e.Code) }

// RevocationIntent is a durable journal entry recording an in-flight content-key
// rotation triggered by revoking a local viewer pin.
type RevocationIntent struct {
	Viewer        string `json:"viewer"`
	Operation     string `json:"operation"`
	ExpectedEpoch uint64 `json:"expected_epoch"`
	Complete      bool   `json:"complete"`
}

// InvitationStart is what `invitations/start` answers.
type InvitationStart struct {
	InvitationID string `json:"invitation_id"`
	ExpiresAt    string `json:"expires_at"`
	ExpiresIn    int    `json:"expires_in"`
}

// InvitationPoll is what `invitations/poll` answers.
type InvitationPoll struct {
	Status         string `json:"status"`
	AccountID      string `json:"account_id"`
	MachineID      string `json:"machine_id"`
	ViewerDeviceID string `json:"viewer_device_id"`
	EncryptedOffer string `json:"encrypted_offer"`
	OfferSHA256    string `json:"offer_sha256"`
	RecordedAtMS   int64  `json:"recorded_at_ms"`
}

// PairingDelivery is what `complete` answers.
type PairingDelivery struct {
	Status      string `json:"status"`
	Fingerprint string `json:"fingerprint"`
}

// BrowserInviteStart is Cloud's answer to a new browser invitation.
type BrowserInviteStart struct {
	InviteID  string `json:"invite_id"`
	ExpiresAt int64  `json:"expires_at"`
}

// BrowserInvitePoll is what Cloud knows about one browser invitation.
type BrowserInvitePoll struct {
	InviteID        string `json:"invite_id"`
	MachineID       string `json:"machine_id"`
	Status          string `json:"status"`
	BrowserMessage  string `json:"browser_message,omitempty"`
	DeviceID        string `json:"device_id,omitempty"`
	DevicePublicKey string `json:"device_public_key,omitempty"`
	BrowserConfirm  string `json:"browser_confirm,omitempty"`
}

// BrowserInviteAdmit is Cloud's record of the admitted browser.
type BrowserInviteAdmit struct {
	DeviceID string `json:"device_id"`
}

// IdentityPairingResult is what a completed identity pairing run proved.
type IdentityPairingResult struct {
	PairingID         string
	ViewerDeviceID    string
	ViewerFingerprint string
	ViewerSigningKey  string
	ContentKeyEpoch   int64
	IdentityEpoch     int64
}

// PinnedDevice is one browser this machine paired locally.
type PinnedDevice struct {
	Scope          string `json:"scope,omitempty"`
	PairingPending bool   `json:"pairing_pending,omitempty"`
	DeviceID       string `json:"device_id"`
	PublicKey      string `json:"public_key"`
	Fingerprint    string `json:"fingerprint"`
	PairedAt       int64  `json:"paired_at"`
	Name           string `json:"name,omitempty"`
	RevokedAt      int64  `json:"revoked_at,omitempty"`
	Invited        bool   `json:"invited,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"`
}

var pinnedNow = time.Now

// SetPinnedNowForTest overrides the clock used by PinnedDevice.Expired in tests
// and returns a restore function.
func SetPinnedNowForTest(fn func() time.Time) func() {
	saved := pinnedNow
	pinnedNow = fn
	return func() { pinnedNow = saved }
}

func (d PinnedDevice) Expired() bool {
	return d.ExpiresAt != 0 && pinnedNow().Unix() >= d.ExpiresAt
}

func (d PinnedDevice) Active() bool { return d.RevokedAt == 0 && !d.Expired() }

func (d PinnedDevice) EffectiveScope() string {
	if d.Scope == "" {
		return ScopeOperate
	}
	return d.Scope
}

func (d PinnedDevice) Key() (ed25519.PublicKey, bool) {
	raw, err := base64.StdEncoding.DecodeString(d.PublicKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, false
	}
	return ed25519.PublicKey(raw), true
}
