package beatsvc

import (
	"context"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Acknowledge stops the completion notice.
//
// It is the last rung of the receipt chain the whole product is built on:
// accepted, executed, delivered, observed, acknowledged. A transport success
// proves the fourth at best, so this is the only thing that ends the resend.
func (b *Service) Acknowledge(ctx context.Context, id, noticeID string) (changed bool, err error) {
	if _, _, err := b.tasks.Record(ctx, id); err != nil {
		if ref, ok := err.(model.Refusal); ok && ref.Code == "orchestrator_store_unavailable" {
			return false, err
		}
		if brokerstate.IsUnreadable(err) {
			return false, err
		}
		// The one route whose 404 names the id, as the Swift app's does.
		return false, model.RefuseRaw(http.StatusNotFound, "not_found", "No task named "+id+".")
	}
	for tries := 0; tries < 4; tries++ {
		r, _, err := b.tasks.Record(ctx, id)
		if err != nil {
			return false, err
		}
		if r.Notice == nil {
			return false, model.Refuse(http.StatusConflict, "completion_not_reconciled",
				"This terminal task has no durable completion envelope; reconcile it or poll result.json.")
		}
		if !constantEqual(r.Notice.ID, strings.ToLower(noticeID)) {
			return false, model.Refuse(http.StatusConflict, "completion_notice_mismatch",
				"The notice id does not identify this task's completion envelope.")
		}
		if r.Notice.State == model.NoticeAcknowledged {
			return false, nil
		}
		now := b.tasks.Now()
		if b.MoveNotice(ctx, id, *r.Notice, "task.completion.acknowledged", func(n *model.Notice) {
			if n.ObservedAt.IsZero() {
				n.ObservedAt = now
			}
			n.AcknowledgedAt = now
			n.State = model.NoticeAcknowledged
			n.NextRetryAt = ZeroTime
			n.LastError = nil
		}) {
			b.tasks.Outbox.ForgetNotice(r.Notice.ID)
			return true, nil
		}
	}
	return false, model.Refuse(http.StatusInternalServerError, "completion_store_failed",
		"The acknowledgement could not be persisted; retry it.")
}

func constantEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// Rearm restores each eligible envelope to the start of its delivery ladder.
func (b *Service) Rearm(ctx context.Context, taskID string, includeDeadLetter bool) ([]string, bool, error) {
	if taskID != "" {
		if !model.IsTaskID(taskID) {
			return nil, false, model.Refuse(http.StatusBadRequest, "bad_request", "task_id must be one lowercase UUID.")
		}
		if _, _, err := b.tasks.Record(ctx, taskID); err != nil {
			return nil, false, err
		}
	}
	return outboxsvc.Rearm(ctx, b.tasks.Store.CompletionReader(), taskID, includeDeadLetter, b.tasks.Now, b.MoveNotice, b.tasks.Outbox.ForgetNotice)
}

func (b *Service) GatherMilestoneObligations(ctx context.Context, from string, items []string) outboxsvc.MilestoneObligations {
	return outboxsvc.GatherMilestoneObligations(ctx, from, items,
		func(ctx context.Context, id string) (work.ItemV2, error) {
			return b.tasks.Store.WorkItems.WorkV2Item(ctx, id)
		},
		func(ctx context.Context) ([]brokerstate.Record, int, error) {
			records, unreadable, err := b.tasks.Records(ctx)
			return records, len(unreadable), err
		}, b.RootCompletions, func(r brokerstate.Record) outboxsvc.MilestoneTask {
			t := outboxsvc.MilestoneTask{ID: r.ID, Title: r.Title, State: r.State}
			t.Root = r.Root
			if r.Landing != nil {
				t.Landing = r.Landing.State
			}
			return t
		})
}

// Owed reads one obligation per task whose landing is still pending, oldest
// first, with the session that owes it named against the supplied reading.
func (b *Maintenance) Owed(ctx context.Context, sessions []session.Session) ([]task.Obligation, error) {
	records, unreadable, err := b.tasks.Records(ctx)
	if err != nil {
		return nil, err
	}
	return b.OwedOf(records, unreadable, sessions)
}

// OwedOf projects pending landings from a ledger read by the caller.
func (b *Maintenance) OwedOf(records []brokerstate.Record, unreadable []outboxsvc.Unreadable, sessions []session.Session) ([]task.Obligation, error) {
	return outboxsvc.OwedOf(records, len(unreadable), sessions, func(r brokerstate.Record) (outboxsvc.LandingDebt, bool) {
		if r.Landing == nil || r.Landing.State != model.LandingPending {
			return outboxsvc.LandingDebt{}, false
		}
		return outboxsvc.LandingDebt{ID: r.ID, Note: r.Landing.Note, Root: r.Root,
			CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt, Obligation: b.Obligation(r)}, true
	})
}
