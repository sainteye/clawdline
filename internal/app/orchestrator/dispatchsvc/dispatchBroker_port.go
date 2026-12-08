package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type dispatchBroker interface {
	BatchFinishedEffects(tx ports.BrokerTaskTx, finished brokerstate.Record) ([]ledger.Effect, error)
	BotAgent(ctx context.Context, conversationID string) (botsvc.BotCaller, bool)
	CallbackResourceMetadataNeeded(ctx context.Context, id string) bool
	CallbackResourcePresence(r brokerstate.Record) string
	CheckAssistantRequest(ctx context.Context, q projectassistant.WorkRequest) (botsvc.AssistantCurrent, error)
	CheckGraph(ctx context.Context, r brokerstate.Record) error
	ParentRootAssignment(ctx context.Context, row session.Session) string
	PrepareCallbackResources(ctx context.Context, r brokerstate.Record) (brokerstate.Record, error)

	RegisterGateGoCache(ctx context.Context, r brokerstate.Record) error
	RequestManagedResourceCleanup(ctx context.Context)
	ResourceUsePresence(ctx context.Context, path string) string
	RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result
	RunningBot(ctx context.Context, conversationID string) (botsvc.BotCaller, bool)
	SpawnWithGoCache(ctx context.Context, r brokerstate.Record, cwd string, secret string, opened func()) brokerstate.Record
}
