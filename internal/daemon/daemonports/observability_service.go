package daemonports

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/healthjournal"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

// ObservabilityService provides the diagnostics, update and connection health
// operations shared by the daemon and CLI.
type ObservabilityService interface {
	Capacity() ObservabilityCapacity
	WithCapacityArea(string, func() map[string]func() capacity.Reading)
	SetConnectionHealth(*connectionhealth.Runtime)
	ConnectionHealth() *connectionhealth.Runtime
	SetConnectionHealthStore(*healthjournal.Store, error, bool)
	SetConnectionHealthUpload(func() healthupload.Status)
	ReleaseUpdater() *updater.Daemon
	RunUpdateCheck(context.Context)
	ObservabilityUsage
}

// ObservabilityCapacity is the capacity sampler interface the core needs.
type ObservabilityCapacity interface {
	BindRuntime(ObservabilityCapacityRuntime)
	StartCapacity(context.Context)
	CapacityHealth(*contract.Health)
	HumanInterventionCapacityReading(bool) capacity.Reading
}

// ObservabilityUsage provides the daemon's token ledger and provider quota callbacks.
type ObservabilityUsage interface {
	QuotaReader() *limits.Reader
	RecordNativeGeminiQuota(*contract.SessionLimits, error)
	GrokSessionLimits(time.Time) *contract.SessionLimits
	GeminiSessionLimits(time.Time) *contract.SessionLimits
	WorkUnitsWaiting() int
	WorkUnitEdge(taskID, edge, outcome string, at time.Time)
	StartUsage(context.Context)
}

func countedCapacityReading(n int64, err error, note string) capacity.Reading {
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	return capacity.Reading{Known: true, Used: n, Note: note}
}

func brokerNoticeCountsWire(counts taskstore.NoticeCounts, now time.Time) contract.BrokerNoticeCounts {
	wire := contract.BrokerNoticeCounts{
		Pending: int64(counts.Pending), Delivered: int64(counts.Delivered),
		DeadLetter: int64(counts.DeadLetter), Acknowledged: int64(counts.Acknowledged),
		DeadLetterDelivery: &contract.BrokerDeadLetterDelivery{
			Delivered:  int64(counts.DeadLetterDelivered),
			Unrecorded: int64(counts.DeadLetter - counts.DeadLetterDelivered),
		},
	}
	if !counts.OldestPending.IsZero() {
		wire.OldestOpenSeconds = int64(now.Sub(counts.OldestPending) / time.Second)
	}
	return wire
}

// ObservabilityCapacityRuntime supplies observability with readings and events
// owned by the HTTP gate, request accounting and other modules.
type ObservabilityCapacityRuntime struct {
	LowDiskSources   func(context.Context) []capacity.DiskSource
	OnPicturesStored func(func())
	Diagnostics      func(context.Context, *contract.Diagnostics)

	Inventory        func() *app.Inventory
	InventoryReading func() *app.InventoryReading
	BackgroundAgents func() capacity.Reading
	ModelCatalog     func() (int, int64, int)
	TranscriptPages  func(bool) capacity.Reading
	SessionSkills    func() capacity.Reading
	SessionLinks     func() capacity.Reading
	ExecutionMemo    func() (int, int64)
	Thumbnails       func() capacity.Reading

	BotShell          func() ports.BotShellObservation
	Devices           func() capacity.Reading
	SecurityAudit     func() capacity.Reading
	PushSubscriptions func() capacity.Reading
	NotificationRules func() capacity.Reading
	ScreenStreams     func() capacity.Reading
	RouteKeys         func() capacity.Reading
}
