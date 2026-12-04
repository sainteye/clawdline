package apiperformance

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxSlowRows bounds retained recent slow finite request rows.
	MaxSlowRows = 200
	// MaxSlowDetailBytes bounds the optional sanitized stage-timing summary on a slow row.
	MaxSlowDetailBytes = 160
	// SlowThresholdMS is the inclusive duration threshold (milliseconds) for
	// capturing an individual completed finite request in recent_slow.
	SlowThresholdMS int64 = 500
)

type observedOpKey struct{}

// WithObservedOperation tags ctx with the current HTTP request's Operation so
// Query's inflight snapshot excludes the observer request itself and long-poll
// handlers can mark expected idle waits via BeginLongPollWait.
func WithObservedOperation(ctx context.Context, op *Operation) context.Context {
	if op == nil {
		return ctx
	}
	return context.WithValue(ctx, observedOpKey{}, op)
}

func excludedSlotFromContext(ctx context.Context) int {
	if ctx == nil {
		return -1
	}
	if op, ok := ctx.Value(observedOpKey{}).(*Operation); ok && op != nil && op.slot >= 0 {
		return op.slot
	}
	return -1
}

// BeginLongPollWait pauses slow/stuck accounting while a long-poll handler is
// intentionally idle waiting for a wake signal or timeout. Call the returned
// function immediately after the wait ends so post-wake work is still measured.
func BeginLongPollWait(ctx context.Context) func() {
	if ctx == nil {
		return func() {}
	}
	if op, ok := ctx.Value(observedOpKey{}).(*Operation); ok && op != nil {
		return op.BeginWait()
	}
	return func() {}
}

// SetCaller records the sanitized caller category for inflight inspection and
// slow-request logging. Must be called from the request's owning goroutine.
func (o *Operation) SetCaller(caller string) {
	if o == nil || o.finished {
		return
	}
	o.caller = sanitizeCaller(caller)
	o.publishMeta()
}

// SetDetail attaches a sanitized, privacy-free stage timing summary (e.g.
// "repo=2ms ledger=15ms rows=820ms") for slow-request inspection. Must be
// called from the request's owning goroutine.
func (o *Operation) SetDetail(detail string) {
	if o == nil || o.finished {
		return
	}
	o.detail = sanitizeDetail(detail, int(o.runtime.Limit("slow_detail_bytes")))
}

// BeginWait marks an expected idle long-poll wait so the waiting period is not
// reported as a stuck in-flight call or counted as slow server work. The
// returned function must be called on the request's owning goroutine as soon
// as the wait ends (before post-wake work). Nested calls keep waiting active
// until the outermost closer runs without double-counting overlap.
func (o *Operation) BeginWait() func() {
	if o == nil || o.finished {
		return func() {}
	}
	o.waitDepth++
	if o.waitDepth == 1 {
		o.waitStart = time.Now()
		o.publishMeta()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if o.waitDepth <= 0 {
				return
			}
			o.waitDepth--
			if o.waitDepth == 0 {
				o.waitNanos += time.Since(o.waitStart).Nanoseconds()
				o.waitStart = time.Time{}
				if !o.finished {
					o.publishMeta()
				}
			}
		})
	}
}

func (o *Operation) publishMeta() {
	if o.slot >= 0 {
		o.runtime.activeMeta[o.slot].Store(&activeEntry{
			startedMS: o.start.UnixMilli(),
			waitNanos: o.waitNanos,
			route:     o.route,
			caller:    o.caller,
			stream:    o.stream,
			waiting:   o.waitDepth > 0,
		})
	}
}

// SlowRequest is one completed non-stream request whose duration met or
// exceeded SlowThresholdMS. Only sanitized route shape and caller category are
// stored — never bodies, raw queries, headers, credentials or user text.
type SlowRequest struct {
	AtMS       int64   `json:"at_ms"`
	Route      string  `json:"route"`
	Caller     string  `json:"caller,omitempty"`
	Detail     string  `json:"detail,omitempty"`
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
	waitNanos int64
	route     string
	caller    string
	stream    bool
	waiting   bool
}

func sanitizeCaller(caller string) string {
	switch strings.TrimSpace(caller) {
	case "local", "orchestrator", "device", "device_readonly", "cloud", "task", "anonymous":
		return strings.TrimSpace(caller)
	default:
		return ""
	}
}

func isAllowedDetailByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '=' || b == '.' || b == ',' || b == ':' || b == '-' || b == ' '
}

func sanitizeDetail(detail string, maxBytes int) string {
	detail = strings.TrimSpace(detail)
	if detail == "" || maxBytes <= 0 {
		return ""
	}
	if maxBytes > MaxSlowDetailBytes {
		maxBytes = MaxSlowDetailBytes
	}
	var b strings.Builder
	b.Grow(min(len(detail), maxBytes))
	prevSpace := false
	for i := 0; i < len(detail) && b.Len() < maxBytes; i++ {
		ch := detail[i]
		if !isAllowedDetailByte(ch) {
			continue
		}
		if ch == ' ' {
			if prevSpace || b.Len() == 0 {
				continue
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
		b.WriteByte(ch)
	}
	return strings.TrimSpace(b.String())
}

func isValidDetail(detail string) bool {
	if len(detail) > MaxSlowDetailBytes {
		return false
	}
	for i := 0; i < len(detail); i++ {
		if !isAllowedDetailByte(detail[i]) {
			return false
		}
	}
	return true
}

func roundTenths(ms float64) float64 {
	if ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) {
		return 0
	}
	return math.Round(ms*10) / 10
}

func (h *history) recordSlow(at int64, e event, rawRoute string) {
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
	route := rawRoute
	if route == "" {
		route = e.route
	}
	row := SlowRequest{
		AtMS:       at,
		Route:      route,
		Caller:     sanitizeCaller(e.caller),
		Detail:     sanitizeDetail(e.detail, int(h.bound("slow_detail_bytes"))),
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
	capRows := int(h.bound("slow_rows"))
	needsPrune := capRows > 0 && len(h.Slow) > capRows
	if !needsPrune {
		for i := range h.Slow {
			if h.Slow[i].AtMS < cutoff {
				needsPrune = true
				break
			}
		}
	}
	if !needsPrune {
		return
	}
	n := 0
	for i := range h.Slow {
		if h.Slow[i].AtMS >= cutoff {
			if n != i {
				h.Slow[n] = h.Slow[i]
			}
			n++
		}
	}
	if capRows > 0 && n > capRows {
		drop := n - capRows
		copy(h.Slow, h.Slow[drop:n])
		n = capRows
	}
	for i := n; i < len(h.Slow); i++ {
		h.Slow[i] = SlowRequest{}
	}
	if n == 0 {
		h.Slow = nil
		return
	}
	h.Slow = h.Slow[:n]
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

func (r *Runtime) snapshotInflight(now int64, excludeSlot int) []InflightRequest {
	out := []InflightRequest{}
	limit := int(r.Limit("active"))
	if limit > len(r.activeMeta) {
		limit = len(r.activeMeta)
	}
	for i := 0; i < limit; i++ {
		if i == excludeSlot {
			continue
		}
		entry := r.activeMeta[i].Load()
		if entry == nil || entry.stream || entry.waiting {
			continue
		}
		elapsed := now - entry.startedMS - (entry.waitNanos / int64(time.Millisecond))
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
