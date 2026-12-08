package brokerstate

import (
	"context"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

type ledgerBroker interface {
	PublishAssistantWork(ctx context.Context, r Record)
	RunRecorded(context.Context, []int64) []outboxsvc.Result
}
