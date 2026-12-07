package http

import (
	"time"
)

type writeStageTiming struct {
	body    time.Duration
	receipt time.Duration
}

// SessionWriteTiming is shared with the Sessions module while receipts and
// slow-request attribution are written by the transport.
type SessionWriteTiming = writeStageTiming

func (t *writeStageTiming) AddBody(d time.Duration) { t.body += d }

func (t *writeStageTiming) Body() time.Duration { return t.body }

func (t *writeStageTiming) Receipt() time.Duration { return t.receipt }
