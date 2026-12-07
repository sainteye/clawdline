package brokerstate

import (
	"context"
)

type ledgerBroker interface {
	PublishAssistantWork(ctx context.Context, r Record)
	RunRecorded(context.Context, []int64) []EffectResult
}
