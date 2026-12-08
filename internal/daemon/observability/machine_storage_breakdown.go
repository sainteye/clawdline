package observability

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const (
	// StorageBreakdownRefreshSecondsLimit is the background coalesced refresh
	// cadence for /v1/machine/storage/breakdown: 30 minutes.
	StorageBreakdownRefreshSecondsLimit = 30 * 60
	// StorageBreakdownDebounceSecondsLimit is the minimum interval between
	// manual refresh scans so repeated clicks coalesce without a scan storm.
	StorageBreakdownDebounceSecondsLimit = 10
)

type storageBreakdownState struct {
	mu           sync.Mutex
	running      bool
	known        bool
	measuredAt   time.Time
	totalBytes   int64
	isLowerBound bool
	buckets      []contract.MachineStorageBucket
	scanCount    int
}

// machineStorageBreakdownRoute serves GET /v1/machine/storage/breakdown from
// the coalesced in-memory cache so dashboard reads complete in <50ms without
// blocking on disk walks. Pass ?refresh=1 to request a debounced background scan.
func (s *Service) machineStorageBreakdownRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The storage breakdown is read with GET.")
		return
	}
	if r.Method == http.MethodGet {
		wantRefresh := r.URL.Query().Get("refresh") == "1"
		s.maybeStartStorageBreakdownScan(wantRefresh)
	}
	out := s.snapshotStorageBreakdown(r.Context())
	httptransport.WriteJSON(w, out)
}

func (s *Service) maybeStartStorageBreakdownScan(force bool) bool {
	if s.dir == "" {
		return false
	}
	now := time.Now()
	s.storageBreakdown.mu.Lock()
	if s.storageBreakdown.running {
		s.storageBreakdown.mu.Unlock()
		return false
	}
	refreshEvery := time.Duration(StorageBreakdownRefreshSecondsLimit) * time.Second
	debounce := time.Duration(StorageBreakdownDebounceSecondsLimit) * time.Second
	due := !s.storageBreakdown.known || now.Sub(s.storageBreakdown.measuredAt) >= refreshEvery
	if force && s.storageBreakdown.known && now.Sub(s.storageBreakdown.measuredAt) >= debounce {
		due = true
	}
	if !due {
		s.storageBreakdown.mu.Unlock()
		return false
	}
	s.storageBreakdown.running = true
	s.storageBreakdown.scanCount++
	s.storageBreakdown.mu.Unlock()

	stateDir := s.dir
	go func() {
		totalBudget := time.Duration(resourcesvc.StorageBreakdownCategoryCount()*brokerstate.StorageBreakdownCategorySecondsLimit+5) * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), totalBudget)
		defer cancel()
		buckets, total, lower := brokerstate.ScanStorageBreakdown(ctx, stateDir, resourcefs.DevStorageSize)
		canceled := ctx.Err() != nil
		s.storageBreakdown.mu.Lock()
		if !canceled || !s.storageBreakdown.known {
			s.storageBreakdown.buckets = buckets
			s.storageBreakdown.totalBytes = total
			s.storageBreakdown.isLowerBound = lower || canceled
			if !canceled {
				s.storageBreakdown.measuredAt = time.Now()
				s.storageBreakdown.known = true
			}
		}
		s.storageBreakdown.running = false
		s.storageBreakdown.mu.Unlock()
	}()
	return true
}

func (s *Service) snapshotStorageBreakdown(ctx context.Context) contract.MachineStorageBreakdown {
	s.storageBreakdown.mu.Lock()
	buckets := make([]contract.MachineStorageBucket, len(s.storageBreakdown.buckets))
	copy(buckets, s.storageBreakdown.buckets)
	known := s.storageBreakdown.known
	refreshing := s.storageBreakdown.running
	measuredAt := int64(0)
	if !s.storageBreakdown.measuredAt.IsZero() {
		measuredAt = s.storageBreakdown.measuredAt.Unix()
	}
	total := s.storageBreakdown.totalBytes
	lower := s.storageBreakdown.isLowerBound
	s.storageBreakdown.mu.Unlock()

	return contract.MachineStorageBreakdown{
		Known:        known,
		Refreshing:   refreshing,
		MeasuredAt:   measuredAt,
		TotalBytes:   total,
		IsLowerBound: lower,
		Disk:         s.machineDiskSummary(),
		Reclaim:      s.machineReclaimSummary(ctx),
		Buckets:      buckets,
	}
}
