package browserbridge

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
)

func waitForPollWake(ctx context.Context, wake <-chan struct{}, wait time.Duration) {
	endWait := apiperformance.BeginLongPollWait(ctx)
	timer := time.NewTimer(wait)
	select {
	case <-wake:
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()
	endWait()
}
