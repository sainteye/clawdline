package beatsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

type beatBroker interface {
	Accept(ctx context.Context, id string, secret string) (brokerstate.Record, error)
	CollectAssistantReport(ctx context.Context, r brokerstate.Record) (bool, error)
	CollectRecoverableEffects(ctx context.Context) (adopted []ledger.Effect, unattended []ledger.Effect)
	Completions(ctx context.Context, all bool) ([]brokerstate.Completion, error)
	DrainRecoveredEffects(ctx context.Context, rd *brokerstate.Reading, adopted []ledger.Effect, unattended []ledger.Effect, workResultsOnly bool) int
	ReportFilesRoot() string
	RootChangedSink() func(context.Context, string) error
	RootClosedSink() func(context.Context, brokerstate.AssistantRootClosure) error
	RunRecorded(ctx context.Context, ids []int64) []brokerstate.EffectResult
	TendAssistantReview(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) (bool, bool)
}
