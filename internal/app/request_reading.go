package app

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// requestReading holds one Fresh reading taken for a single HTTP write request
// so its admission, shell gate, preflight (e.g. codegraph guidance) and action
// resolve the target from that same scan instead of running 2-4 consecutive
// full machine scans. Callers that explicitly wait and must re-observe the
// machine use WithoutRequestReading.
type requestReading struct {
	inv session.Inventory
	at  time.Time
}

type requestReadingKey struct{}

// WithRequestReading attaches a Fresh reading taken for this request so
// synchronous target lookups within the same request reuse it while it stays
// within InventoryTTL.
func WithRequestReading(ctx context.Context, inv session.Inventory) context.Context {
	at := inv.ObservedAt
	if at.IsZero() {
		at = time.Now()
	}
	return context.WithValue(ctx, requestReadingKey{}, &requestReading{inv: inv, at: at})
}

// WithoutRequestReading clears any request-scoped reading so a caller that
// waited (for example on a terminal lane or a newly launched shell) takes a
// brand-new Fresh scan.
func WithoutRequestReading(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestReadingKey{}, (*requestReading)(nil))
}

func useRequestReading(ctx context.Context) (session.Inventory, bool) {
	req, ok := ctx.Value(requestReadingKey{}).(*requestReading)
	if !ok || req == nil || time.Since(req.at) >= InventoryTTL {
		return session.Inventory{}, false
	}
	return req.inv, true
}

// read is a reading taken for this call. An action names a session and then
// acts on it, so a held reading could refuse a tab opened a second ago as
// absent, or type into one that has since gone.
func (a Actions) read(ctx context.Context) session.Inventory {
	if inv, ok := useTakenReading(ctx); ok {
		return inv
	}
	if inv, ok := useRequestReading(ctx); ok {
		return inv
	}
	if a.Reading != nil {
		return a.Reading.Fresh(ctx)
	}
	return a.Inventory.Read(ctx)
}

// FreshReading returns a reading taken for this request — reusing one already
// attached via WithRequestReading/WithTakenReading, or taking a new Fresh scan.
func (a Actions) FreshReading(ctx context.Context) session.Inventory {
	return a.read(ctx)
}
