package cloudport

import (
	"context"
	"crypto/ed25519"
	"io"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
)

// KeyStore persists this machine's device key, master secret, content-key
// epochs, and revocation journal without exposing filesystem adapters.
type KeyStore interface {
	KeySource
	domaincloud.KeyStore
	RecoverContentKey() (domaincloud.ContentKeyState, error)
	LoadOrCreateContentKey(source io.Reader) (domaincloud.ContentKeyState, error)
	RotateContentKey(operationID string, expectedEpoch uint64, source io.Reader) (domaincloud.ContentKeyState, error)
	PendingRevocation() (domaincloud.RevocationIntent, bool, error)
	BeginRevocation(viewer string, epoch uint64) (domaincloud.RevocationIntent, error)
	CompleteRevocation(r domaincloud.RevocationIntent) error
}

// KeyStoreOpener opens a KeyStore under dir, refusing any foreignDirs.
type KeyStoreOpener func(dir string, foreignDirs ...string) (KeyStore, error)

// Settings holds the Cloud connection configuration read from the settings file.
type Settings struct {
	Enabled            bool
	RelayURL           string
	APIBase            string
	AppOrigin          string
	MachineName        string
	TerminalDirect     bool
	DirectLocalNetwork bool
	DirectUDPPort      int
	DirectPublicIP     string
}

// SettingsReader reads the current Cloud settings from disk.
type SettingsReader func() (Settings, error)

// SettingsOpener creates a SettingsReader for dir, refusing foreignDirs.
type SettingsOpener func(dir string, foreignDirs ...string) SettingsReader

// PinnedStore manages locally pinned viewers on this machine.
type PinnedStore interface {
	Devices() ([]domaincloud.PinnedDevice, error)
	Pin(accountID string, device domaincloud.PinnedDevice) error
	PinKeepingScope(accountID string, device domaincloud.PinnedDevice) (string, error)
	ReserveReadOnly(accountID string, device domaincloud.PinnedDevice) error
	RepairScope(deviceID string) (string, error)
	IsInvited(deviceID string) bool
	Revoke(deviceID string, at time.Time) (bool, error)
	SetScope(deviceID, scope string) error
	ActiveRekeyPin(accountID, deviceID string) (ed25519.PublicKey, error)
}

// PairingClient talks to the Cloud control plane for invitation handovers.
type PairingClient interface {
	StartInvitation(ctx context.Context, credential string, secretHash []byte) (domaincloud.InvitationStart, error)
	PollInvitation(ctx context.Context, credential, invitationID string) (domaincloud.InvitationPoll, error)
	CompletePairing(ctx context.Context, credential, pairingID string, wrapper []byte) (domaincloud.PairingDelivery, error)
	RevokeInvitedBrowser(ctx context.Context, credential, deviceID string) error
}

// BrowserInviteClient talks to Cloud for account-free browser invitations.
type BrowserInviteClient interface {
	StartBrowserInvite(ctx context.Context, credential, expiry string) (domaincloud.BrowserInviteStart, error)
	PollBrowserInvite(ctx context.Context, credential, inviteID string) (domaincloud.BrowserInvitePoll, error)
	AnswerBrowserInvite(ctx context.Context, credential, inviteID, machineMessage string) error
	AdmitBrowserInvite(ctx context.Context, credential, inviteID, deviceID, handover string, expiresAt int64) (domaincloud.BrowserInviteAdmit, error)
	DenyBrowserInvite(ctx context.Context, credential, inviteID string) error
	RevokeInvitedBrowser(ctx context.Context, credential, deviceID string) error
}

// IdentityPairingRun carries the callbacks for one identity-pairing execution.
type IdentityPairingRun struct {
	AccountID    string
	MachineKey   domaincloud.DeviceKey
	Master       func() ([]byte, bool, error)
	ContentState func() (domaincloud.ContentKeyState, error)
	Now          func() time.Time
	Show         func(fragment string)
	Approve      func(ctx context.Context, viewerFingerprint, code string) (bool, error)
	Authorize    func(ctx context.Context, fn func() error) error
	Reserve      func(offer domaincloud.IdentityOffer) error
	Complete     func(result domaincloud.IdentityPairingResult) error
}

// IdentityPairingRunner executes one identity-pairing protocol exchange.
type IdentityPairingRunner func(ctx context.Context, req IdentityPairingRun) (domaincloud.IdentityPairingResult, error)

// PreflightProbe reads local settings, keys, and identity without network I/O.
type PreflightProbe struct {
	ReadSettings     func() (Settings, error)
	OpenKeys         func() (ks KeyStore, foreignDir bool, err error)
	LoadIdentity     func(keysDir string) (id Identity, found bool, err error)
	CheckEnvironment func(id Identity, settings Settings) error
}

// RosterDevice is the minimal viewer roster row needed for rekey authorization.
type RosterDevice struct {
	ID        string
	Revoked   bool
	PublicKey []byte
	Caps      []string
}

// RekeyHost bridges content-key rotation and raw rekey answers to the active Link.
type RekeyHost interface {
	Identity() Identity
	Keys() KeyStore
	Pinned() PinnedStore
	ContentEpoch() *domaincloud.KeyEpoch
	Now() time.Time
	RetireContent(old, next domaincloud.ContentKeyState) error
	RevokeTerminalViewer(viewer string) error
	CloseDirectPeerOf(viewer, reason string)
	RestateContentKey()
	RefreshRosterDevices(ctx context.Context) ([]RosterDevice, error)
	SendRekeyAnswer(answer []byte) error
	RekeyPending() int
}
