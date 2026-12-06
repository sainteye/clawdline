package orchestrator

import (
	"context"
	"net/http"
	"time"
)

// noteWorkInput runs inside the same lane as an audited close, before writing
// the first byte. An uncertain write makes the previous report stale too.
func (b *Broker) noteWorkInput(ctx context.Context, m messageEffect) error {
	if m.WorkRoot != "" {
		updated := false
		_, err := b.updateAssignment(ctx, m.WorkRoot, "root_assignment.work_input", func(a *RootAssignment) {
			if a.BotOwner != nil && a.Closure == nil && a.State == AssignmentBriefed {
				a.BotOwner.WorkInputRevision++
				a.BotOwner.CloseRequestedFor = ""
				updated = true
			}
		})
		if err == nil && updated {
			return nil
		}
	} else if m.WorkTask != "" {
		_, err := b.mutate(ctx, m.WorkTask, "task.work_input", func(r *Record) error {
			if m.ExpectedWorkInputRevision != nil && r.WorkInputRevision != *m.ExpectedWorkInputRevision {
				return errAssistantReviewChanged
			}
			r.WorkInputRevision++
			r.CloseRequestedFor = time.Time{}
			return nil
		})
		if err == nil {
			return nil
		}
		if err == errAssistantReviewChanged {
			return refuse(http.StatusConflict, "work_report_round", "The worker received a newer instruction before this message. Read work_status and send again.")
		}
	} else {
		return nil
	}
	return refuse(http.StatusServiceUnavailable, "work_state_unavailable", "The new work input could not be recorded. No message was sent.")
}
