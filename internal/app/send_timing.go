package app

import (
	"context"
	"time"
)

type sendTimingKey struct{}

// SendTiming records privacy-free stage durations for POST /v1/sessions/:id/send.
type SendTiming struct {
	Find       time.Duration
	Host       time.Duration
	TurnWait   time.Duration
	Images     time.Duration
	Write      time.Duration
	Backend    string
	ImageCount int
}

// WithSendTiming attaches a caller-owned timing struct to ctx.
func WithSendTiming(ctx context.Context, t *SendTiming) context.Context {
	if t == nil {
		return ctx
	}
	return context.WithValue(ctx, sendTimingKey{}, t)
}

func sendTimingOf(ctx context.Context) *SendTiming {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(sendTimingKey{}).(*SendTiming)
	return t
}

func (t *SendTiming) addFind(start time.Time, backend string) {
	if t == nil {
		return
	}
	t.Find += time.Since(start)
	if backend != "" {
		t.Backend = backend
	}
}

func (t *SendTiming) addHost(start time.Time) {
	if t != nil {
		t.Host += time.Since(start)
	}
}

func (t *SendTiming) addTurn(start time.Time) {
	if t != nil {
		t.TurnWait += time.Since(start)
	}
}

func (t *SendTiming) addImages(start time.Time, count int) {
	if t != nil {
		t.Images += time.Since(start)
		t.ImageCount = count
	}
}

func (t *SendTiming) addImagesDuration(d time.Duration) {
	if t != nil && d > 0 {
		t.Images += d
	}
}

func (t *SendTiming) addWrite(start time.Time) {
	if t != nil {
		t.Write += time.Since(start)
	}
}

func (t *SendTiming) addWriteDuration(d time.Duration) {
	if t != nil && d > 0 {
		t.Write += d
	}
}

func (t *SendTiming) addWriteMinusTurn(start time.Time, turnBefore time.Duration) {
	if t == nil {
		return
	}
	total := time.Since(start)
	nested := t.TurnWait - turnBefore
	if total > nested {
		t.Write += total - nested
	}
}

func (t *SendTiming) setImages(count int) {
	if t != nil {
		t.ImageCount = count
	}
}

func (t *SendTiming) turnWait() time.Duration {
	if t == nil {
		return 0
	}
	return t.TurnWait
}

func (t *SendTiming) setBackend(backend string) {
	if t != nil && t.Backend == "" {
		t.Backend = backend
	}
}
