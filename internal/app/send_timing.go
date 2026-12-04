package app

import (
	"context"
	"time"
)

type sendTimingKey struct{}

// SendTiming records privacy-free stage durations for POST /v1/sessions/:id/send.
type SendTiming struct {
	FindMS     int64
	HostMS     int64
	TurnWaitMS int64
	ImagesMS   int64
	WriteMS    int64
	Backend    string
	Images     int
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
	t.FindMS += time.Since(start).Milliseconds()
	if backend != "" {
		t.Backend = backend
	}
}

func (t *SendTiming) addHost(start time.Time) {
	if t != nil {
		t.HostMS += time.Since(start).Milliseconds()
	}
}

func (t *SendTiming) addTurn(start time.Time) {
	if t != nil {
		t.TurnWaitMS += time.Since(start).Milliseconds()
	}
}

func (t *SendTiming) addImages(start time.Time, count int) {
	if t != nil {
		t.ImagesMS += time.Since(start).Milliseconds()
		t.Images = count
	}
}

func (t *SendTiming) addWrite(start time.Time) {
	if t != nil {
		t.WriteMS += time.Since(start).Milliseconds()
	}
}

func (t *SendTiming) addWriteMinusTurn(start time.Time, turnBefore int64) {
	if t == nil {
		return
	}
	total := time.Since(start).Milliseconds()
	nested := t.TurnWaitMS - turnBefore
	if total > nested {
		t.WriteMS += total - nested
	}
}

func (t *SendTiming) setImages(count int) {
	if t != nil {
		t.Images = count
	}
}

func (t *SendTiming) turnWait() int64 {
	if t == nil {
		return 0
	}
	return t.TurnWaitMS
}

func (t *SendTiming) setBackend(backend string) {
	if t != nil && t.Backend == "" {
		t.Backend = backend
	}
}
