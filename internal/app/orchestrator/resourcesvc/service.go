package resourcesvc

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
)

// Service owns managed allocation, compile preparation and reclamation for
// worktrees and task-owned files. Its zero value supports an isolated Broker.
type Service struct {
	Tasks    TaskDirPort
	Projects ProjectsPort
	Git      GitPort
	FS       ResourceFSPort

	// Managed owns newly allocated disposable directories. It never adopts
	// legacy task paths.
	Managed         *taskresources.Service
	ServiceRequired bool
	AsyncAdmission  bool
	ReclaimAuto     bool
	ReclaimGrace    time.Duration

	bind         sync.Once
	store        func() Store
	source       TaskSource
	ownership    OwnerEvidence
	timing       Timing
	recovery     AdmissionRecovery
	preparation  resourcePreparationState
	cleanup      managedResourceCleanup
	pressure     pressureSweep
	legacyUsage  legacyUsageCache
	Reclamation  Reclamation
	HandoffSweep HandoffSweep
}

type pressureSweep struct {
	mu    sync.Mutex
	after string
}

// EventStore reads and appends durable lifecycle events and capacity readings.
type EventStore interface {
	Append(context.Context, ledger.Event) error
	LatestEvents(context.Context, string, []string) (map[string]ledger.Event, error)
	Reading(string) capacity.Reading
}

// LeaseStore inspects active lease holders for compile preparation.
type LeaseStore interface {
	Lease(context.Context, string, string) (ledger.LeaseState, error)
}

// ReceiptStore claims and inspects request receipts for managed resource admission.
type ReceiptStore interface {
	receipt.Claimer
	LookupReceipt(ctx context.Context, k receipt.Key) (receipt.Claim, error)
}

// ResourceStore persists managed resources, Go cache ownership, and task scan pages.
type ResourceStore interface {
	taskresources.ResourceRepository
	GoCachesByOwner(context.Context, string, string) ([]ledger.GoCache, error)
	MarkGoCacheCleanup(ctx context.Context, path, kind, id, outcome, reason string, at time.Time) error
	RegisterGoCache(context.Context, ledger.GoCache) error
	TaskResourceSourcePage(context.Context, string) ([]ledger.BrokerRow, string, error)
}

// ReclaimStore records durable reclamation decisions.
type ReclaimStore interface {
	MarkReclaim(context.Context, ledger.Reclaim, *ledger.Event) (bool, error)
	ReclaimOf(context.Context, string, string) (ledger.Reclaim, error)
}

// Store is the persistence needed to verify ownership, reserve resources,
// and record durable reclamation and compile preparation decisions.
type Store struct {
	Events    EventStore
	Coord     LeaseStore
	Receipts  ReceiptStore
	Resources ResourceStore
	Handovers ReclaimStore
}

// TaskSource projects the broker's durable task, root and gate
// identities into the facts the resource service needs.
type TaskSource interface {
	ReadTask(context.Context, string) (Task, error)
	DecodeTask(json.RawMessage) (Task, error)
	ReadRoot(context.Context, string) (model.RootAssignment, error)
	GateArtifactsVerified(string, contract.WorkGateResult) bool
	RootDirectory() string
}

// TabEvidence proves whether a task's child tab can still own its paths using
// one inventory reading. Empty reason permits the subsequent process checks.
type TabEvidence func(Task) (answer, reason string, detail map[string]any)

// OwnerEvidence reads the source-owned tab, callback and native process facts.
type OwnerEvidence interface {
	ChildTabs(context.Context) TabEvidence
	CallbackPresence(Task) string
	RootPresence(context.Context, model.RootAssignment) (complete bool, presence string, err error)
	Occupied(context.Context, ...string) (string, error)
	OccupancySnapshot(context.Context) func(...string) (string, error)
	Uses(context.Context, string) (presence string, available bool)
}

// Timing carries the owning broker's lease and recording policy.
type Timing struct {
	Now          func() time.Time
	Record       func(context.Context) (context.Context, context.CancelFunc)
	SweepTimeout time.Duration
	LeaseKind    string
	LeaseKey     string
	LeasePoll    time.Duration
	WaiterTTL    time.Duration
}

// AdmissionRecovery is the legacy recovery path under measured disk pressure.
type AdmissionRecovery struct {
	ProcessTableStalled func() bool
	Reclaim             func(context.Context) error
}

// Bind attaches the source owners once. The store getter resolves the current ledger port.
func (s *Service) Bind(store func() Store, source TaskSource, evidence OwnerEvidence, timing Timing, recovery AdmissionRecovery) {
	s.bind.Do(func() {
		s.store, s.source, s.ownership, s.timing, s.recovery = store, source, evidence, timing, recovery
	})
}

// WorkerProgress reports whether a worker is active and exposes the current
// iteration's completion signal. Done is retained once that iteration ends.
type WorkerProgress struct {
	Running bool
	Done    <-chan struct{}
}

func CleanupProgress(s *Service) WorkerProgress {
	state := &s.cleanup
	state.mu.Lock()
	defer state.mu.Unlock()
	return WorkerProgress{Running: state.running, Done: state.done}
}

func PreparationProgress(s *Service) WorkerProgress {
	state := &s.preparation
	state.mu.Lock()
	defer state.mu.Unlock()
	return WorkerProgress{Running: state.running, Done: state.done}
}
