package http_test

import (
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon"
	"github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func mountBrowser(s *httptransport.Server, cfg config.Config) {
	b := browser.New(cfg)
	b.BindRuntime(browser.Runtime{Broker: s.BrowserBroker(), BotTarget: s.ResolveBrowserBotTarget, OwnerBot: s.BrowserOwnerBot})
	httptransport.WithRouteModule(b)(s)
	httptransport.WithBrowserService(b)(s)
	httptransport.WithCapacityArea("browser", b.CapacityMeasures)(s)
}

func TestBotBrowserUsesTheHostPathAndTheCLIRouteStillRefusesIt(t *testing.T) {
	httptransport.RunBotBrowserUsesTheHostPathAndTheCLIRouteStillRefusesIt(t, mountBrowser)
}

func TestBotBrowserRunsEndToEndThroughACPAndOwnedMCP(t *testing.T) {
	httptransport.RunBotBrowserRunsEndToEndThroughACPAndOwnedMCP(t, mountBrowser)
}

func TestBotChatBrowserPanelE2E(t *testing.T) {
	httptransport.RunBotChatBrowserPanelE2E(t, mountBrowser)
}

func TestBotNewSitePushOpensItsOwnChat(t *testing.T) {
	httptransport.RunBotNewSitePushOpensItsOwnChat(t, mountBrowser)
}

func TestRoutineAgainstIsolatedChrome(t *testing.T) {
	httptransport.RunRoutineAgainstIsolatedChrome(t, mountBrowser)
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
	projects := attachProjectsOps(s, cfg)
	httptransport.WithCapacityArea("memory", projects.MemoryCapacityMeasures)(s)
	httptransport.WithCapacityArea("projectsync", projects.ProjectSyncCapacityMeasures)(s)
	squads := squadhttp.New(squadhttp.Options{Core: s.SquadCore()})
	httptransport.WithCapacityArea("squad", squads.CapacityMeasures)(s)
	httptransport.WithCapacityArea("squadpackage", squads.PackageCapacityMeasures)(s)
	httptransport.WithComputerService(computer.New(computer.Options{StateDir: cfg.Dir}))(s)
}

func mountProjectsOps(s *httptransport.Server, cfg config.Config) {
	attachProjectsOps(s, cfg)
}

func attachProjectsOps(s *httptransport.Server, cfg config.Config) *projectsops.Service {
	module, err := projectsops.New(projectsops.Options{
		StateDir:  cfg.Dir,
		CodeGraph: daemon.NewCodeGraphFactory(cfg.Dir),
		OpsDocs:   daemon.NewOpsDocsFactory(),
	})
	if err != nil {
		panic(err)
	}
	module.BindRuntime(s.ProjectsOpsRuntime())
	httptransport.WithProjectsOpsService(module)(s)
	httptransport.WithRouteModule(module)(s)
	return module
}

func TestCodegraphGuidanceHTTPOnceCommandsReplaysAndConversationChange(t *testing.T) {
	httptransport.RunCodegraphGuidanceHTTPOnceCommandsReplaysAndConversationChange(t, mountProjectsOps)
}
