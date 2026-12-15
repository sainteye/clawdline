package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"time"
)

func WorkAutoCloseChildSettledLanding(r Record) bool {
	if r.Landing == nil {
		return false
	}
	switch r.Landing.State {
	case model.LandingLanded:
		return r.Landing.Target != ""
	case model.LandingNothingToLand:
		return true
	default:
		return false
	}
}

// ChildExplicitCloseSettledLanding reports whether a dispatcher-initiated child
// close has a settled landing obligation. Only failed children may rely on
// LandingAbandoned; successful children still require landed or nothing_to_land.
func ChildExplicitCloseSettledLanding(r Record) bool {
	if WorkAutoCloseChildSettledLanding(r) {
		return true
	}
	return r.State == model.StateFailure && r.Landing != nil && r.Landing.State == model.LandingAbandoned
}

func (r Record) ChildCloseSettled() bool {
	if r.Result == nil || r.Landing == nil || r.Landing.At.IsZero() {
		return false
	}
	switch r.State {
	case model.StateSuccess:
		return r.Result.Status == "success" && r.WorkCloseReviewSettled() && WorkAutoCloseChildSettledLanding(r)
	case model.StateFailure:
		return ChildExplicitCloseSettledLanding(r) && (r.AssistantReview == nil ||
			(r.AssistantReview.EndReason != "" && r.AssistantReview.Pending == "" && !r.AssistantReview.DeliveryUnknown))
	default:
		return false
	}
}

func (r Record) WorkCloseReportAt() time.Time {
	if !r.CloseAmendedAt.IsZero() {
		return r.CloseAmendedAt
	}
	if r.AssistantReview != nil && !r.AssistantReview.ReportedAt.IsZero() {
		return r.AssistantReview.ReportedAt
	}
	return r.FinishedAt
}

func (r Record) ChildCloseScheduled() bool {
	return !r.CloseRequestedFor.IsZero() && r.CloseRequestedFor.Equal(r.WorkCloseReportAt())
}

// ApplySettledWorktreeHead keeps an authenticated Bot review round's reported
// delivery commit past Base when its branch was cleaned up before settlement,
// so proveDelivery can still verify it on the target branch.
func ApplySettledWorktreeHead(r *Record, commit string) {
	if commit == "" && r.AssistantReview != nil &&
		r.Worktree.Head != "" && r.Worktree.Head != r.Worktree.Base {
		return
	}
	r.Worktree.Head = commit
}
