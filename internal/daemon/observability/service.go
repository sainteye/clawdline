// Package observability serves the daemon's owner-local diagnostics: API
// performance, refusal statistics, connection health, layout diagnostic
// reports, and whether this machine is up to date.
package observability

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	"github.com/sainteye/clawdline/internal/domain/retryonce"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// BrokerLedger reads task records for usage auto-compact windows.
type BrokerLedger interface {
	Record(ctx context.Context, id string) (brokerstate.Record, string, error)
}

// BrokerCoordination reads root assignments for usage auto-compact windows.
type BrokerCoordination interface {
	RootAssignmentByID(ctx context.Context, id string) (model.RootAssignment, error)
}

// BrokerRunner executes recorded capacity-push outbox effects.
type BrokerRunner interface {
	RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result
}

// BrokerMaintenance reads the last reclaim sweep summary for machine storage.
type BrokerMaintenance interface {
	LastReclaim() *resourcesvc.ReclaimReport
}

// BrokerPort scopes observability to the exact broker surfaces it uses.
type BrokerPort struct {
	Ledger       BrokerLedger
	Coordination BrokerCoordination
	Maintenance  BrokerMaintenance
	Runner       BrokerRunner
}

// Runtime supplies what the observability routes read from the daemon's
// shared state: the route statistics recorders, the build version, the
// Session inventory, the Project catalog and the broker.
type Runtime struct {
	Performance   func() *apiperformance.Runtime
	Refusals      func() *refusalmetrics.Runtime
	Version       func() string
	Reading       func(context.Context) session.Inventory
	ListedPlaces  func(context.Context) []projects.Place
	OpenRoot      func(context.Context, string, brokerstate.RootAssignmentRequest) (model.RootAssignment, bool, error)
	UpdateChecker daemonports.UpdateCheckerFactory
	Store         func() *store.Store
	Broker        func() *BrokerPort
	DiskSummary   func() contract.MachineDiskSummary
	BotShell      func() ports.BotShellState
	GeminiQuota   func() func(context.Context) (*contract.SessionLimits, error)
}

// Service owns the observability HTTP handlers and the update and
// connection-health state behind them.
type Service struct {
	dir      string
	runtime  Runtime
	capacity *capacityState

	// connectionHealth is the daemon's per-boot connection-health runtime
	// (connection_health.go); nil when monitoring is off.
	connectionHealth *connectionhealth.Runtime
	// connectionHealthStore is the durable copy of its journal, once opened
	// off the startup path (connection_health.go); nil before.
	connectionHealthStore atomic.Pointer[durableHealth]
	// connectionHealthUpload reads the health uploader's status, once set.
	connectionHealthUpload atomic.Pointer[func() healthupload.Status]

	// update is the update check behind GET /v1/update (update.go), made on
	// first use; RunUpdateCheck starts its background refresh.
	update     daemonports.UpdateCheckerPort
	updateOnce sync.Once
	// releaseUpdate is set by tests or resolved via releaseUpdateOnce (update.go).
	releaseUpdate     *updater.Daemon
	releaseUpdateOnce retryonce.Once[*updater.Daemon]
	// devStanding is the last answer of update_dev_standing.go, for the one
	// pair of commits it was asked about.
	devStanding devStandingMemo

	machineState
}

var _ daemonports.ObservabilityService = (*Service)(nil)

var _ httptransport.RouteModule = (*Service)(nil)

// New constructs an observability service for the daemon state directory.
func New(dir string, opts ...Option) *Service {
	s := &Service{dir: dir}
	s.capacity = &capacityState{owner: s}
	s.capacity.registerDefaultAreas()
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// BindRuntime attaches the live recorders before the daemon serves requests.
func (s *Service) BindRuntime(runtime Runtime) { s.runtime = runtime }

// Routes returns the observability routes and their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: diagnosticsPath}, Handle: s.capacity.diagnosticsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: capacityPath}, Handle: s.capacity.capacityRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/api-performance"}, Handle: s.apiPerformanceRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/refusal-stats"}, Handle: s.refusalStatsRoute},
		{Route: httptransport.Route{Method: "POST", Pattern: diagnosticReportRoute}, Handle: s.diagnosticsReport},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/connection-health/"}, Handle: s.connectionHealthRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/update"}, Handle: s.updateRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/update/fresh"}, Handle: s.updateFreshRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/update/apply"}, Handle: s.updateApplyRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/update/dev-release"}, Handle: s.updateDevReleaseRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/machine/usage"}, Handle: s.machineUsageRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/machine/storage/breakdown"}, Handle: s.machineStorageBreakdownRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/provider-quotas"}, Handle: s.providerQuotas},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/provider-quotas/refresh"}, Handle: s.providerQuotasRefresh},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/doctor"}, Handle: s.doctorReport},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/usage/"}, Handle: s.usageRoute},
	}
}

// StaticRoutes supplies the observability route inventory for contract generation.
func StaticRoutes() []httptransport.Route {
	var s Service
	specs := s.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

func (s *Service) performance() *apiperformance.Runtime {
	if s.runtime.Performance == nil {
		return nil
	}
	return s.runtime.Performance()
}

func (s *Service) refusals() *refusalmetrics.Runtime {
	if s.runtime.Refusals == nil {
		return nil
	}
	return s.runtime.Refusals()
}

func (s *Service) refuse(w http.ResponseWriter, status int, code, en, zh string) {
	if daemonports.ProductLanguage(s.dir) == "zh-Hant" {
		en = zh
	}
	httptransport.WriteRawRefusal(w, status, code, en)
}

func readerAllowed(r *http.Request) bool {
	v := httptransport.AccessOf(r).Verdict()
	return v.Allowed && v.Caps.Has(auth.Read)
}

func (s *Service) version() string {
	if s.runtime.Version == nil {
		return ""
	}
	return s.runtime.Version()
}

func (s *Service) inventory(ctx context.Context) session.Inventory {
	if s.runtime.Reading == nil {
		return session.Inventory{}
	}
	return s.runtime.Reading(ctx)
}

func (s *Service) listedPlaces(ctx context.Context) []projects.Place {
	if s.runtime.ListedPlaces == nil {
		return nil
	}
	return s.runtime.ListedPlaces(ctx)
}

func (s *Service) openRoot(ctx context.Context, key string, req brokerstate.RootAssignmentRequest) (model.RootAssignment, bool, error) {
	if s.runtime.OpenRoot == nil {
		return model.RootAssignment{}, false, errors.New("the broker is not available in this daemon")
	}
	return s.runtime.OpenRoot(ctx, key, req)
}

// ReleaseUpdater is the release updater on a release install, or nil.
func (s *Service) ReleaseUpdater() *updater.Daemon { return s.releaseUpdater() }

// RunUpdateCheck runs the background update check until ctx ends.
func (s *Service) RunUpdateCheck(ctx context.Context) { s.runUpdateCheck(ctx) }

// ConnectionHealthCapacityMeasures reads the cloud.health_* capacity rows.
func (s *Service) ConnectionHealthCapacityMeasures() map[string]func() capacity.Reading {
	return s.connectionHealthCapacityMeasures()
}
