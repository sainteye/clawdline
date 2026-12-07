package http

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ScheduleRuntime is what the schedules feature module needs from the running
// daemon: its store, its broker, and the person-facing callbacks the schedule
// book reports through. internal/daemon/schedules owns the routes and clock.
type ScheduleRuntime struct {
	Store    *store.Store
	Broker   *orchestrator.Broker
	Places   func(ctx context.Context) []schedules.SchedulePlace
	Audit    func(event string, fields map[string]string)
	Notify   func(ctx context.Context, title, body, tag string)
	RelayRun func(ctx context.Context, id string) (*work.Run, error)
}

// ScheduleService is the narrow bridge between the extracted schedules module
// and the Server's remaining in-process callers.
type ScheduleService interface {
	ScheduledConversation(ctx context.Context, dir, assistant, conversation string) bool
	StartWebhooks(ctx context.Context, identity schedulewebhook.Identity, cloud schedulewebhook.Cloud, build string) <-chan struct{}
}

// WithScheduleService attaches the extracted schedules module for in-process
// resume checks and the Cloud webhook delivery poller.
func WithScheduleService(svc ScheduleService) Option {
	return func(s *Server) {
		if svc != nil {
			s.ensureExt().schedules = svc
		}
	}
}

// ScheduleRuntime returns the store, broker and callbacks the schedules
// module binds to after composition-root construction.
func (s *Server) ScheduleRuntime() ScheduleRuntime {
	rt := ScheduleRuntime{
		Store:  s.store,
		Broker: s.broker,
		Places: func(ctx context.Context) []schedules.SchedulePlace {
			list := s.projectReaders().places.List(s.liveDirectories(ctx), 40)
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
func (s *Server) scheduledConversation(ctx context.Context, dir, assistant, conversation string) bool {
	return s.ext != nil && s.ext.schedules != nil &&
		s.ext.schedules.ScheduledConversation(ctx, dir, assistant, conversation)
}
