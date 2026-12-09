package daemon

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
)

func (a *configCloudAssembly) scheduleRuntime() daemonports.ScheduleRuntime {
	var scheduleBroker schedules.ScheduleBroker
	var productLanguage func() string
	if broker := a.host.brokerHandle(); broker != nil {
		if broker.Dispatch != nil {
			scheduleBroker = broker.Dispatch
		}
		if broker.Host != nil {
			productLanguage = broker.Host.ProductLanguage
		}
	}
	return daemonports.ScheduleRuntime{
		Store:           a.host.storeHandle(),
		Broker:          scheduleBroker,
		ProductLanguage: productLanguage,
		Places: func(ctx context.Context) []schedules.SchedulePlace {
			list := a.projects.listProjectPlaces(a.projects.liveDirectories(ctx), 40)
			out := make([]schedules.SchedulePlace, 0, len(list))
			for _, p := range list {
				out = append(out, schedules.SchedulePlace{ID: p.ID, Label: p.Label, Path: p.Path})
			}
			return out
		},
		Audit: a.audit,
		Notify: func(ctx context.Context, title, body, tag string) {
			if !a.notificationEnabled("push_on_schedule_failure") {
				return
			}
			// A push that could not be sent is logged by the sender; the run
			// it is about has already been decided and recorded.
			_, _ = a.pushSend(ctx, title, body, "", tag, "")
		},
		RelayRun: a.orchestrator.relayRun,
	}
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
func (a *configCloudAssembly) scheduledConversation(ctx context.Context, dir, assistant, conversation string) bool {
	return a.ext != nil && a.ext.schedules != nil &&
		a.ext.schedules.ScheduledConversation(ctx, dir, assistant, conversation)
}
