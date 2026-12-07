package daemon

import (
	"sort"

	browserhttp "github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	computerhttp "github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/observability"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/daemon/projectassistants"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	scheduleshttp "github.com/sainteye/clawdline/internal/daemon/schedules"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	"github.com/sainteye/clawdline/internal/daemon/voicecopilot"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Routes returns the complete sorted route table served by a production daemon
// across the core HTTP transport and every vertical feature module.
func Routes() []httptransport.Route {
	out := make([]httptransport.Route, 0, 128)
	out = append(out, httptransport.Routes()...)
	out = append(out, browserhttp.StaticRoutes()...)
	out = append(out, computerhttp.StaticRoutes()...)
	out = append(out, observability.StaticRoutes()...)
	out = append(out, orchestratorhttp.StaticRoutes()...)
	out = append(out, projectassistants.StaticRoutes()...)
	out = append(out, scheduleshttp.StaticRoutes()...)
	out = append(out, sessions.StaticRoutes()...)
	out = append(out, sessionfeatures.StaticRoutes()...)
	out = append(out, squadhttp.StaticRoutes()...)
	out = append(out, voicecopilot.StaticRoutes()...)
	out = append(out, projectsops.StaticRoutes()...)
	out = append(out, configops.StaticRoutes()...)
	out = append(out, cloudhttp.StaticRoutes()...)
	out = append(out, workv2.StaticRoutes()...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pattern != out[j].Pattern {
			return out[i].Pattern < out[j].Pattern
		}
		return out[i].Method < out[j].Method
	})
	return out
}
