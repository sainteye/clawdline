package orchestrator

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

// noteWorkInput runs inside the same lane as an audited close, before writing
// the first byte. An uncertain write makes the previous report stale too.
func (b *Broker) noteWorkInput(ctx context.Context, m outboxsvc.MessageEffect) error {
	if m.WorkRoot != "" {
		updated := false
		_, err := b.Coordination.UpdateAssignment(ctx, m.WorkRoot, "root_assignment.work_input", func(a *model.RootAssignment) {
			if a.BotOwner != nil && a.Closure == nil && a.State == model.AssignmentBriefed {
				a.BotOwner.WorkInputRevision++
				a.BotOwner.CloseRequestedFor = ""
				updated = true
			}
		})
		if err == nil && updated {
			return nil
		}
	} else if m.WorkTask != "" {
		_, err := b.Ledger.Mutate(ctx, m.WorkTask, "task.work_input", func(r *brokerstate.Record) error {
			if m.ExpectedWorkInputRevision != nil && r.WorkInputRevision != *m.ExpectedWorkInputRevision {
				return botsvc.ErrReviewChanged
			}
			r.WorkInputRevision++
			r.CloseRequestedFor = time.Time{}
			return nil
		})
		if err == nil {
			return nil
		}
		if err == botsvc.ErrReviewChanged {
			return model.Refuse(http.StatusConflict, "work_report_round", "The worker received a newer instruction before this message. Read work_status and send again.")
		}
	} else {
		return nil
	}
	return model.Refuse(http.StatusServiceUnavailable, "work_state_unavailable", "The new work input could not be recorded. No message was sent.")
}
