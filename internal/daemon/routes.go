package daemon

import (
	"sort"

	browserhttp "github.com/sainteye/clawdline/internal/daemon/browser"
	computerhttp "github.com/sainteye/clawdline/internal/daemon/computer"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Routes returns the complete sorted route table served by a production daemon
// across the core HTTP transport and every vertical feature module.
func Routes() []httptransport.Route {
	out := make([]httptransport.Route, 0, 128)
	out = append(out, httptransport.Routes()...)
	out = append(out, browserhttp.StaticRoutes()...)
	out = append(out, computerhttp.StaticRoutes()...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pattern != out[j].Pattern {
			return out[i].Pattern < out[j].Pattern
		}
		return out[i].Method < out[j].Method
	})
	return out
}
