package daemonports

import (
	"context"

	"github.com/sainteye/clawdline/internal/contract"
)

// UpdateCheckerPort checks the hosted BUILD.json fallback without
// internal/transport/http importing internal/adapters/updatecheck.
type UpdateCheckerPort interface {
	Refresh(ctx context.Context)
	Run(ctx context.Context)
	Status() contract.UpdateStatus
}

// UpdateCheckerFactory constructs an UpdateCheckerPort for a given web root.
type UpdateCheckerFactory func(webRoot string) UpdateCheckerPort
