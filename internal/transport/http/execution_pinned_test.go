package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// slowPane is a pane whose listing answers after delay — iTerm2's list Apple
// Event on a busy machine, which every pinned read used to wait behind.
type slowPane struct {
	*pane
	delay time.Duration
	asked atomic.Int32
}

func (p *slowPane) Inventory(ctx context.Context) (session.Inventory, error) {
	p.asked.Add(1)
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
	}
	inv, err := p.pane.Inventory(ctx)
	inv.Provenance = "tmux"
	return inv, err
}

func pinned(method, target, gen string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("X-Clawdline-Target-Machine", "mac_a")
	req.Header.Set("X-Clawdline-Execution-Generation", gen)
	return req
}
