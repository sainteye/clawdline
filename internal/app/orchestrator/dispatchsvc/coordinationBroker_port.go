package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type coordinationBroker interface {
	AdmitHeavyResources(ctx context.Context) error
	BotCaller(ctx context.Context, conversationID string) (session.Session, bool)
	CancelBotRootFn() func(context.Context, model.RootAssignment, string) error
	Claimed(ctx context.Context, key receipt.Key, claim receipt.Claim) (outboxsvc.Relayed, error, bool)
	DropRefusedResourceWaiter(ctx context.Context, req brokerstate.LeaseRequest, err error)
	GatherMilestoneObligations(ctx context.Context, from string, items []string) outboxsvc.MilestoneObligations
	LaunchAcceptedRoot(ctx context.Context, a model.RootAssignment, req brokerstate.RootAssignmentRequest, dir string)
	PreparedResourceLease(ctx context.Context, req brokerstate.LeaseRequest, w ledger.LeaseRow) (bool, error)
	RecheckAssistantTurn(ctx context.Context, actor projectassistant.AssistantExecutionActor) error
	ResolveRootOpener(ctx context.Context, a model.RootAssignment) (model.RootAssignment, error)
	RootChangedSink() func(context.Context, string) error
	RootClosedSink() func(context.Context, botsvc.AssistantRootClosure) error
	RootDeliveredSink() func(context.Context, botsvc.AssistantRootDelivery) error
	RunEffectFault(point string, e ledger.Effect)
	RunRecorded(ctx context.Context, ids []int64) []outboxsvc.Result
	RunningBot(ctx context.Context, conversationID string) (botsvc.BotCaller, bool)
}
