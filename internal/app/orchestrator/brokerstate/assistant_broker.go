package brokerstate

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Bot host ports and delivery values retain their Broker-facing types.
type (
	AssistantCurrent          = botsvc.AssistantCurrent
	AssistantAuthority        = botsvc.AssistantAuthority
	AssistantAuthorityOptions = botsvc.AssistantAuthorityOptions
	AssistantBridge           = botsvc.AssistantBridge
	AssistantBridgeFuncs      = botsvc.AssistantBridgeFuncs
	BotLifecycleHost          = botsvc.BotLifecycleHost[Record]
	BotLifecycleHostFuncs     = botsvc.BotLifecycleHostFuncs[Record]
	BotCaller                 = botsvc.BotCaller
	AssistantWorkSnapshot     = botsvc.AssistantWorkSnapshot
	AssistantRootDelivery     = botsvc.AssistantRootDelivery
	AssistantRootClosure      = botsvc.AssistantRootClosure
	RootReminder              = botsvc.RootReminder
	WorkerReminder            = botsvc.WorkerReminder
	WorkCloseBlocked          = botsvc.WorkCloseBlocked
)

func AssistantFailure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

const (
	EffectAssistantWorkCompleted = botsvc.EffectAssistantWorkCompleted
	EffectAssistantWorkLanding   = botsvc.EffectAssistantWorkLanding
	EffectAssistantWorkWaiting   = botsvc.EffectAssistantWorkWaiting
)

func AssistantWorkRefused(code pa.ErrorCode) bool { return botsvc.AssistantWorkRefused(code) }

func HostContext(ctx context.Context) context.Context { return botsvc.HostContext(ctx) }

type RootBotOwner = model.RootBotOwner

type RootDeliveryPayload = botsvc.RootDeliveryPayload

func RootBotSection(owner RootBotOwner) string { return botsvc.RootBotSection(owner) }

type BotRootCloseRefusal = botsvc.BotRootCloseRefusal

func RootOpenerEffectError(err error, age time.Duration) EffectResult {
	return botsvc.RootOpenerEffectError(err, age)
}

type WorkerReminders = model.WorkerReminders

// WorkerExpectedRound returns the active report round a Bot child is expected
// to submit next (1 when continuation is disabled).
func (r Record) WorkerExpectedRound() int {
	if r.AssistantReview != nil {
		return r.ExpectedReportRound()
	}
	return 1
}

// WorkerRoundStartedAt returns the durable start timestamp of the active round.
func (r Record) WorkerRoundStartedAt() time.Time {
	if r.AssistantReview != nil {
		if !r.AssistantReview.RoundStartedAt.IsZero() {
			return r.AssistantReview.RoundStartedAt
		}
		if !r.AssistantReview.ReportedAt.IsZero() {
			return r.AssistantReview.ReportedAt
		}
	}
	if !r.AcceptedAt.IsZero() {
		return r.AcceptedAt
	}
	return r.SpawnedAt
}

func BotChildExecutor(r Record) botsvc.ChildExecutor {
	return botsvc.ChildExecutor{Terminal: r.ChildTerminalID, Conversation: r.ChildConversationID, Assistant: r.Assistant, Backend: r.ChildBackend}
}
