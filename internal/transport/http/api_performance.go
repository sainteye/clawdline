package http

import (
	"context"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
)

// StartAPIPerformance starts owner-local observation without blocking startup
// on storage. Nothing in this runtime is handed to health upload or Cloud.
func (s *Server) StartAPIPerformance(ctx context.Context) func() {
	rt := apiperformance.New(apiperformance.Options{Dir: s.cfg.Dir, Build: s.version,
		Limit:     func(name string) int64 { return CapacityLimit("diagnostics.api_" + name) },
		OpenStore: s.apiPerfStore})
	s.routeStatsTable().performance.Store(rt)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			deadline, cancel := context.WithTimeout(context.Background(), apiperformance.MaxQuerySeconds*time.Second)
			defer cancel()
			_ = rt.Close(deadline)
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-rt.Done():
		}
	}()
	return stop
}

// APIPerformanceRuntime returns the live API performance recorder, if started.
func (s *Server) APIPerformanceRuntime() *apiperformance.Runtime {
	return s.routeStatsTable().performance.Load()
}
