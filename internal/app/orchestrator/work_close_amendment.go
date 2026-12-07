package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (r Record) canAmendWorkClose() bool {
	return r.botWorker() && r.State == StateSuccess && r.Result != nil && r.Result.Status == "success" &&
		(r.AssistantReview == nil || r.AssistantReview.Pending == "" && !r.AssistantReview.DeliveryUnknown)
}

func (r Record) workCloseReviewSettled() bool {
	return r.AssistantReview == nil || r.AssistantReview.EndReason == assistantReviewClosed ||
		(!r.CloseAmendedAt.IsZero() && r.canAmendWorkClose())
}

func (b *Broker) collectCloseAmendment(ctx context.Context, r Record, round int) error {
	if round == r.CloseAmendmentRound {
		return nil
	}
	if round != r.Result.ReportRound+1 {
		return closeAmendmentRefusal("report_round", "Use the next round after the settled report, or run clawdline session report --close from the worker Session. / 請用已結算回報的下一輪，或在原工作階段執行 clawdline session report --close。")
	}
	result, _, err := b.Tasks.ReadReport(r.ID, round)
	switch {
	case errors.Is(err, taskdir.ErrNoResult):
		return closeAmendmentRefusal("report_round", "Publish the signed round report with clawdline task finish, or run clawdline session report --close from the worker Session. / 請用 clawdline task finish 送出簽署回報，或在原工作階段執行 clawdline session report --close。")
	case err != nil || result.ReportRound != round || result.Status != "success" || !b.authentic(ctx, r, result):
		return closeAmendmentRefusal("result", "The signed report could not be verified. Use this task's directory and a successful report with an explicit close decision. / 無法驗證簽署回報。請使用本任務的目錄，提交成功結果及明確的關閉決策。")
	case !session.ValidReportClose(result.CloseDecision()):
		return closeAmendmentRefusal("close", "Use ready, or keep with a reason and optional until landing. / 請選 ready，或選 keep 並附原因，必要時指定等到落地。")
	}
	worker, ok := b.read(ctx).session(r.ChildTerminalID)
	if !ok || !sameAssistantWorkSession(r, worker) || r.ChildBackend != string(worker.Backend) {
		return closeAmendmentRefusal("session", "The original worker Session could not be verified. Retry while that Session is still open. / 無法驗證原本的工作階段。請在該工作階段仍開著時重試。")
	}
	_, err = b.amendWorkClose(ctx, r, worker, result.CloseDecision(), round, result.CloseInputRevision)
	return err
}

// AmendWorkerClose uses the same per-task credential as the signed result.
func (b *Broker) AmendWorkerClose(ctx context.Context, id, secret string, close session.ReportClose, inputRevision int64) error {
	r, _, err := b.Authenticate(ctx, id, secret)
	if err != nil {
		return err
	}
	if !session.ValidReportClose(close) {
		return closeAmendmentRefusal("close", "Use ready, or keep with a reason and optional until landing. / 請選 ready，或選 keep 並附原因，必要時指定等到落地。")
	}
	worker, ok := b.read(ctx).session(r.ChildTerminalID)
	if !ok {
		return closeAmendmentRefusal("session", "Run this while the original worker Session is still open. / 請在原工作階段仍開著時執行。")
	}
	_, err = b.amendWorkClose(ctx, r, worker, close, 0, &inputRevision)
	return err
}

// A machine-wide Session report cannot amend another worker's task result.
func (b *Broker) refuseWorkerSessionReport(ctx context.Context, worker session.Session) error {
	rows, err := b.Store.Tasks.Broker.BrokerTasksForWorker(ctx, worker.ConversationID)
	if err != nil {
		return storeError(err)
	}
	for _, row := range rows {
		r, err := Decode(row.Record)
		if err != nil {
			return err
		}
		if r.botWorker() && sameAssistantWorkSession(r, worker) && r.ChildBackend == string(worker.Backend) {
			return closeAmendmentRefusal("task_dir",
				"For a finished Bot task, pass its task directory with --task-dir and an explicit --close. / 若要更正已完成的 Bot 任務，請用 --task-dir 指定任務目錄並提供 --close。")
		}
	}
	return nil
}

func (b *Broker) amendWorkClose(ctx context.Context, expected Record, worker session.Session, close session.ReportClose, round int, revision *int64) (Record, error) {
	return b.mutate(ctx, expected.ID, "task.close_amended", func(r *Record) error {
		if !r.canAmendWorkClose() || !sameAssistantWorkSession(*r, worker) ||
			r.ChildBackend != string(worker.Backend) {
			return closeAmendmentRefusal("task", "Only a successfully finished task can change its close decision here. Report the active round using the task instructions first. / 已成功完成的任務才能在這裡更改關閉決策。請先依任務指示回報目前的輪次。")
		}
		if round != 0 && round == r.CloseAmendmentRound {
			return errUnchanged
		}
		if round != 0 && round != r.Result.ReportRound+1 {
			return closeAmendmentRefusal("report_round", "Read the latest task result before publishing another close decision. / 請先查看最新的任務結果，再送出關閉決策。")
		}
		if (revision == nil && r.WorkInputRevision != 0) || (revision != nil && *revision != r.WorkInputRevision) {
			return closeAmendmentRefusal("input_revision", "This close decision belongs to earlier input. Finish the current turn before publishing a new close decision. / 關閉決策對應的是較早的輸入。請完成目前的回合，再送出新的關閉決策。")
		}
		if round == 0 && !r.CloseAmendedAt.IsZero() && r.ReportedInputRevision == r.WorkInputRevision &&
			r.Result.CloseDecision() == close {
			return errUnchanged
		}
		if r.WorkInputRevision != expected.WorkInputRevision {
			return closeAmendmentRefusal("session", "The worker received new input while this report was being read. Finish the new turn before reporting close again. / 讀取回報時，工作階段收到新指示。請等新回合完成後，再回報關閉決策。")
		}
		r.Result.Close, r.CloseAmendedAt = &close, b.now()
		r.ReportedInputRevision = expected.WorkInputRevision
		r.CloseRequestedFor = time.Time{}
		if round != 0 {
			r.CloseAmendmentRound = round
		}
		return nil
	})
}

func closeAmendmentRefusal(field, message string) Refusal {
	return refuseWith(http.StatusConflict, "work_close_amendment", message, map[string]any{"field": field})
}
