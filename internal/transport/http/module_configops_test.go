package http_test

import (
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func mountConfigOps(s *httptransport.Server, cfg config.Config) {
	service := configops.New(configops.Options{StateDir: cfg.Dir, SkillMenu: daemon.NewSkillMenuAdapter()})
	service.BindRuntime(configops.Runtime{
		Store:              s.Store(),
		FindSession:        s.FindSession,
		FindSessionForRead: s.FindSessionForRead,
		LiveRootSession:    s.LiveRootSession,
		AdmitPinnedTarget:  s.AdmitPinnedTarget,
		SessionGeneration:  s.SessionGenerationForPush,
		ExecutionMachine:   s.ExecutionMachine,
		BotPushMachine:     s.BotPushMachine,
		CloudPushClient:    s.CloudPushClient,
		Audit:              s.Audit,
		DiscoverModels:     s.DiscoverModels,
		SquadCatalog:       s.SquadCore().Catalog,
	})
	httptransport.WithRouteModule(service)(s)
	httptransport.WithConfigOps(service.Hooks())(s)
	httptransport.WithCapacityArea("toollibrary", service.ToolLibraryCapacityMeasures)(s)
}

func TestToolLibraryBrowserFixture(t *testing.T) {
	httptransport.RunToolLibraryBrowserFixture(t, mountConfigOps)
}

func TestRoutePolicyMatrix(t *testing.T) {
	s := &httptransport.Server{}
	httptransport.WithRouteModule(configops.New(configops.Options{}))(s)
	httptransport.WithRouteModule(squadhttp.New(squadhttp.Options{}))(s)
	httptransport.RunRoutePolicyMatrix(t, s)
}

func TestSessionWritesAndReadsAvoidDuplicateScans(t *testing.T) {
	httptransport.RunSessionWritesAndReadsAvoidDuplicateScans(t, mountConfigOps)
}

func TestObserveWaitingPushesModelCapacityWithIndependentPreference(t *testing.T) {
	httptransport.RunObserveWaitingPushesModelCapacityWithIndependentPreference(t, mountConfigOps)
}

func TestStartWaitingPushesAStandingQuestionOnce(t *testing.T) {
	httptransport.RunStartWaitingPushesAStandingQuestionOnce(t, mountConfigOps)
}
