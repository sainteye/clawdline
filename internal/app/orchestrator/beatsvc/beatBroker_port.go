package beatsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

type beatBroker interface {
	CollectAssistantReport(ctx context.Context, r brokerstate.Record) (bool, error)
	DrainRecoveredEffects(ctx context.Context, rd *brokerstate.Reading, adopted []ledger.Effect, unattended []ledger.Effect, workResultsOnly bool) int
	RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result
	TendAssistantReview(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) (bool, bool)
}
