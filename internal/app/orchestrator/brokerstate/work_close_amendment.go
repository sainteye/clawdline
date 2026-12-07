package brokerstate

func (r Record) CanAmendWorkClose() bool {
	return r.BotWorker() && r.State == StateSuccess && r.Result != nil && r.Result.Status == "success" &&
		(r.AssistantReview == nil || r.AssistantReview.Pending == "" && !r.AssistantReview.DeliveryUnknown)
}

func (r Record) WorkCloseReviewSettled() bool {
	return r.AssistantReview == nil || r.AssistantReview.EndReason == AssistantReviewClosed ||
		(!r.CloseAmendedAt.IsZero() && r.CanAmendWorkClose())
}
