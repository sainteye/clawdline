package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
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
	PendingSquadLaunchesAfter(ctx context.Context, createdAt int64, id string) ([]ledger.PendingSquadLaunch, error)
	RebindSquadConversation(ctx context.Context, launchID, terminalID, conversationID string) error
	RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error
}

type StarterSquadRepository interface {
	FailSquadLaunch(ctx context.Context, launchID string) error
	PrepareSquadLaunch(ctx context.Context, document json.RawMessage) (ledger.SquadLaunch, error)
	PrepareSquadResume(ctx context.Context, conversationID string) (ledger.SquadLaunch, error)
	RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error
	SquadSnapshotForConversation(ctx context.Context, conversationID string) (json.RawMessage, string, bool, error)
}

type UsageHandoverRepository interface {
	ListOpened(ctx context.Context, table string, limit int) ([]ledger.Opened, error)
}

type UsageRepository interface {
	BrokerTasksDispatchedBy(ctx context.Context, session string, from, to time.Time) ([]ledger.UsageTaskRef, error)
	PruneUsageDaily(ctx context.Context, now time.Time) error
	SaveUsageRow(ctx context.Context, r ledger.UsageRow) error
	UsageDaily(ctx context.Context, since, until string) ([]ledger.UsageDailyRow, error)
	UsageDailyCoverage(ctx context.Context) (read, total, evicted int64, err error)
	UsageDailyEvictedInRange(ctx context.Context, since, until string) (n int64, err error)
	UsageOverviewTasks(ctx context.Context, since, until time.Time) ([]ledger.UsageOverviewTask, error)
	UsageRowsForConversations(ctx context.Context, conversations []string) ([]ledger.UsageRow, error)
	UsageRowsForRootAssignments(ctx context.Context, ids []string) ([]ledger.UsageRow, error)
	UsageRowsForTask(ctx context.Context, taskID string) ([]ledger.UsageRow, error)
	UsageRowsReadSince(ctx context.Context, since time.Time) ([]ledger.UsageRow, error)
	UsageRowsWithParents(ctx context.Context, parents []string) ([]ledger.UsageRow, error)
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
	AddWorkCursors(ctx context.Context, marker *ledger.WorkCursor, rows []ledger.WorkCursor) (int64, error)
	WorkCursorsAwaitingSettlement(ctx context.Context, behind string, limit int) ([]ledger.WorkCursor, error)
	WorkCursorEndsWithoutSessions(ctx context.Context, kind string, since time.Time, limit int) ([]ledger.WorkCursor, error)
	WorkCursorsBetween(ctx context.Context, since, until time.Time, limit int) ([]ledger.WorkCursor, bool, error)
}

type UsageWorkRepositories struct {
	Items       UsageWorkItems
	Assignments UsageWorkAssignments
	Cursors     UsageWorkCursors
}
