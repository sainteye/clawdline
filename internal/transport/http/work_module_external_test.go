package http_test

import (
	"context"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	workwire "github.com/sainteye/clawdline/internal/transport/http/workv2"
)

func init() {
	httptransport.RegisterTestWorkModule(configureWorkModule)
}

func configureWorkModule(server *httptransport.Server, dir string, runtime workv2.Runtime) (httptransport.RouteModule, httptransport.TestWorkCallbacks) {
	server.BindSquadRuntime(&squadhttp.Core{Store: server.Store(), PlaceList: server.ListedPlaces})
	service := workv2.New(dir)
	service.BindRuntime(runtime)
	httptransport.WithWorkV2Hooks(service.TransportHooks())(server)
	httptransport.WithCapacityArea("board", service.BoardCapacityMeasures)(server)
	httptransport.WithCapacityArea("work", service.WorkCapacityMeasures)(server)
	httptransport.WithCapacityArea("work_gate", service.WorkGateCapacityMeasures)(server)
	return service, httptransport.TestWorkCallbacks{
		Assign: func(ctx context.Context, id, actor string, version int64, mode, terminal, assistant, model string, file app.WorkV2Filer) (app.WorkV2View, error) {
			return service.Assign(ctx, id, actor, "", version, mode, terminal, assistant, model, "", file)
		},
		Remind:              service.Remind,
		SweepAutoClose:      service.SweepAutoClose,
		SweepChildReminders: service.SweepChildReminders,
		SweepRootReminders:  service.SweepRootReminders,
		ItemWire: func(catalog map[string]workwire.ProjectWire, view app.WorkV2View) workwire.ItemWire {
			return service.ItemWire(catalog, view)
		},
		ItemProjector: service.ItemProjector,
	}
}
