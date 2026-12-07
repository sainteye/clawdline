// Package observability serves the daemon's owner-local API performance and
// refusal statistics routes.
package observability

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime supplies the live recorders owned by the transport's route statistics.
type Runtime struct {
	Performance func() *apiperformance.Runtime
	Refusals    func() *refusalmetrics.Runtime
}

// Service owns the observability HTTP handlers.
type Service struct {
	dir     string
	runtime Runtime
}

var _ httptransport.RouteModule = (*Service)(nil)

// New constructs an observability service for the daemon state directory.
func New(dir string) *Service { return &Service{dir: dir} }

// BindRuntime attaches the live recorders before the daemon serves requests.
func (s *Service) BindRuntime(runtime Runtime) { s.runtime = runtime }

// Routes returns the observability routes and their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/api-performance"}, Handle: s.apiPerformanceRoute, Policy: httptransport.PolicyNoStore},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/refusal-stats"}, Handle: s.refusalStatsRoute, Policy: httptransport.PolicyNoStore},
	}
}

// StaticRoutes supplies the observability route inventory for contract generation.
func StaticRoutes() []httptransport.Route {
	var s *Service
	specs := s.Routes()
	routes := make([]httptransport.Route, 0, len(specs))
	for _, spec := range specs {
		routes = append(routes, spec.Route)
	}
	return routes
}

func (s *Service) performance() *apiperformance.Runtime {
	if s.runtime.Performance == nil {
		return nil
	}
	return s.runtime.Performance()
}

func (s *Service) refusals() *refusalmetrics.Runtime {
	if s.runtime.Refusals == nil {
		return nil
	}
	return s.runtime.Refusals()
}

func (s *Service) refuse(w http.ResponseWriter, status int, code, en, zh string) {
	if httptransport.ProductLanguage(s.dir) == "zh-Hant" {
		en = zh
	}
	httptransport.WriteRawRefusal(w, status, code, en)
}

func readerAllowed(r *http.Request) bool {
	v := httptransport.AccessOf(r).Verdict()
	return v.Allowed && v.Caps.Has(auth.Read)
}
