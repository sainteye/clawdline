package brokerstate

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func AssistantFailure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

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
