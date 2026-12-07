package http

import (
	"net/http"
	"strings"
	"sync"
)

var configureTestWorkModule func(*Server, string)

var testRoutePolicies = sync.OnceValue(func() *routePolicyTable {
	s := &Server{}
	bindTestWorkModule(s)
	mountOrchestratorTest(s)
	return buildRoutePolicyTable(s.routeTable())
})

// RegisterTestWorkModule connects the transport integration fixtures to the
// daemon's work module without introducing a production package cycle.
func RegisterTestWorkModule(configure func(*Server, string)) {
	configureTestWorkModule = configure
}

func bindTestWorkModule(s *Server) {
	configureTestWorkModule(s, s.cfg.Dir)
}

func (s *Server) testWorkRoute(w http.ResponseWriter, r *http.Request) {
	path := routePath(r)
	for _, module := range s.workModulesForTest() {
		for _, spec := range module.Routes() {
			if path == spec.Pattern || strings.HasSuffix(spec.Pattern, "/") && strings.HasPrefix(path, spec.Pattern) {
				spec.Handle(w, r)
				return
			}
		}
	}
	writeNoSuchRoute(w, r)
}

func (s *Server) workModulesForTest() []RouteModule {
	if s.ext == nil {
		return nil
	}
	return s.ext.modules
}
