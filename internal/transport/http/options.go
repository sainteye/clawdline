package http

import (
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
)

// Option configures a Server at construction time so the composition root
// (internal/daemon) supplies concrete platform adapters without internal/transport/http
// importing them directly.
type Option func(*Server)

func WithAPIPerformanceStore(opener apiperformance.StoreOpener) Option {
	return func(s *Server) { s.apiPerfStore = opener }
}

func WithRefusalMetricsStore(opener refusalmetrics.StoreOpener) Option {
	return func(s *Server) { s.refusalMetricsStore = opener }
}
