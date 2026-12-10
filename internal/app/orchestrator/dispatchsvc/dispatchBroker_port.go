package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type dispatchBroker interface {
	PublishAssistantWork(ctx context.Context, r brokerstate.Record)
	BatchFinishedEffects(tx ports.BrokerTaskTx, finished brokerstate.Record) ([]ledger.Effect, error)
	CallbackResourcePresence(r brokerstate.Record) string
	CheckAssistantRequest(ctx context.Context, q projectassistant.WorkRequest) (botsvc.AssistantCurrent, error)
	ParentRootAssignment(ctx context.Context, row session.Session) string
	PrepareCallbackResources(ctx context.Context, r brokerstate.Record) (brokerstate.Record, error)
	ResourceService() *resourcesvc.Service
	RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result
	SpawnWithGoCache(ctx context.Context, r brokerstate.Record, cwd string, secret string, opened func()) brokerstate.Record
}
