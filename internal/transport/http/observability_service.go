package http

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/healthjournal"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
)

// ObservabilityService is the daemon's diagnostics module
// (internal/daemon/observability): it owns the update check and the
// connection-health state that the CLI and the core transport still reach
// through Server.
type ObservabilityService interface {
	SetConnectionHealth(*connectionhealth.Runtime)
	ConnectionHealth() *connectionhealth.Runtime
	SetConnectionHealthStore(*healthjournal.Store, error, bool)
	SetConnectionHealthUpload(func() healthupload.Status)
	ConnectionHealthCapacityMeasures() map[string]func() capacity.Reading
	ReleaseUpdater() *updater.Daemon
	RunUpdateCheck(context.Context)
}

// WithObservabilityService attaches the diagnostics module so Server can
// delegate the connection-health setters and the release updater to it.
func WithObservabilityService(svc ObservabilityService) Option {
	return func(s *Server) {
		if svc != nil {
			s.ensureExt().observability = svc
		}
	}
}

func (s *Server) observabilityService() ObservabilityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.observability
}

// SetConnectionHealth hands the per-boot connection-health runtime to the
// observability module. Without one it is dropped: monitoring is off.
func (s *Server) SetConnectionHealth(rt *connectionhealth.Runtime) {
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealth(rt)
	}
}

// ConnectionHealth is the runtime SetConnectionHealth installed, or nil.
func (s *Server) ConnectionHealth() *connectionhealth.Runtime {
	if obs := s.observabilityService(); obs != nil {
		return obs.ConnectionHealth()
	}
	return nil
}

// SetConnectionHealthStore records the outcome of opening the durable store.
func (s *Server) SetConnectionHealthStore(st *healthjournal.Store, err error, opening bool) {
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealthStore(st, err, opening)
	}
}

// SetConnectionHealthUpload hands over the health uploader's status reader.
func (s *Server) SetConnectionHealthUpload(status func() healthupload.Status) {
	if obs := s.observabilityService(); obs != nil {
		obs.SetConnectionHealthUpload(status)
	}
}

// ReleaseUpdater is the release updater on a release install, or nil.
func (s *Server) ReleaseUpdater() *updater.Daemon {
	if obs := s.observabilityService(); obs != nil {
		return obs.ReleaseUpdater()
	}
	return nil
}
