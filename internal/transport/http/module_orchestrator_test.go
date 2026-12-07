package http_test

import (
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func init() {
	httptransport.BuildOrchestratorTestModule = func(s *httptransport.Server, cfg config.Config) httptransport.RouteModule {
		orch := orchestratorhttp.New(orchestratorhttp.Runtime{
			Broker: s.OrchestratorBroker(), Store: s.Store(), StateDir: cfg.Dir,
			StartedAt: httptransport.OrchestratorStartedAt(), Runs: s.OrchestratorRuns(),
			TaskRow: s.BrokerTaskRow, Reading: s.Reading, FreshReading: s.OrchestratorFreshReading,
			SessionSubroute: s.ServeOrchestratorSessionSubroute, NameHandoff: s.NameOrchestratorHandoff,
			OpenMachineSession: s.OpenMachineSession, TreeBytes: gocache.TreeBytes,
		})
		httptransport.WithOrchestratorHooks(httptransport.OrchestratorHooks{
			OwnCrown: orchestratorhttp.OwnCrown, StartCoordinator: orch.StartCoordinator, PrepareWorkflow: orch.PrepareWorkflowForAudience,
			FillWorkflowInfo: orch.FillWorkflowInfo, WorkflowRetired: orch.WorkflowRetired, LowDiskSources: orch.LowDiskSources,
		})(s)
		httptransport.WithCapacityArea("broker", orch.BrokerCapacityMeasures)(s)
		httptransport.WithCapacityArea("resources", orch.ResourcesCapacityMeasures)(s)
		return orch
	}
}
