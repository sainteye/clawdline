package daemonports

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ScheduleRuntime is what the schedules feature module needs from the running
// daemon: its store, its narrow dispatch broker, product language reader, and
// the person-facing callbacks the schedule book reports through.
type ScheduleRuntime struct {
	Store           *store.Store
	Broker          schedules.ScheduleBroker
	ProductLanguage func() string
	Places          func(ctx context.Context) []schedules.SchedulePlace
	Audit           func(event string, fields map[string]string)
	Notify          func(ctx context.Context, title, body, tag string)
	RelayRun        func(ctx context.Context, id string) (*work.Run, error)
}

// ScheduleService is the narrow bridge between the extracted schedules module
// and the Server's remaining in-process callers.
type ScheduleService interface {
	ScheduledConversation(ctx context.Context, dir, assistant, conversation string) bool
	StartWebhooks(ctx context.Context, identity schedulewebhook.Identity, cloud schedulewebhook.Cloud, build string) <-chan struct{}
}
