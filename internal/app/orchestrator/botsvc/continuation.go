package botsvc

import (
	"fmt"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

const (
	ReviewClosed       = "closed"
	ReviewCancelled    = "cancelled"
	ReviewTimeout      = "timed_out"
	ReviewSessionEnded = "session_ended"
)

var ErrReviewChanged = assistantFailure(pa.ContextStale, "work_report_round")

// ReviewState contains the facts used to advance a child review. Its Review
// pointer is changed only while the caller holds the task's write transaction.
type ReviewState struct {
	State    model.State
	Review   *model.AssistantReview
	Report   *task.Result
	Executor ChildExecutor
}

func (r ReviewState) AwaitingDispatcher() bool {
	return r.State == model.StateBriefed && r.Review != nil && r.Report != nil &&
		r.Report.ReportRound == r.Review.Round
}

func (r ReviewState) Deadline() time.Time {
	if r.AwaitingDispatcher() && r.Review.Pending == "" && !r.Review.ReportedAt.IsZero() {
		return r.Review.ReportedAt.Add(pa.WorkDispatcherWaitLimit)
	}
	return time.Time{}
}

func (r ReviewState) Expired(now time.Time) bool {
	due := r.Deadline()
	return !due.IsZero() && !now.Before(due)
}

func (r ReviewState) ExpectedRound() int {
	if r.Review.Pending != "" {
		return r.Review.Round + 1
	}
	return r.Review.Round
}

// ConfirmReport advances the review to an authenticated report and returns
// the work-input revision associated with that report's close decision.
func ConfirmReport(review *model.AssistantReview, result task.Result, workRevision int64, at time.Time) int64 {
	revision := workRevision
	if result.CloseInputRevision != nil && *result.CloseInputRevision <= workRevision {
		revision = *result.CloseInputRevision
	}
	review.Round = result.ReportRound
	review.Pending = ""
	review.DeliveryUnknown = false
	review.RoundStartedAt = time.Time{}
	review.ReportedAt = at
	return revision
}

func RoundInstruction(round int, dir, finishCommand string) string {
	return fmt.Sprintf("Work round %d. Write report-%d.json.tmp in %s using the result format from CHILD.md, then run %s --report-round %d. End your turn after reporting and wait for the dispatcher. / 第 %d 輪。請依 CHILD.md 的格式寫回報草稿，執行上述指令後結束本輪並等待派工者。",
		round, round, dir, finishCommand, round, round)
}

// AdmitReviewMessage reserves the next round when the current one is already
// reported, under the same write transaction as the delivery intent.
func AdmitReviewMessage(current, expected ReviewState, key string, now func() time.Time) (bool, error) {
	if current.State.Terminal() || current.Expired(now()) {
		return false, assistantFailure(pa.Expired, "work_finished")
	}
	if current.State != model.StateBriefed || current.Review.Round != expected.Review.Round ||
		current.AwaitingDispatcher() != expected.AwaitingDispatcher() ||
		current.Executor.Terminal != expected.Executor.Terminal || current.Executor.Conversation != expected.Executor.Conversation {
		return false, ErrReviewChanged
	}
	if current.Review.Pending != "" {
		return false, assistantFailure(pa.OutcomeUnknown, "work_continuation_pending")
	}
	if !current.AwaitingDispatcher() {
		return false, nil
	}
	current.Review.Pending = key
	current.Review.RoundStartedAt = now()
	return true, nil
}

type ReviewMessage struct {
	Finished     bool
	Continuation bool
	Round        int
	Receipt      *receipt.Key
}

func CheckReviewMessage(r ReviewState, m ReviewMessage, target session.Session, now func() time.Time) *model.Refusal {
	if m.Finished && r.State.Terminal() && r.Executor.Matches(target) {
		return nil
	}
	if r.State.Terminal() || r.Expired(now()) {
		ref := model.Refuse(http.StatusConflict, "work_finished", "The work Session's task has ended.")
		return &ref
	}
	if !r.Executor.Matches(target) {
		ref := model.Refuse(http.StatusNotFound, "target_not_found", "The original work Session is no longer at that terminal.")
		return &ref
	}
	if r.State != model.StateBriefed || r.Review == nil || r.ExpectedRound() != m.Round ||
		(m.Continuation && (m.Receipt == nil || r.Review.Pending != m.Receipt.Key)) ||
		(!m.Continuation && r.AwaitingDispatcher()) {
		ref := model.Refuse(http.StatusConflict, "work_report_round", "The work Session is now in a different round or has already reported.")
		return &ref
	}
	return nil
}

// RecordReviewMessage applies a committed delivery outcome to the matching
// pending review. An uncertain write can still be proved by the next report.
func RecordReviewMessage(r ReviewState, key *receipt.Key, res outboxsvc.Result, round int, now func() time.Time) bool {
	if r.State.Terminal() || r.Review == nil || key == nil || r.Review.Pending != key.Key {
		return false
	}
	switch {
	case res.Stage == outboxsvc.StageDelivered:
		r.Review.Round = round
		r.Review.RoundStartedAt = now()
	case !res.Unsent:
		r.Review.DeliveryUnknown = true
		if r.Review.RoundStartedAt.IsZero() {
			r.Review.RoundStartedAt = now()
		}
		return true
	default:
		r.Review.RoundStartedAt = time.Time{}
	}
	r.Review.Pending = ""
	r.Review.DeliveryUnknown = false
	return true
}
