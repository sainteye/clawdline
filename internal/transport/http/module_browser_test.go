package http_test

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon"
	"github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/observability"
	"github.com/sainteye/clawdline/internal/daemon/projectassistants"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	"github.com/sainteye/clawdline/internal/daemon/voicecopilot"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func mountBrowser(s *httptransport.Server, cfg config.Config) {
	b := browser.New(cfg)
	bots := projectassistants.New(cfg)
	bots.BindRuntime(projectassistants.Runtime{Store: s.Store(), Broker: s.BrowserBroker(), Icons: s.ProjectIcons(), Memory: s.ProjectMemory(), Browser: b})
	httptransport.WithProjectAssistantRuntime(bots)(s)
	httptransport.WithRouteModule(bots)(s)
	httptransport.WithCapacityArea("projectassistant", bots.CapacityMeasures)(s)
	b.BindRuntime(browser.Runtime{Broker: s.BrowserBroker(), BotTarget: bots.ResolveBrowserBotTarget, OwnerBot: bots.BrowserOwnerBot})
	httptransport.WithRouteModule(b)(s)
	httptransport.WithBrowserService(b)(s)
	httptransport.WithCapacityArea("browser", b.CapacityMeasures)(s)
}

func TestSettingsEveryWindowRow(t *testing.T) {
	httptransport.RunSettingsEveryWindowRow(t, mountBrowser)
}

func TestBrowserGeneralSettingsUseTheLiveProfile(t *testing.T) {
	httptransport.RunGeneralBrowserSettingsUseTheLiveProfile(t, mountBrowser)
}

func TestBrowserHostPollRouteExcludesIdleWaitAndKeepsRealWork(t *testing.T) {
	httptransport.RunBrowserHostPollRouteExcludesIdleWaitAndKeepsRealWork(t, mountBrowser)
}

func TestCapacityMeasuresMatchTheirSnapshot(t *testing.T) {
	httptransport.RunCapacityMeasuresMatchTheirSnapshot(t, mountCapacityModules)
}

func TestEveryRegisteredRowIsMeasured(t *testing.T) {
	httptransport.RunEveryRegisteredRowIsMeasured(t, mountCapacityModules)
}

func mountCapacityModules(s *httptransport.Server, cfg config.Config) {
	mountBrowser(s, cfg)
	sess := mountSessionCapacity(s, cfg)
	projects := attachProjectsOps(s, cfg, nil)
	httptransport.WithCapacityArea("memory", projects.MemoryCapacityMeasures)(s)
	httptransport.WithCapacityArea("projectsync", projects.ProjectSyncCapacityMeasures)(s)
	mountWorkModule(s, cfg.Dir)
	comp := computer.New(computer.Options{StateDir: cfg.Dir})
	httptransport.WithComputerService(comp)(s)
	httptransport.WithCapacityArea("computer", comp.CapacityMeasures)(s)
	httptransport.WithRouteModule(comp)(s)
	squad := squadhttp.New(squadhttp.Options{Core: &squadhttp.Core{Store: s.Store(), PlaceList: s.ListedPlaces}})
	httptransport.WithRouteModule(squad)(s)
	httptransport.WithCapacityArea("squad", squad.CapacityMeasures)(s)
	httptransport.WithCapacityArea("squadpackage", squad.PackageCapacityMeasures)(s)
	voice := voicecopilot.New(voicecopilot.Options{StateDir: cfg.Dir})
	mountArtifactCapacity(s, sess, voice)
	settings := configops.New(configops.Options{StateDir: cfg.Dir})
	settings.BindRuntime(configops.Runtime{Store: s.Store()})
	httptransport.WithConfigOps(httptransport.ConfigOpsHooks{
		ModelCatalogUsage:        settings.ModelCatalogUsage,
		SkillsReading:            settings.SkillsReading,
		PushReading:              settings.PushReading,
		NotificationRulesReading: settings.NotificationRulesReading,
	})(s)
	httptransport.WithCapacityArea("toollibrary", settings.ToolLibraryCapacityMeasures)(s)
}

func mountArtifactCapacity(s *httptransport.Server, sess *sessions.Service, voice *voicecopilot.Service) {
	httptransport.WithCapacityArea("artifacts", func() map[string]func() capacity.Reading {
		out := sess.ArtifactsCapacityMeasures()
		for name, measure := range voice.CapacityMeasures() {
			out[name] = measure
		}
		return out
	})(s)
}

func mountProjectsOps(s *httptransport.Server, cfg config.Config) {
	attachProjectsOps(s, cfg, nil)
}

func attachProjectsOps(s *httptransport.Server, cfg config.Config, icons *icon.Registry) *projectsops.Service {
	module, err := projectsops.New(projectsops.Options{
		StateDir:  cfg.Dir,
		Icons:     icons,
		CodeGraph: daemon.NewCodeGraphFactory(cfg.Dir),
		OpsDocs:   daemon.NewOpsDocsFactory(),
	})
	if err != nil {
		panic(err)
	}
	module.BindRuntime(s.ProjectsOpsRuntime())
	httptransport.WithProjectsOpsService(module)(s)
	httptransport.WithRouteModule(module)(s)
	httptransport.WithCapacityArea("cache", module.CacheCapacityMeasures)(s)
	httptransport.WithCapacityArea("places", module.PlacesCapacityMeasures)(s)
	httptransport.WithCapacityArea("projectfiles", module.ProjectFilesCapacityMeasures)(s)
	return module
}

func TestCodegraphGuidanceHTTPOnceCommandsReplaysAndConversationChange(t *testing.T) {
	httptransport.RunCodegraphGuidanceHTTPOnceCommandsReplaysAndConversationChange(t, mountProjectsOps)
}

func TestEveryMeasureIsInItsBoundsArea(t *testing.T) {
	httptransport.RunEveryMeasureIsInItsBoundsArea(t, mountCapacityModules)
}
func TestFreshContinuationCapacityHasRequestOwnedReadings(t *testing.T) {
	httptransport.RunFreshContinuationCapacityHasRequestOwnedReadings(t, mountCapacityModules)
}
func TestRoutePolicyMatrix(t *testing.T) {
	httptransport.RunRoutePolicyMatrix(t, mountCapacityModules)
}
func TestBotMetadataExceptionCrossesOnlyItsExactGateRoutes(t *testing.T) {
	httptransport.RunBotMetadataExceptionCrossesOnlyItsExactGateRoutes(t, mountCapacityModules)
}

func init() {
	httptransport.RegisterTestObservability(func(s *httptransport.Server, cfg config.Config) {
		obs := observability.New(cfg.Dir)
		obs.BindRuntime(observability.Runtime{
			Store:  func() *store.Store { return s.Store() },
			Broker: s.OrchestratorBroker, Performance: s.APIPerformanceRuntime, Refusals: s.RefusalMetricsRuntime,
		})
		httptransport.WithObservabilityService(obs)(s)
		httptransport.WithRouteModule(obs)(s)
	}, observability.SetDaemonLog)

	httptransport.SetProjectsFixtureMount(func(s *httptransport.Server, cfg config.Config, icons *icon.Registry) {
		attachProjectsOps(s, cfg, icons)
	})
}
