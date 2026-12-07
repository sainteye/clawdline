package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	domain "github.com/sainteye/clawdline/internal/domain/opsdocs"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type OpsDocumentRepository interface {
	OpsEntry(ctx context.Context, id string) (domain.Entry, error)
	OpsList(ctx context.Context, key string) ([]domain.Collection, []domain.Entry, error)
	OpsPendingRenames(ctx context.Context) ([]domain.PendingRename, error)
	OpsTodoState(ctx context.Context, id string) (string, error)
}

type SquadObservationRepository interface {
	BindSquadConversation(ctx context.Context, launchID, conversationID string) error
	PendingSquadLaunchesAfter(ctx context.Context, createdAt int64, id string) ([]store.PendingSquadLaunch, error)
	RebindSquadConversation(ctx context.Context, launchID, terminalID, conversationID string) error
	RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error
}

type StarterSquadRepository interface {
	FailSquadLaunch(ctx context.Context, launchID string) error
	PrepareSquadLaunch(ctx context.Context, document json.RawMessage) (store.SquadLaunch, error)
	PrepareSquadResume(ctx context.Context, conversationID string) (store.SquadLaunch, error)
	RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error
	SquadSnapshotForConversation(ctx context.Context, conversationID string) (json.RawMessage, string, bool, error)
}

type UsageHandoverRepository interface {
	ListOpened(ctx context.Context, table string, limit int) ([]store.Opened, error)
}

type UsageRepository interface {
	BrokerTasksDispatchedBy(ctx context.Context, session string, from, to time.Time) ([]store.UsageTaskRef, error)
	PruneUsageDaily(ctx context.Context, now time.Time) error
	SaveUsageRow(ctx context.Context, r store.UsageRow) error
	UsageDaily(ctx context.Context, since, until string) ([]store.UsageDailyRow, error)
	UsageDailyCoverage(ctx context.Context) (read, total, evicted int64, err error)
	UsageDailyEvictedInRange(ctx context.Context, since, until string) (n int64, err error)
	UsageOverviewTasks(ctx context.Context, since, until time.Time) ([]store.UsageOverviewTask, error)
	UsageRowsForConversations(ctx context.Context, conversations []string) ([]store.UsageRow, error)
	UsageRowsForRootAssignments(ctx context.Context, ids []string) ([]store.UsageRow, error)
	UsageRowsForTask(ctx context.Context, taskID string) ([]store.UsageRow, error)
	UsageRowsReadSince(ctx context.Context, since time.Time) ([]store.UsageRow, error)
	UsageRowsWithParents(ctx context.Context, parents []string) ([]store.UsageRow, error)
}

type WorkV2Writer interface {
	WriteWorkV2(ctx context.Context, fn func(*store.WorkV2Tx) error) error
}

type UsageWorkItems interface {
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	WorkV2Steps(ctx context.Context, workID string) ([]work.StepV2, error)
	WorkV2DoneSince(ctx context.Context, since time.Time, limit int) ([]work.ItemV2, bool, error)
}

type UsageWorkAssignments interface {
	WorkV2Assignments(ctx context.Context, workID string) ([]work.AssignmentV2, error)
}

type UsageWorkCursors interface {
	AddWorkCursors(ctx context.Context, marker *store.WorkCursor, rows []store.WorkCursor) (int64, error)
	WorkCursorsAwaitingSettlement(ctx context.Context, behind string, limit int) ([]store.WorkCursor, error)
	WorkCursorEndsWithoutSessions(ctx context.Context, kind string, since time.Time, limit int) ([]store.WorkCursor, error)
	WorkCursorsBetween(ctx context.Context, since, until time.Time, limit int) ([]store.WorkCursor, bool, error)
}

type UsageWorkRepositories struct {
	Items       UsageWorkItems
	Assignments UsageWorkAssignments
	Cursors     UsageWorkCursors
}
