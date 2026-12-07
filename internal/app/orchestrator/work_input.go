package orchestrator

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

// noteWorkInput runs inside the same lane as an audited close, before writing
// the first byte. An uncertain write makes the previous report stale too.
func (b *Broker) noteWorkInput(ctx context.Context, m brokerstate.MessageEffect) error {
	if m.WorkRoot != "" {
		updated := false
		_, err := b.UpdateAssignment(ctx, m.WorkRoot, "root_assignment.work_input", func(a *brokerstate.RootAssignment) {
			if a.BotOwner != nil && a.Closure == nil && a.State == brokerstate.AssignmentBriefed {
				a.BotOwner.WorkInputRevision++
				a.BotOwner.CloseRequestedFor = ""
				updated = true
			}
		})
		if err == nil && updated {
			return nil
		}
	} else if m.WorkTask != "" {
		_, err := b.Mutate(ctx, m.WorkTask, "task.work_input", func(r *brokerstate.Record) error {
			if m.ExpectedWorkInputRevision != nil && r.WorkInputRevision != *m.ExpectedWorkInputRevision {
				return brokerstate.ErrAssistantReviewChanged
			}
			r.WorkInputRevision++
			r.CloseRequestedFor = time.Time{}
			return nil
		})
		if err == nil {
			return nil
		}
		if err == brokerstate.ErrAssistantReviewChanged {
			return brokerstate.Refuse(http.StatusConflict, "work_report_round", "The worker received a newer instruction before this message. Read work_status and send again.")
		}
	} else {
		return nil
	}
	return brokerstate.Refuse(http.StatusServiceUnavailable, "work_state_unavailable", "The new work input could not be recorded. No message was sent.")
}
