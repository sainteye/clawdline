package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type coordinationBroker interface {
	AdmitHeavyResources(ctx context.Context) error
	BotCaller(ctx context.Context, conversationID string) (session.Session, bool)
	CancelBotRootFn() func(context.Context, brokerstate.RootAssignment, string) error
	Claimed(ctx context.Context, key receipt.Key, claim receipt.Claim) (brokerstate.Relayed, error, bool)
	DropRefusedResourceWaiter(ctx context.Context, req brokerstate.LeaseRequest, err error)
	GatherMilestoneObligations(ctx context.Context, from string, items []string) outboxsvc.MilestoneObligations
	LaunchAcceptedRoot(ctx context.Context, a brokerstate.RootAssignment, req brokerstate.RootAssignmentRequest, dir string)
	PreparedResourceLease(ctx context.Context, req brokerstate.LeaseRequest, w ledger.LeaseRow) (bool, error)
	RecheckAssistantTurn(ctx context.Context, actor projectassistant.AssistantExecutionActor) error
	ResolveRootOpener(ctx context.Context, a brokerstate.RootAssignment) (brokerstate.RootAssignment, error)
	RootChangedSink() func(context.Context, string) error
	RootClosedSink() func(context.Context, brokerstate.AssistantRootClosure) error
	RootDeliveredSink() func(context.Context, brokerstate.AssistantRootDelivery) error
	RunEffectFault(point string, e ledger.Effect)
	RunRecorded(ctx context.Context, ids []int64) []brokerstate.EffectResult
	RunningBot(ctx context.Context, conversationID string) (brokerstate.BotCaller, bool)
}
