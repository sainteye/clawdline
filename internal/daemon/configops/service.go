// Package configops serves machine configuration routes: integration opt-ins
// and the local dispatch policy.
package configops

import (
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// settingsRequestBodyLimit bounds one settings write, as the transport's own
// settings routes do.
const settingsRequestBodyLimit = capacity.DefaultModelsBodyBytes

// Options selects the module's state directory.
type Options struct {
	StateDir string
}

// Service owns the configuration HTTP routes.
type Service struct {
	stateDir string
}

// New constructs a standalone configuration module.
func New(opts Options) *Service {
	return &Service{stateDir: opts.StateDir}
}

func (s *Service) settingsFile() *nextconfig.File {
	return httptransport.SettingsFile(s.stateDir)
}
