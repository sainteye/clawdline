package http

import (
	"os"
	"sync"
	"sync/atomic"

	"github.com/sainteye/clawdline/internal/adapters/limits"
)

var (
	limitsOnce         sync.Once
	limitsReader       *limits.Reader
	defaultQuotaReader atomic.Pointer[limits.Reader]
)

// SetDefaultQuotaReader installs the daemon's shared plan-window reader (wired
// with provider probes by internal/daemon) for package-level callers.
func SetDefaultQuotaReader(r *limits.Reader) {
	defaultQuotaReader.Store(r)
}

// quotaReader is the one plan-window reader: a session's `/info` and the
// assistants route read the same five-second reading of each account.
func quotaReader() *limits.Reader {
	if r := defaultQuotaReader.Load(); r != nil {
		return r
	}
	limitsOnce.Do(func() {
		home, _ := os.UserHomeDir()
		limitsReader = limits.NewReader(home, nil)
	})
	return limitsReader
}

func (s *Server) quotaReader() *limits.Reader {
	if s != nil && s.quotas != nil {
		return s.quotas
	}
	return quotaReader()
}
