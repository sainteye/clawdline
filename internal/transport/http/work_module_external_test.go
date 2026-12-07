package http_test

import (
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func init() {
	httptransport.RegisterTestWorkModule(mountWorkModule)
}

func mountWorkModule(server *httptransport.Server, dir string) {
	service := workv2.New(dir)
	service.BindRuntime(server.WorkRuntime())
	httptransport.WithWorkV2Hooks(service.TransportHooks())(server)
	httptransport.WithRouteModule(service)(server)
	httptransport.WithCapacityArea("board", service.BoardCapacityMeasures)(server)
}
