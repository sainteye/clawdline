package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

func (r Record) CanAmendWorkClose() bool {
	return r.BotWorker() && r.State == model.StateSuccess && r.Result != nil && r.Result.Status == "success" &&
		(r.AssistantReview == nil || r.AssistantReview.Pending == "" && !r.AssistantReview.DeliveryUnknown)
}

func (r Record) WorkCloseReviewSettled() bool {
	return r.AssistantReview == nil || r.AssistantReview.EndReason == botsvc.ReviewClosed ||
		(!r.CloseAmendedAt.IsZero() && r.CanAmendWorkClose())
}
