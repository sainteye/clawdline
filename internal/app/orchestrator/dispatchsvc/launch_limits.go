package dispatchsvc

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

func (b *Service) screenReadEvery() time.Duration {
	if b.ScreenReadEvery > 0 {
		return b.ScreenReadEvery
	}
	return brokerstate.DefaultScreenReadEvery
}

func (b *Service) maxChildren() int {
	if b.MaxChildren > 0 {
		return b.MaxChildren
	}
	return 5
}

func (b *Service) MachineChildren() int { return b.maxChildren() * 4 }
