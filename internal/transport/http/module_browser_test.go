package http_test

import (
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/configops"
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
	comp := computer.New(computer.Options{StateDir: cfg.Dir})
	httptransport.WithComputerService(comp)(s)
	httptransport.WithCapacityArea("computer", comp.CapacityMeasures)(s)
	squad := squadhttp.New(squadhttp.Options{Core: s.SquadCore()})
	httptransport.WithCapacityArea("squad", squad.CapacityMeasures)(s)
	httptransport.WithCapacityArea("squadpackage", squad.PackageCapacityMeasures)(s)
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
