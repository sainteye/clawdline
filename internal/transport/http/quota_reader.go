package http

import (
	"os"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/limits"
)

var (
	limitsOnce   sync.Once
	limitsReader *limits.Reader
)

// fallbackQuotaReader returns a process-local reader without external CLI
// probes when a Server is constructed in tests without WithQuotaReader.
func fallbackQuotaReader() *limits.Reader {
	limitsOnce.Do(func() {
		home, _ := os.UserHomeDir()
		limitsReader = limits.NewReader(home, nil)
	})
	return limitsReader
}

// quotaReader returns this Server's configured plan-window reader (wired by
// internal/daemon via WithQuotaReader), falling back to a local reader in
// bare unit tests without mutating global state across servers.
func (s *Server) quotaReader() *limits.Reader {
	if s != nil && s.quotas != nil {
		return s.quotas
	}
	return fallbackQuotaReader()
}
