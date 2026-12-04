package apiperformance

import (
	"math"
	"sort"
	"strings"
	"time"
)

const (
	// MaxSlowRows bounds retained recent slow finite request rows.
	MaxSlowRows = 200
	// SlowThresholdMS is the inclusive duration threshold (milliseconds) for
	// capturing an individual completed finite request in recent_slow.
	SlowThresholdMS int64 = 500
)

// SlowRequest is one completed non-stream request whose duration met or
// exceeded SlowThresholdMS. Only sanitized route shape and caller category are
// stored — never bodies, raw queries, headers, credentials or user text.
type SlowRequest struct {
	AtMS       int64   `json:"at_ms"`
	Route      string  `json:"route"`
	Caller     string  `json:"caller,omitempty"`
	Status     int     `json:"status"`
	DurationMS float64 `json:"duration_ms"`
	Cancelled  bool    `json:"cancelled,omitempty"`
}

// InflightRequest snapshots one currently running non-stream HTTP request so
// an owner can see which routes are stuck right now.
type InflightRequest struct {
	StartedAtMS int64  `json:"started_at_ms"`
	ElapsedMS   int64  `json:"elapsed_ms"`
	Route       string `json:"route"`
	Caller      string `json:"caller,omitempty"`
}

type activeEntry struct {
	startedMS int64
	route     string
	caller    string
	stream    bool
}

func sanitizeCaller(caller string) string {
	switch strings.TrimSpace(caller) {
	case "local", "orchestrator", "device", "device_readonly", "cloud", "task", "bot", "anonymous":
		return strings.TrimSpace(caller)
	default:
		return ""
	}
}

func roundTenths(ms float64) float64 {
	if ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) {
		return 0
	}
	return math.Round(ms*10) / 10
}

func (h *history) recordSlow(at int64, e event) {
	if e.opened || e.stream {
		return
	}
	ms := float64(e.duration) / float64(time.Millisecond)
	if ms < float64(SlowThresholdMS) {
		return
	}
	capRows := int(h.bound("slow_rows"))
	if capRows <= 0 {
		return
	}
	row := SlowRequest{
		AtMS:       at,
		Route:      e.route,
		Caller:     sanitizeCaller(e.caller),
		Status:     e.status,
		DurationMS: roundTenths(ms),
		Cancelled:  e.cancelled || e.status == 499,
	}
	h.Slow = append(h.Slow, row)
	if len(h.Slow) > capRows {
		h.Slow = append([]SlowRequest(nil), h.Slow[len(h.Slow)-capRows:]...)
	}
}

func (h *history) pruneSlow(now int64) {
	if len(h.Slow) == 0 {
		return
	}
	cutoff := now - h.bound("retention")*1000
	kept := h.Slow[:0]
	for _, row := range h.Slow {
		if row.AtMS >= cutoff {
			kept = append(kept, row)
		}
	}
	capRows := int(h.bound("slow_rows"))
	if capRows > 0 && len(kept) > capRows {
		kept = kept[len(kept)-capRows:]
	}
	if len(kept) == 0 {
		h.Slow = nil
		return
	}
	h.Slow = append([]SlowRequest(nil), kept...)
}

func (h *history) slowInWindow(startMS, untilMS int64) []SlowRequest {
	out := make([]SlowRequest, 0, len(h.Slow))
	for i := len(h.Slow) - 1; i >= 0; i-- {
		row := h.Slow[i]
		if row.AtMS >= startMS && row.AtMS <= untilMS {
			out = append(out, row)
		}
	}
	return out
}

func (r *Runtime) snapshotInflight(now int64) []InflightRequest {
	out := []InflightRequest{}
	limit := int(r.Limit("active"))
	if limit > len(r.activeMeta) {
		limit = len(r.activeMeta)
	}
	for i := 0; i < limit; i++ {
		entry := r.activeMeta[i].Load()
		if entry == nil || entry.stream {
			continue
		}
		elapsed := now - entry.startedMS
		if elapsed < 0 {
			elapsed = 0
		}
		out = append(out, InflightRequest{
			StartedAtMS: entry.startedMS,
			ElapsedMS:   elapsed,
			Route:       entry.route,
			Caller:      entry.caller,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ElapsedMS != out[j].ElapsedMS {
			return out[i].ElapsedMS > out[j].ElapsedMS
		}
		if out[i].StartedAtMS != out[j].StartedAtMS {
			return out[i].StartedAtMS < out[j].StartedAtMS
		}
		return out[i].Route < out[j].Route
	})
	return out
}
