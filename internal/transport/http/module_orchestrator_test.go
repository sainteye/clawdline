package http_test

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func init() {
	httptransport.MakeOrchestratorTestBroker = func(s *httptransport.Server, cfg config.Config) *orchestrator.Broker {
		s.BindSquadRuntime(&squadhttp.Core{Store: s.Store(), PlaceList: s.ListedPlaces})
		svc := orchestratorhttp.New(orchestratorhttp.Runtime{OrchestratorHostPorts: s.OrchestratorHostPorts()})
		return svc.NewBroker(s.Store(), cfg.Dir, cfg.Port, s.BindOrchestratorPorts)
	}
	httptransport.OrchestratorTestSettings = func(dir string) orchestrator.SettingsPolicyPort {
		return orchestratorhttp.SettingsPort{StateDir: dir}
	}
	httptransport.OrchestratorTestProcesses = orchestratorhttp.ProcessPort{}
	httptransport.OrchestratorTestTaskRow = func(ctx context.Context, s *httptransport.Server, r orchestrator.Record) contract.BrokerTask {
		return orchestratorhttp.New(orchestratorhttp.Runtime{Broker: s.OrchestratorBroker()}).TaskRow(ctx, r)
	}
	httptransport.BuildOrchestratorTestModule = func(s *httptransport.Server, cfg config.Config) httptransport.RouteModule {
		orch := orchestratorhttp.New(orchestratorhttp.Runtime{
			OrchestratorHostPorts: s.OrchestratorHostPorts(),
			Broker:                s.OrchestratorBroker(), Store: s.Store(), StateDir: cfg.Dir,
			StartedAt: httptransport.OrchestratorStartedAt(), Runs: s.OrchestratorRuns(),
			Reading: s.Reading, FreshReading: s.OrchestratorFreshReading,
			SessionSubroute: s.ServeOrchestratorSessionSubroute, NameHandoff: s.NameOrchestratorHandoff,
			OpenMachineSession: s.OpenMachineSession, TreeBytes: gocache.TreeBytes,
		})
		httptransport.WithOrchestratorHooks(orch.TransportHooks())(s)
		httptransport.WithHealthHook(orch.PopulateHealth)(s)
		httptransport.WithCapacityArea("broker", orch.BrokerCapacityMeasures)(s)
		httptransport.WithCapacityArea("resources", orch.ResourcesCapacityMeasures)(s)
		return orch
	}
}
