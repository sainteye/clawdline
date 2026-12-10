// Package projectassistants owns the daemon's Bot host and HTTP feature.
package projectassistants

import (
	"context"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/workmetrics"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	work "github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// BrokerPort scopes the projectassistants daemon module to the exact broker surfaces it uses.
type BrokerPort struct {
	Host               *projectassistanthost.BrokerPort
	MessageSourceLabel func(session.Session) string
	ReportViewing      func(bot, conversation string, viewing bool, at time.Time)
	RunRecorded        func(ctx context.Context, ids []int64) []outboxsvc.Result
}

// Runtime supplies the shared daemon authorities the Bot feature consumes.
type Runtime struct {
	Store           *store.Store
	Broker          *BrokerPort
	Icons           *icon.Registry
	Thumbs          *artifacts.ThumbnailCache
	Memory          *memory.Store
	Quotas          *limits.Reader
	Browser         daemonports.BrowserService
	Computer        daemonports.ComputerService
	TurnReports     daemonports.TurnReportPort
	FreshReading    func(context.Context) session.Inventory
	RecentPlaces    func(context.Context) []projects.Place
	ProjectRegistry func() *projects.PlaceRegistry
	SquadCatalog    func(context.Context) (squad.Catalog, error)
	OwnedAgent      func(session.Assistant) bool
	ModelOffered    func(string, string) (bool, []string)
	ReleaseStatus   func() contract.UpdateStatus
	CountCloudHook  func(http.ResponseWriter, *http.Request, http.Handler)
}

type runtimeState struct {
	Runtime
	cfg                                  config.Config
	projectAssistants                    projectAssistantServer
	botAgents                            func(string) (projectassistanthost.AgentCaller, bool)
	artifactMediaCache                   *projectassistantstore.ArtifactMediaCache
	scratchReadings                      atomic.Pointer[botScratchReadings]
	projectAssistantTargetsBeforePublish func()
	botWorkReader                        work.Reader
	botShellEnv                          ports.BotShellEnvironment
	executionMachineID                   string
}

// The route families use the same Host and stores throughout the module.
type hostRuntime struct{ *runtimeState }
type botHTTP struct{ *runtimeState }
type charterHTTP struct{ *runtimeState }
type networkHTTP struct{ *runtimeState }
type capacityHTTP struct{ *runtimeState }

func (s *runtimeState) hostRuntime() *hostRuntime   { return &hostRuntime{s} }
func (s *runtimeState) botHTTP() *botHTTP           { return &botHTTP{s} }
func (s *runtimeState) charterHTTP() *charterHTTP   { return &charterHTTP{s} }
func (s *runtimeState) networkHTTP() *networkHTTP   { return &networkHTTP{s} }
func (s *runtimeState) capacityHTTP() *capacityHTTP { return &capacityHTTP{s} }

// Service owns the Bot host, route handlers, and lifecycle.
type Service struct {
	*runtimeState
}

var _ httptransport.RouteModule = (*Service)(nil)
var _ daemonports.ProjectAssistantRuntime = (*Service)(nil)

// New constructs the Bot module for the configured daemon state directory.
func New(cfg config.Config) *Service {
	state := &runtimeState{
		cfg:                cfg,
		artifactMediaCache: projectassistantstore.NewArtifactMediaCache(int(httptransport.CapacityLimit("bots.artifact_asset_cache_bytes"))),
		projectAssistants: projectAssistantServer{
			routineWebhook:      projectassistantwebhook.RoutinePort{},
			nativeLoginProfiles: true,
			nativeACP:           true,
		},
	}
	return serviceOver(state)
}

func serviceOver(state *runtimeState) *Service {
	return &Service{runtimeState: state}
}

// BindRuntime attaches shared daemon authorities before boot or HTTP service.
func (s *Service) BindRuntime(rt Runtime) {
	s.Runtime = rt
	if rt.Store != nil {
		s.botWorkReader = workmetrics.NewReader(rt.Store.ProjectAssistantReader())
	}
}

// CapacityMeasures reports occupancy and limits for the Bot feature.
func (s *Service) CapacityMeasures() map[string]func() capacity.Reading {
	return s.runtimeState.capacityHTTP().measures()
}

// BotWorkMetrics reads retained Bot work through the shared usage route.
func (s *Service) BotWorkMetrics(w http.ResponseWriter, r *http.Request) {
	s.runtimeState.botHTTP().botWorkMetrics(w, r)
}

// StaticRoutes supplies the Bot route inventory for contract generation.
func StaticRoutes() []httptransport.Route {
	specs := (&Service{}).Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

// Close stops the Bot host before shared daemon resources are closed.
func (s *Service) Close() error { return s.StopProjectAssistants(context.Background()) }

func (s *runtimeState) settingsFile() *nextconfig.File             { return daemonports.SettingsFile(s.cfg.Dir) }
func (s *runtimeState) gate() *httptransport.GateHandle            { return daemonports.GateForConfig(s.cfg) }
func (s *runtimeState) browserService() daemonports.BrowserService { return s.Browser }
func (s *runtimeState) memoryStore() *memory.Store                 { return s.Memory }
func (s *runtimeState) hostBrokerPort() *projectassistanthost.BrokerPort {
	if s.Broker == nil {
		return nil
	}
	return s.Broker.Host
}
func (s *runtimeState) projectRegistry() *projects.PlaceRegistry {
	if s.ProjectRegistry != nil {
		return s.ProjectRegistry()
	}
	return projects.OpenPlaceRegistry(s.cfg.Dir, httptransport.LegacyStateDirs()...)
}

func (s *runtimeState) quotaReader() *limits.Reader {
	if s.Quotas != nil {
		return s.Quotas
	}
	home, _ := os.UserHomeDir()
	return limits.NewReader(home, nil)
}

func (s *runtimeState) modelOffered(agent, model string) (bool, []string) {
	if s.ModelOffered == nil {
		return true, nil
	}
	return s.ModelOffered(agent, model)
}

func (s *runtimeState) squadCatalog(ctx context.Context) (squad.Catalog, error) {
	if s.SquadCatalog == nil {
		return squad.Catalog{}, nil
	}
	return s.SquadCatalog(ctx)
}

func (s *runtimeState) setBrowserAwareSettings(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if s.Browser != nil {
		return s.Browser.SetSettings(f, changes)
	}
	return f.Set(changes)
}

func (s *runtimeState) countCloudHook(w http.ResponseWriter, r *http.Request, handle http.Handler) {
	if s.CountCloudHook != nil {
		s.CountCloudHook(w, r, handle)
		return
	}
	handle.ServeHTTP(w, r)
}

func (s *runtimeState) computerBridge() *computerbridge.Bridge {
	if s.Computer != nil {
		return s.Computer.Bridge()
	}
	return nil
}

func (s *runtimeState) computerDriver() computer.Driver {
	if s.Computer != nil {
		return s.Computer.Driver()
	}
	return nil
}

// RegisterToolRefusalObserver bridges native Bot tool denials to daemon diagnostics.
func (s *Service) RegisterToolRefusalObserver(record func(string, string, string, string)) func() {
	if !s.projectAssistants.nativeACP {
		return func() {}
	}
	return projectassistantacp.RegisterToolRefusalObserver(record)
}
