package schedules

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/domain/schedule"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
)

// Store is the persistence port required by ScheduleBook and Scheduler.
// *store.Store satisfies this interface directly.
type Store interface {
	ScheduleFiles(ctx context.Context) ([]schedule.FileRecord, error)
	ScheduleFileByID(ctx context.Context, id string) (schedule.FileRecord, bool, error)
	CreateScheduleFile(ctx context.Context, id string, body []byte, firstSeen, handled time.Time) error
	ReplaceScheduleFile(ctx context.Context, id string, body []byte) (bool, error)
	SaveScheduleFile(ctx context.Context, previous schedule.FileRecord, body []byte, cloudClock bool) (bool, error)
	DeleteScheduleFile(ctx context.Context, id string) (bool, error)
	MarkScheduleFire(ctx context.Context, id string, fire time.Time, missed bool) error
	ClaimScheduleFire(ctx context.Context, id string, fire time.Time) (bool, error)
	RestoreScheduleFire(ctx context.Context, id string, fire, before time.Time) error
	RecordScheduleRun(ctx context.Context, taskID, scheduleID string, created, fire time.Time, how string) error
	ForgetScheduleRun(ctx context.Context, taskID string) error
	ScheduleRuns(ctx context.Context, scheduleID string) ([]schedule.RunRecord, error)
	ScheduleWebhook(ctx context.Context, scheduleID string) (string, bool, error)
	ScheduleForWebhook(ctx context.Context, hookID string) (string, bool, error)
	BindScheduleWebhook(ctx context.Context, hookID, scheduleID, replaceHookID string, at time.Time) error
	BeginWebhookBind(ctx context.Context, requestID, digest string, now time.Time) (schedulewebhook.BindRecord, error)
	CompleteWebhookBind(ctx context.Context, requestID, digest string, status int, code string, body []byte, now time.Time) error
	AppendScheduleFired(ctx context.Context, scheduleID string, payload []byte) error
}

// WebhookDeliveryStore is the persistence port required by ScheduleWebhookRuntime.
// *store.Store satisfies this interface directly.
type WebhookDeliveryStore interface {
	ScheduleForWebhook(ctx context.Context, hookID string) (string, bool, error)
	ReserveScheduleWebhookDelivery(ctx context.Context, fresh schedulewebhook.DeliveryRecord) (schedulewebhook.DeliveryRecord, bool, error)
	SaveScheduleWebhookDelivery(ctx context.Context, row schedulewebhook.DeliveryRecord) error
	ScheduleWebhookDeliveriesToResume(ctx context.Context) ([]schedulewebhook.DeliveryRecord, error)
	CleanupScheduleWebhookDeliveries(ctx context.Context, before time.Time) error
	InvestigationTaskReport(ctx context.Context, taskID, scheduleID string) (*schedulewebhook.InvestigationReport, error)
}
