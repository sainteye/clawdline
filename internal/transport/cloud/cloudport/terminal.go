package cloudport

import (
	"context"
	"crypto/ed25519"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
)

// ErrRelayNotReady is what Publish answers before Start has run.
var ErrRelayNotReady = errors.New("this relay has no queue yet")

// ErrNoDirectCarrier is what Publish answers for an answer owed to a carrier
// (one whose request arrived over a viewer's data channel) when that channel
// has gone. The viewer times out and asks again over the relay.
var ErrNoDirectCarrier = errors.New("this viewer has no direct carrier for its answer")

// SettleKind matches the relay spool's settlement outcomes without leaking
// adapter types across the cloud/terminal boundary.
type SettleKind string

const (
	SettleDelivered     SettleKind = "delivered"
	SettleViewerOffline SettleKind = "viewer_offline"
	SettlePeerError     SettleKind = "peer_error"
	SettleRateLimited   SettleKind = "rate_limited"
	SettleBurned        SettleKind = "burned"
)

// TerminalVerdict is the three-way terminal access verdict.
type TerminalVerdict uint8

const (
	TerminalUnverified TerminalVerdict = iota
	TerminalAllowed
	TerminalDenied
)

// TerminalReply describes the correlated reply metadata carried by an outbound
// carrier answer.
type TerminalReply struct {
	Name   string
	Status int
	Code   string
}

// TerminalOutbound is one envelope published to the relay by the terminal
// subsystem.
type TerminalOutbound struct {
	Channel  string
	Class    string
	Payload  []byte
	Key      domaincloud.ContentKey
	KeyID    string
	Headroom bool
	Reply    TerminalReply
}

// TerminalInbound is one verified terminal envelope delivered from the relay
// or a direct carrier.
type TerminalInbound struct {
	Channel     string
	Class       string
	Sender      string
	Sequence    uint64
	VerifiedKey ed25519.PublicKey
	Plaintext   []byte
}

// DirectSettings carries the direct-carrier configuration read from settings.
type DirectSettings struct {
	TerminalDirect     bool
	DirectLocalNetwork bool
	DirectUDPPort      int
	DirectPublicIP     string
}

// TerminalIngress connects Link's relay, transport, enrollment, and publish
// callbacks to the external terminal and direct-carrier subsystem without Link
// owning terminalManager or directCarrier state.
type TerminalIngress interface {
	// Start synchronously initializes the bounded ingress queues and launches
	// the terminal worker loop. Calling the returned wait function stops the
	// worker, closes direct peers and terminal connections, and clears queues.
	Start(ctx context.Context) (wait func())
	// CloseMux closes the shared WebRTC UDP mux when Link.Run exits.
	CloseMux()

	Deliver(in TerminalInbound)
	SendCarrierEnvelope(viewer, channel string, class domaincloud.Class, payload []byte) error
	MirrorStatusRow(channel string, sealed []byte)

	OnDisconnect()
	ConnectionGone(viewer, connection string)
	ReceiptSettled(channel string, seq uint64, kind SettleKind)

	RevokeViewer(viewer string) error
	CloseDirectPeerOf(viewer, reason string)
	RetireDirectPeers() error

	WatchesTerminal(id string) bool
	DirectWatching() bool
	AuthenticatedKey(viewer string) ed25519.PublicKey
	Capacity(name string) capacity.Reading
}

// TerminalHost exposes the live Cloud link operations needed by the terminal
// and direct-carrier subsystem across signing-key rotations without leaking
// adapter types.
type TerminalHost interface {
	MachineID() string
	DirectSettings() DirectSettings
	DirectLocalNetworkEnabled() bool
	HasTransport() bool
	HasRelay() bool

	// LockAuthority returns an unlock function when content-key authority
	// serialization is active, or nil when no lock is required.
	LockAuthority() func()

	TerminalAuthority(viewer string, withKey bool) (TerminalVerdict, string)
	TerminalViewerAccess(viewer string) error
	PinnedViewerName(viewer string) (string, bool)
	ViewerScope(viewer string) (scope string, enforced bool, err error)
	CarrierPairingRequired(viewer string) bool
	DirectContentAdmitted(viewer string) error

	Publish(ctx context.Context, out TerminalOutbound) error
	PublishTracked(ctx context.Context, out TerminalOutbound) (uint64, error)
	SealSigner() (domaincloud.DeviceKey, bool)
	SealCarrierMaterial() (signer domaincloud.DeviceKey, secret domaincloud.ContentKey, keyID string, ok bool)
	UseContentKey(fn func(domaincloud.ContentKeyState) error) (used bool, err error)

	TerminalConnection(ctx context.Context, action, viewer, connection string, expires time.Time) error
	AcceptDirect(viewer string, raw []byte) bool

	TerminalService() (*terminals.Service, error)
	TerminalProject(ctx context.Context, id string) (string, bool)
	Now() time.Time
	Logf(format string, args ...any)
}
