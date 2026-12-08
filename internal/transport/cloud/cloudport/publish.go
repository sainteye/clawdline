package cloudport

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
)

// SnapshotFrame is one unsealed snapshot publication (orch/, s/, or ss/).
type SnapshotFrame struct {
	Channel string
	Class   string
	Payload []byte
}

// PublishIngress connects Link's relay, service bridge, and lifecycle into the
// external snapshot publisher without Link owning Publisher state.
type PublishIngress interface {
	Run(ctx context.Context) error
	Seen(device string)
	Acked(channel string, fanout int)
	RichRowAcked(channel string, seq uint64, fanout int)
	Settle()
	Snapshot(ctx context.Context) (cloudops.SessionsStated, *cloudops.Refusal)
	SnapshotFrom(ctx context.Context, sender string, first bool) (cloudops.SessionsStated, *cloudops.Refusal)
	StateRow(ctx context.Context, sender, id string) (cloudops.SessionsStated, *cloudops.Refusal)
	RestateContentKey()
}

// PublishHost exposes the live Cloud link operations needed by the snapshot
// publisher across signing-key rotations without leaking adapters.
type PublishHost interface {
	PublishSnapshot(ctx context.Context, frame SnapshotFrame) error
	ConnectionState() (enabled, connected bool)
	WatchesTerminal(id string) bool
	DirectWatching() bool
	OperationAccess() (allowed, known bool)
}

// PublishSpec carries the non-adapter inputs Link collects for assembling a
// Publisher in cloudwiring.
type PublishSpec struct {
	MachineID        string
	MachineName      string
	Platform         string
	Version          string
	APILevel         int
	ReadContentV1    bool
	SessionCarrierV1 bool
	Router           cloudops.LocalRouter
	Sessions         func(context.Context) ([]byte, bool)
	PromptChanges    <-chan struct{}
	Fresh            func(context.Context) ([]byte, bool)
	Look             func(id string)
	ProbeAckTimeout  time.Duration
	Log              func(format string, args ...any)
	Now              func() time.Time
}
