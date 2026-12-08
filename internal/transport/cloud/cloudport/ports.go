// Package cloudport defines the narrow transport-layer ports shared by
// internal/transport/cloud and its vertical subsystem packages. It imports no
// adapter package; internal/daemon/cloudwiring supplies concrete adapters.
package cloudport

import (
	"context"
	"fmt"
	"time"

	peerapp "github.com/sainteye/clawdline/internal/app/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
)

// Identity is the machine's enrolled Cloud account identity and endpoints.
// MachineCredential is excluded from JSON and formatted output so accidental
// logging or marshaling cannot leak the long-lived bearer secret.
type Identity struct {
	AccountID         string
	MachineID         string
	MachineCredential string `json:"-"`
	Name              string
	RelayURL          string
	APIBase           string
}

func (i Identity) Valid() bool {
	return i.AccountID != "" && i.MachineID != "" && i.MachineCredential != ""
}

func (i Identity) redactedCred() string {
	if i.MachineCredential == "" {
		return ""
	}
	return "[redacted]"
}

func (i Identity) String() string {
	return fmt.Sprintf("Identity{AccountID:%q MachineID:%q MachineCredential:%q Name:%q RelayURL:%q APIBase:%q}",
		i.AccountID, i.MachineID, i.redactedCred(), i.Name, i.RelayURL, i.APIBase)
}

func (i Identity) GoString() string { return "cloudport." + i.String() }

// PendingDeviceKeyStore is an optional extension of KeyStore supporting
// two-phase signing-key rotation persistence so a crash or transient disk
// error after a control-plane CAS can recover the newly accepted signer.
type PendingDeviceKeyStore interface {
	PendingDeviceKey() (domaincloud.DeviceKey, bool, error)
	SavePendingDeviceKey(domaincloud.DeviceKey) error
	ClearPendingDeviceKey() error
}

// KeySource reads this machine's Ed25519 device signing key and key directory.
type KeySource interface {
	DeviceKey() (domaincloud.DeviceKey, bool, error)
	Dir() string
}

// PeerTransport sends already signed and encrypted peer frames over the relay.
type PeerTransport interface {
	PublishPeer(frame []byte) error
	PublishPeerTaskStart(frame []byte) error
	PublishPeerTaskProbe(frame []byte) error
	PublishPeerTaskEvent(frame []byte) error
	PublishPeerDiscovery(frame []byte) error
}

// PeerStore persists locally pinned machine pairs, grants, outboxes, and task
// events without exposing SQLite to the transport layer.
type PeerStore interface {
	Close() error
	Pair(ctx context.Context, id string) (agenthandoff.Pair, error)
	Grant(ctx context.Context, id string) (agenthandoff.PinnedGrant, error)
	ListPairs(ctx context.Context) ([]agenthandoff.Pair, error)
	ListGrants(ctx context.Context) ([]agenthandoff.PinnedGrant, error)
	SavePending(ctx context.Context, pair agenthandoff.Pair) error
	PinPair(ctx context.Context, pair agenthandoff.Pair, localMachine, comparedFingerprint string) error
	RevokePair(ctx context.Context, id string, at time.Time) error
	PinGrant(ctx context.Context, grant agenthandoff.PinnedGrant) error
	RevokeGrant(ctx context.Context, id string, at time.Time) error
	SaveOutbox(ctx context.Context, item agenthandoff.OutboxItem) error
	MarkOutbox(ctx context.Context, requestID, accepted, delivered string) error
	TaskStartOutbox(ctx context.Context, taskID string) (agenthandoff.TaskStartOutboxItem, error)
	TaskStartOutboxByRequest(ctx context.Context, requestID string) (agenthandoff.TaskStartOutboxItem, error)
	SaveTaskStartOutbox(ctx context.Context, item agenthandoff.TaskStartOutboxItem) error
	MarkTaskStartOutbox(ctx context.Context, taskID, delivered string) error
	MarkTaskStartOpened(ctx context.Context, taskID, sessionID, generation string) error
	RemoteTask(ctx context.Context, taskID string) (agenthandoff.RemoteTask, error)
	SaveTaskEvent(ctx context.Context, record agenthandoff.TaskEventRecord) error
	TaskEventByRequest(ctx context.Context, requestID string) (agenthandoff.TaskEventRecord, error)
	MarkTaskEventDelivered(ctx context.Context, event agenthandoff.TaskEvent, delivered string) error
	PendingTaskFinishes(ctx context.Context) ([]agenthandoff.TaskEventRecord, error)
	MarkTaskFinishNotified(ctx context.Context, event agenthandoff.TaskEvent) error
	PendingTaskMessages(ctx context.Context) ([]agenthandoff.TaskEventRecord, error)
	MarkTaskMessageNotified(ctx context.Context, event agenthandoff.TaskEvent) error
}

// PeerStoreOpener opens the local peer store under dir.
type PeerStoreOpener func(dir string) (PeerStore, error)

// PeerAccountClient talks to the Cloud control plane for machine-peer pairs,
// grants, and live revocation checks.
type PeerAccountClient interface {
	PeerMachines(ctx context.Context, credential string) ([]agenthandoff.PeerMachine, error)
	StartPeerPair(ctx context.Context, credential string, input agenthandoff.PeerPairStart) (agenthandoff.PeerPair, error)
	GetPeerPair(ctx context.Context, credential, id string) (agenthandoff.PeerPair, error)
	AcceptPeerPair(ctx context.Context, credential, id string, input agenthandoff.PeerPairAccept) (agenthandoff.PeerPair, error)
	RevokePeerPair(ctx context.Context, credential, id string) error
	CreatePeerGrant(ctx context.Context, credential string, input agenthandoff.PeerGrantCreate) (agenthandoff.PeerGrant, error)
	GetPeerGrant(ctx context.Context, credential, id string) (agenthandoff.PeerGrant, error)
	RevokePeerGrant(ctx context.Context, credential, id string) error
	AuthorizePeer(ctx context.Context, credential string, request agenthandoff.Request, sourcePublicKey string) (agenthandoff.PeerAuthorization, error)
	AuthorizePeerTaskStart(ctx context.Context, credential string, start agenthandoff.TaskStart, sourcePublicKey string) (agenthandoff.PeerTaskStartAuthorization, error)
}

// PeerAccountOpener constructs a PeerAccountClient for apiBase.
type PeerAccountOpener func(apiBase string) PeerAccountClient

// PeerSnapshot captures one consistent generation of the Cloud link's signing
// identity, key store, and relay publisher so sends never race key rotation.
type PeerSnapshot struct {
	Generation    uint64
	Identity      Identity
	Keys          KeySource
	Fingerprint   string
	Transport     PeerTransport
	AllowCommands bool
}

// PeerRuntime exposes the active Cloud link's live identity, signing key, and
// relay publisher so peer operations stay valid across signing-key rotations.
type PeerRuntime interface {
	Snapshot() PeerSnapshot
	PeerFrameBytesLimit() int
}

// PeerIngress connects inbound peer socket frames and lifecycle into Link.
type PeerIngress interface {
	Enqueue(frame []byte)
	EnqueueAck(frame []byte)
	Start(ctx context.Context) (wait func())
}

// PeerHooks holds the daemon-owned callbacks used by the peer subsystem.
type PeerHooks struct {
	Receipts          peerapp.Receipts
	AdmitTarget       func(context.Context, string, string, string) error
	Execute           func(context.Context, agenthandoff.Request, []byte) error
	TaskStartFacts    func(context.Context, agenthandoff.TaskStart, agenthandoff.Principal) (agenthandoff.TaskStartFacts, error)
	TaskStartOpen     func(context.Context, agenthandoff.TaskStart, []byte) (string, string, error)
	TaskProject       func(context.Context, string) (string, bool)
	Inventory         func(context.Context) ([]byte, error)
	TaskNotice        func(context.Context, agenthandoff.TaskStart) error
	TaskMessageNotice func(context.Context, agenthandoff.TaskEvent) error
	Now               func() time.Time
	Log               func(format string, args ...any)
}
