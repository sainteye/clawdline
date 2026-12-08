package cloud

import (
	"context"
	"errors"
	"sync"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// Fake is an in-memory Transport for tests without a live relay.
type Fake struct {
	requests chan Inbound

	mu                sync.Mutex
	published         []Outbound
	Fail              error
	FailIsChannelFull bool
	ChannelBytes      int
	FailRefusals      bool
}

// NewFake returns a fake with room for depth queued requests.
func NewFake(depth int) *Fake {
	if depth < 1 {
		depth = 1
	}
	return &Fake{requests: make(chan Inbound, depth)}
}

func (f *Fake) Deliver(in Inbound)       { f.requests <- in }
func (f *Fake) Close()                   { close(f.requests) }
func (f *Fake) Requests() <-chan Inbound { return f.requests }

func (f *Fake) Publish(_ context.Context, out Outbound) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil && (!out.Refusal || f.FailRefusals) {
		return f.Fail
	}
	f.published = append(f.published, out)
	return nil
}

func (f *Fake) ChannelFull(err error) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.FailIsChannelFull && err != nil && errors.Is(err, f.Fail)
}

func (f *Fake) ChannelByteLimit() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ChannelBytes > 0 {
		return f.ChannelBytes
	}
	return int(capacity.Default(capacity.CloudSpoolChannelBytes))
}

func (f *Fake) Published() []Outbound {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Outbound(nil), f.published...)
}
