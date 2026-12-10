package botsvc

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// EffectHost supplies the broker ledger and notification collaborators needed
// to execute Bot-owned outbox effects.
type EffectHost struct {
	Push         PushDelivery
	RetractStore EffectReader
	WorkDelivery func(context.Context, string) (WorkDelivery, error)
	RootReaders  RootReminderReaders
	WorkerView   func(context.Context, string) (WorkerReminderView, error)
	Now          func() time.Time
}

// EffectHandler returns the outbox handler for Bot-owned effect kinds.
func (s *Service[R]) EffectHandler(kind string, host EffectHost) (outboxsvc.Handler, bool) {
	switch kind {
	case EffectBotEngineLimitPush:
		return outboxsvc.Handler{Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return runBotEngineLimitPush(ctx, host.Push, e)
		}}, true
	case EffectBotCompletedPush:
		return outboxsvc.Handler{Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunBotCompletedPush(ctx, host.Push, e)
		}}, true
	case EffectBotDecisionPush:
		return outboxsvc.Handler{Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return s.RunBotDecisionPush(ctx, host.Push, e, host.Now)
		}}, true
	case EffectBotDecisionRetract:
		return outboxsvc.Handler{Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunBotDecisionRetract(ctx, host.Push, host.RetractStore, e)
		}}, true
	case work.DiscoveryHandoffEffect:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunDiscoveryHandoff(ctx, s, e, host.Now)
		}}, true
	case EffectAssistantWorkCompleted:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunAssistantWorkCompleted(ctx, s, e, host.WorkDelivery, host.Now)
		}}, true
	case EffectAssistantWorkWaiting:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunAssistantWorkWaiting(ctx, s, e, host.WorkDelivery, host.Now)
		}}, true
	case EffectAssistantWorkLanding:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunAssistantWorkLanding(ctx, s, e, host.WorkDelivery, host.Now)
		}}, true
	case EffectRootReminder:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunRootReminder(ctx, s, host.RootReaders, host.Now, e)
		}}, true
	case EffectWorkCloseBlocked:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunWorkCloseBlocked(ctx, s, host.Now, e)
		}}, true
	case EffectWorkerReminder:
		return outboxsvc.Handler{Idempotent: true, Run: func(ctx context.Context, e ledger.Effect) outboxsvc.Result {
			return RunWorkerReminder(ctx, s, host.WorkerView, host.Now, e)
		}}, true
	default:
		return outboxsvc.Handler{}, false
	}
}

func isLowercaseUUID(v string) bool {
	if len(v) != 36 {
		return false
	}
	u, err := uuid.Parse(v)
	return err == nil && u.String() == v
}

func (s *Service[R]) RunningBot(ctx context.Context, conversationID string) (BotCaller, bool) {
	botAgent := s.BotAgentFn()
	if botAgent == nil || !isLowercaseUUID(conversationID) {
		return BotCaller{}, false
	}
	bot, ok := botAgent(ctx, conversationID)
	return bot, ok && bot.Assistant != ""
}

// BotCaller is a running Bot agent as the caller side of a route.
func (s *Service[R]) BotCaller(ctx context.Context, conversationID string) (session.Session, bool) {
	bot, ok := s.RunningBot(ctx, conversationID)
	if !ok {
		return session.Session{}, false
	}
	return bot.CallerSession(conversationID), true
}
