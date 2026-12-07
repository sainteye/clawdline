package daemon

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
)

// ScheduleRuntime returns the store, broker and callbacks the schedules
// module binds to after composition-root construction.
func (part *machineAssembly) ScheduleRuntime() daemonports.ScheduleRuntime {
	s := part.server
	rt := daemonports.ScheduleRuntime{
		Store:  s.store,
		Broker: s.broker,
		Places: func(ctx context.Context) []schedules.SchedulePlace {
			list := s.listProjectPlaces(s.liveDirectories(ctx), 40)
			out := make([]schedules.SchedulePlace, 0, len(list))
			for _, p := range list {
				out = append(out, schedules.SchedulePlace{ID: p.ID, Label: p.Label, Path: p.Path})
			}
			return out
		},
		Audit: s.audit,
		Notify: func(ctx context.Context, title, body, tag string) {
			if !s.notificationEnabled("push_on_schedule_failure") {
				return
			}
			// A push that could not be sent is logged by the sender; the run
			// it is about has already been decided and recorded.
			_, _ = s.PushSend(ctx, title, body, "", tag, "")
		},
		RelayRun: s.relayRun,
	}
	return rt
}

// StartScheduleWebhooks starts the schedules module's Cloud webhook delivery
// poller; without a wired module it returns an already-closed channel.
func (part *machineAssembly) StartScheduleWebhooks(ctx context.Context, identity schedulewebhook.Identity, cloud schedulewebhook.Cloud, build string) <-chan struct{} {
	s := part.server
	if s.ext != nil && s.ext.schedules != nil {
		return s.ext.schedules.StartWebhooks(ctx, identity, cloud, build)
	}
	done := make(chan struct{})
	close(done)
	return done
}

// scheduledConversation reports whether a finished scheduled run's
// conversation resumes as an ordinary Session.
func (part *machineAssembly) scheduledConversation(ctx context.Context, dir, assistant, conversation string) bool {
	s := part.server
	return s.ext != nil && s.ext.schedules != nil &&
		s.ext.schedules.ScheduledConversation(ctx, dir, assistant, conversation)
}
