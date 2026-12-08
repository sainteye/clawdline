package daemon

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ScheduleRuntime returns the store, broker and callbacks the schedules
// module binds to after composition-root construction.
func ScheduleRuntime(s *Server) daemonports.ScheduleRuntime {
	rt := daemonports.ScheduleRuntime{
		Store:  s.store,
		Broker: s.broker,
		Places: func(ctx context.Context) []schedules.SchedulePlace {
			list := listProjectPlaces(s, liveDirectories(s, ctx), 40)
			out := make([]schedules.SchedulePlace, 0, len(list))
			for _, p := range list {
				out = append(out, schedules.SchedulePlace{ID: p.ID, Label: p.Label, Path: p.Path})
			}
			return out
		},
		Audit: func(event string, fields map[string]string) {
			audit(s, event, fields)
		},
		Notify: func(ctx context.Context, title, body, tag string) {
			if !notificationEnabled(s, "push_on_schedule_failure") {
				return
			}
			// A push that could not be sent is logged by the sender; the run
			// it is about has already been decided and recorded.
			_, _ = PushSend(s, ctx, title, body, "", tag, "")
		},
		RelayRun: func(ctx context.Context, id string) (*work.Run, error) {
			return relayRun(s, ctx, id)
		},
	}
	return rt
}

// StartScheduleWebhooks starts the schedules module's Cloud webhook delivery
// poller; without a wired module it returns an already-closed channel.
func (s *Server) StartScheduleWebhooks(ctx context.Context, identity schedulewebhook.Identity, cloud schedulewebhook.Cloud, build string) <-chan struct{} {
	if s.ext != nil && s.ext.schedules != nil {
		return s.ext.schedules.StartWebhooks(ctx, identity, cloud, build)
	}
	done := make(chan struct{})
	close(done)
	return done
}

// scheduledConversation reports whether a finished scheduled run's
// conversation resumes as an ordinary Session.
func scheduledConversation(s *Server, ctx context.Context, dir, assistant, conversation string) bool {
	return s.ext != nil && s.ext.schedules != nil &&
		s.ext.schedules.ScheduledConversation(ctx, dir, assistant, conversation)
}
