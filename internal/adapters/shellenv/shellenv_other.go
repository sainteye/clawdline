//go:build !darwin && !linux

package shellenv

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
)

func (r *Resolver) load(_ context.Context, previous sample) sample {
	if !previous.at.IsZero() {
		return previous
	}
	return sample{probe: probe{state: ports.BotShellUnsupported}, at: time.Now()}
}
