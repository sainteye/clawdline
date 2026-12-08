package cloudport

import (
	"context"
	"crypto/ed25519"
	"errors"
	"reflect"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

const (
	StateIdle                = "idle"
	StateConnected           = "connected"
	RosterKindInvitedBrowser = "invited_browser"
	AckDelivered             = "delivered"
	RosterRefresh            = domaincloud.RosterRefresh
)

// IsNilInterface reports whether v is nil or holds a typed-nil value whose
// concrete type is a nilable kind (pointer, slice, map, chan, func, interface).
func IsNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	}
	return false
}

// ErrNoIdentity indicates this machine has no enrolled Cloud identity on disk.
var ErrNoIdentity = errors.New("this machine is not signed in to Cloud")

// AssistantViewerGrant is the verified assistant authority granted to a Cloud
// viewer after transport and pin-store verification.
type AssistantViewerGrant struct {
	PrincipalID           string
	ReaderID              string
	AuthorizationRevision string
	Writable              bool
	Invited               bool
}

// RosterEntry is one viewer device reported by the account roster.
type RosterEntry struct {
	ID          string
	Kind        string
	Name        string
	Caps        []string
	PublicKey   string
	Fingerprint string
	RevokedAt   *string
}

// AckFrame is one relay publication acknowledgement delivered to Link.
type AckFrame struct {
	Type   string
	Ch     string
	Seq    uint64
	Fanout int
	Status string
}

// TransportStatus is the connection snapshot read by Link.Status.
type TransportStatus struct {
	LastClose      string
	LastCloseKind  string
	Connects       int
	Reconnects     int
	Published      int
	Acked          int
	PublishErrors  int
	InboundTotal   int
	InboundDropped map[string]int
	ConnectedSince time.Time
	TokenExpiresAt time.Time
}

// SpoolLimits carries optional lower overrides for the outbound relay spool.
type SpoolLimits struct {
	GlobalRowCap     int
	GlobalByteCap    int
	RecipientByteCap int
	ReceiptCap       int
}

// RotatedMachineKey is the control-plane epoch outcome of a signing-key swap.
type RotatedMachineKey struct {
	KeyEpoch      int
	IdentityEpoch int
}

// FailureDescription classifies an error for Link.Status without importing
// adapter error types.
type FailureDescription struct {
	Kind    string
	Message string
}

// LinkPinnedStore extends PinnedStore with the read-time authority checks
// required by Link's access policy and assistant viewer grants.
type LinkPinnedStore interface {
	PinnedStore
	Refused(sender string) (bool, error)
	PublicKeyFor(sender string) (ed25519.PublicKey, bool, error)
	ViewerScope(sender string) (string, error)
	VerifiedProjectAssistantGrant(expectedAccountID, verifiedSender string, verifiedKey ed25519.PublicKey) (AssistantViewerGrant, error)
}

// Roster is this machine's cached view of the account's viewer devices.
type Roster interface {
	Refresh(ctx context.Context) error
	Readable() (bool, error)
	Devices() []RosterEntry
	PublicKeyFor(sender string) (ed25519.PublicKey, bool)
}

// Spool reserves sequences, seals outbound envelopes, and reports capacity.
type Spool interface {
	ReserveRefusal(channel, recipient, logicalID string, bytes int) (uint64, error)
	ReserveLatestValue(channel, recipient, logicalID string, bytes int) (uint64, error)
	ReserveAnswer(channel, recipient, logicalID string, bytes int, headroom bool) (uint64, error)
	LabelKey(seq uint64, keyID string) error
	SealCorrelated(seq uint64, sealed []byte, now time.Time, correlation string) error
	RetireForCutover(old, next domaincloud.ContentKeyState) error
	Readings() (rows, bytes capacity.Reading)
	ChannelReadings() (channelBytes, receipts capacity.Reading)
	RefusalReading() capacity.Reading
	ChannelByteLimit() int
	IsChannelFull(err error) bool
	IsLatestValue(channel string) bool
}

// WireTransport is the live Cloud relay socket abstraction consumed by Link.
type WireTransport interface {
	PeerTransport
	Run(ctx context.Context) error
	Ready() <-chan struct{}
	State() string
	Status() TransportStatus
	TerminalConnection(ctx context.Context, action, viewer, connection string, expires time.Time) error
	AcceptDirect(viewer string, raw []byte) bool
	PublishRekeyAnswer(answer []byte) error
	RekeyPending() int
	Raw() any
}

// StatusRecorder is the opaque recorder built by LinkBackend and passed to
// NewTransport.
type StatusRecorder interface {
	RawStatusRecorder() any
}

// TransportOptions carries everything Link.wire passes to LinkBackend.NewTransport.
type TransportOptions struct {
	RelayURL               string
	APIBase                string
	Identity               Identity
	Signer                 domaincloud.DeviceKey
	Spool                  Spool
	Status                 StatusRecorder
	Replay                 *domaincloud.ReplayWindow
	Inbound                func(domaincloud.Envelope, []byte, ed25519.PublicKey)
	DirectInbound          func(domaincloud.Envelope, []byte, ed25519.PublicKey)
	InboundTraced          func(domaincloud.Envelope, []byte, ed25519.PublicKey, string, bool, time.Time)
	PeerFrame              func([]byte)
	PeerAck                func([]byte)
	OnDisconnect           func()
	TerminalConnectionGone func(viewer, connection string)
	OnSettled              func(channel string, seq uint64, kind SettleKind)
	OnAck                  func(AckFrame)
	PublicKeyFor           func(sender string) (ed25519.PublicKey, bool)
	ContentKey             domaincloud.ContentKey
	KeyEpoch               *domaincloud.KeyEpoch
	RawRekeyOffer          func([]byte) error
	Log                    func(line string)
	Now                    func() time.Time
	Health                 *connectionhealth.Tracker
}

// LinkBackend supplies all adapter-backed Cloud primitives to Link without
// internal/transport/cloud importing internal/adapters/cloud.
type LinkBackend interface {
	LoadIdentity(keysDir string) (Identity, bool, error)
	CheckEnvironment(id Identity, settings Settings) error
	OpenPinned(keysDir string) LinkPinnedStore
	NewSpool(keysDir, machineID string, overrides SpoolLimits, now func() time.Time) (Spool, error)
	NewStatusRecorder(now time.Time, id Identity, relayURL string) StatusRecorder
	NewRoster(apiBase, credential string, now func() time.Time) Roster
	NewTransport(opts TransportOptions) (WireTransport, error)
	RotateMachineKey(ctx context.Context, apiBase, credential, machineID string, pub ed25519.PublicKey, fingerprint string) (RotatedMachineKey, error)
	DescribeFailure(err error) FailureDescription
	PeerFrameBytesLimit() int
}

// MachineKeyReader is an optional LinkBackend capability that reads the
// control plane's current machine signing-key fingerprint and epoch to
// reconcile a staged pending signing key after a crash or transient disk error.
type MachineKeyReader interface {
	CurrentMachineKey(ctx context.Context, apiBase, credential, machineID string) (fingerprint string, keyEpoch int, err error)
}
