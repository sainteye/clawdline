package dispatchsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

type dispatchBeat interface {
	ChildLinger() time.Duration
	CloseChild(r brokerstate.Record, present bool) []ledger.Effect
	GatherMilestoneObligations(ctx context.Context, from string, items []string) outboxsvc.MilestoneObligations
	LingerFor(r brokerstate.Record, now time.Time) (ledger.Linger, bool)
	PreserveBotWork(ctx context.Context, r brokerstate.Record) (*brokerstate.WorkPreservation, error)
}
