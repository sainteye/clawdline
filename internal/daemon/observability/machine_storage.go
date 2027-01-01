package observability

import (
	"context"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const reclaimSummaryLimit = 30 * time.Second

func reclaimSummaryAge() time.Duration {
	return min(reclaimSummaryLimit, time.Duration(httptransport.CapacityLimit(capacity.CacheReclaimSummary))*time.Second)
}

// Only these fixed codes can reach a paired device. A corrupted or newer
// producer's reason still contributes to the kept total, without leaking its
// arbitrary text (which could contain a path or identifier).
var machineReclaimReasons = map[string]bool{
	resourcesvc.WhyGrace: true, resourcesvc.WhyOwnerPresent: true,
	resourcesvc.WhyOwnerUnknown: true, resourcesvc.WhyPathNotOwned: true,
	resourcesvc.WhyUnreadable: true, resourcesvc.WhyNested: true,
	resourcesvc.WhyFiltered: true, resourcesvc.WhyPreserveFail: true,
	resourcesvc.WhyChanged: true, resourcesvc.WhyUnrecorded: true,
	resourcesvc.WhyRemoveFailed: true,
}

var machineReclaimFailures = map[string]bool{
	resourcesvc.WhyUnreadable: true, resourcesvc.WhyPreserveFail: true,
	resourcesvc.WhyUnrecorded: true, resourcesvc.WhyRemoveFailed: true,
}

// machineReclaimCounts accepts grouped SQL counts, never individual rows.
func machineReclaimCounts(rows []proposalstore.ReclaimCount, at int64) contract.MachineReclaimSummary {
	out := contract.MachineReclaimSummary{Known: true, At: at, Reasons: []contract.MachineReclaimReason{}}
	for _, row := range rows {
		switch row.Outcome {
		case resourcesvc.ReclaimKept:
			out.Kept += row.Count
			if machineReclaimFailures[row.Reason] {
				out.Failures += row.Count
			}
			if machineReclaimReasons[row.Reason] {
				out.Reasons = append(out.Reasons, contract.MachineReclaimReason{
					Code: contract.MachineReclaimReasonCode(row.Reason), Count: row.Count, MeasuredBytes: row.Bytes,
				})
			}
		case "removing":
			out.Removing += row.Count
		}
	}
	sort.Slice(out.Reasons, func(i, j int) bool {
		if out.Reasons[i].Count == out.Reasons[j].Count {
			return out.Reasons[i].Code < out.Reasons[j].Code
		}
		return out.Reasons[i].Count > out.Reasons[j].Count
	})
	return out
}

// machineReclaimSummary holds grouped decisions for the registered age. One
// dashboard polling every three seconds causes at most one SQL aggregation per
// cache interval, including when the store read fails.
func (s *Service) machineReclaimSummary(ctx context.Context) contract.MachineReclaimSummary {
	s.reclaimSummaryMu.Lock()
	defer s.reclaimSummaryMu.Unlock()
	now := time.Now()
	if s.reclaimSummaryAt.IsZero() || now.Sub(s.reclaimSummaryAt) >= reclaimSummaryAge() {
		s.reclaimSummaryAt = now
		s.reclaimSummary = contract.MachineReclaimSummary{At: now.Unix(), Reasons: []contract.MachineReclaimReason{}}
		if st := s.store(); st != nil {
			if rows, err := proposalstore.NewHandover(st.DB()).ReclaimCounts(ctx); err == nil {
				s.reclaimSummary = machineReclaimCounts(rows, now.Unix())
			}
		}
	}
	out := s.reclaimSummary
	if b := s.broker(); b != nil && b.Maintenance != nil {
		if last := b.Maintenance.LastReclaim(); last != nil {
			out.LastSweepAt = last.At.Unix()
			out.Deferred = int64(last.Deferred)
		}
	}
	return out
}

// ReclaimSummaryReading is the cache.reclaim_summary capacity row: the age of
// the grouped reclaim reading, dropped once it outlives its registered age.
func (s *Service) ReclaimSummaryReading() capacity.Reading {
	s.reclaimSummaryMu.Lock()
	defer s.reclaimSummaryMu.Unlock()
	if s.reclaimSummaryAt.IsZero() {
		return capacity.Reading{Known: true, Note: "no grouped reclaim reading yet"}
	}
	if time.Since(s.reclaimSummaryAt) >= reclaimSummaryAge() {
		s.reclaimSummaryAt = time.Time{}
		s.reclaimSummary = contract.MachineReclaimSummary{}
		return capacity.Reading{Known: true, Note: "expired grouped reclaim reading"}
	}
	return capacity.Reading{Known: true, Used: int64(time.Since(s.reclaimSummaryAt) / time.Second)}
}
