package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/work"
)

var (
	errOutboxStoreUnavailable = errors.New("orchestrator outbox store unavailable")
	errLedgerStoreUnavailable = errors.New("orchestrator ledger store unavailable")
)

// OutboxStorePort is the narrow storage boundary needed by outbox effect
// execution, settlement, receipt release, dead-letter reporting, and push deduplication.
type OutboxStorePort interface {
	outboxEffects
	receiptReleaser
	taskNotifications
}

type outboxEffects interface {
	Effects(ctx context.Context, kind, subject string) ([]store.Effect, error)
	StartEffect(ctx context.Context, id int64) (store.Effect, error)
	FinishEffect(ctx context.Context, id int64, state, outcome string, events []store.Event, receipt *store.ReceiptAnswer) error
}

type receiptReleaser interface {
	ReleaseReceipt(ctx context.Context, key store.ReceiptKey) error
}

type taskNotifications interface {
	NotificationCounts(ctx context.Context, taskID string) (perTask, perHour int, err error)
	RecordNotification(ctx context.Context, taskID, title, body string) (perTask, perHour int, err error)
}

// LedgerReadStorePort is the narrow read-only task ledger surface used by
// Broker.Record, Broker.ledger, Broker.TaskWindow, Broker.SessionTasks, and
// ledgerSnapshot incremental sync.
type LedgerReadStorePort interface {
	taskLedgerReader
	noticeLedgerReader
}

type taskLedgerReader interface {
	BrokerTask(ctx context.Context, id string) (store.BrokerRow, error)
	BrokerTaskTally(ctx context.Context) (store.BrokerTally, error)
	BrokerTaskHeads(ctx context.Context) ([]store.BrokerHead, error)
	BrokerTaskHeadsSince(ctx context.Context, since time.Time) ([]store.BrokerHead, error)
	BrokerTaskRecords(ctx context.Context, ids []string) (map[string]store.BrokerRow, error)
	BrokerNoticesFor(ctx context.Context, ids []string) (map[string]store.BrokerNotice, error)
}

type noticeLedgerReader interface {
	BrokerNotice(ctx context.Context, taskID string) (store.BrokerNotice, error)
	BrokerNotices(ctx context.Context) (map[string]store.BrokerNotice, error)
}

type outboxRepositories struct {
	outboxEffects
	receiptReleaser
	taskNotifications
}

type ledgerReadRepositories struct {
	taskLedgerReader
	noticeLedgerReader
}

func (b *Broker) outboxStore() OutboxStorePort {
	if b.OutboxStore != nil {
		return b.OutboxStore
	}
	if b.Store != nil {
		return outboxRepositories{b.Store.Tasks.Outbox, b.Store.Tasks.Receipts, b.Store.Tasks.Broker}
	}
	return nil
}

func (b *Broker) ledgerReadStore() LedgerReadStorePort {
	if b.LedgerStore != nil {
		return b.LedgerStore
	}
	if b.Store != nil {
		return ledgerReadRepositories{b.Store.Tasks.Broker, b.Store.Tasks.Notices}
	}
	return nil
}

type HandoverRepository interface {
	CreateOpened(ctx context.Context, table string, o store.Opened, events []store.Event) error
	CreateOpenedWithReceipt(ctx context.Context, table string, o store.Opened, events []store.Event, key store.ReceiptKey, answer store.ReceiptAnswer) error
	LatestRootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]store.Opened, error)
	Lingers(ctx context.Context) ([]store.Linger, error)
	ListOpened(ctx context.Context, table string, limit int) ([]store.Opened, error)
	ListOpenedIn(ctx context.Context, table, state string, limit int) ([]store.Opened, error)
	MarkReclaim(ctx context.Context, r store.Reclaim, event *store.Event) (fresh bool, err error)
	PendingBoardHandoffs(ctx context.Context, limit int) ([]store.Opened, error)
	PendingBotRootClosures(ctx context.Context, after string, limit int) ([]json.RawMessage, string, error)
	ReadOpened(ctx context.Context, table, id string) (store.Opened, error)
	ReclaimOf(ctx context.Context, task, subject string) (store.Reclaim, error)
	Reclaims(ctx context.Context) ([]store.Reclaim, error)
	TakeLinger(ctx context.Context, task string, events []store.Event, effects []store.Effect) ([]int64, error)
	UpdateOpened(ctx context.Context, table, id string, change func(store.Opened) (*store.Opened, []store.Event, error)) (store.Opened, error)
	UpdateOpenedWithEffects(ctx context.Context, table, id string, change func(store.Opened) (*store.Opened, []store.Event, []store.Effect, error)) (store.Opened, []int64, error)
	UpdateRootWithEffectState(ctx context.Context, id, kind string, change func(store.Opened, string) (*store.Opened, []store.Event, []store.Effect, error)) (store.Opened, []int64, error)
}

type ResourceRepository interface {
	taskresources.ResourceRepository
	GoCachesByOwner(ctx context.Context, kind, id string) ([]store.GoCache, error)
	MarkGoCacheCleanup(ctx context.Context, path, kind, id, outcome, reason string, at time.Time) error
	RegisterGoCache(ctx context.Context, c store.GoCache) error
	TaskResourceSourcePage(ctx context.Context, after string) ([]store.BrokerRow, string, error)
}

type SessionBoardRepository interface {
	ActiveSessionBoardIDs(ctx context.Context, project, actor string) ([]string, error)
}

type SessionPauseRepository interface {
	DecidePause(ctx context.Context, target string,
		decide func(*store.PauseRow) (*store.PauseRow, []store.Effect, error)) (store.PauseRow, []int64, error)
	Pause(ctx context.Context, id string) (store.PauseRow, error)
}

type SquadLaunchRepository interface {
	AuthenticateSquadActor(ctx context.Context, capability string) (store.SquadActor, bool, error)
	BindSquadConversation(ctx context.Context, launchID, conversationID string) error
	FailSquadLaunch(ctx context.Context, launchID string) error
	PrepareSquadLaunch(ctx context.Context, document json.RawMessage) (store.SquadLaunch, error)
	RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error
	SquadHasLaunchForSession(ctx context.Context, terminalID, conversationID string) (bool, error)
	SquadSnapshotForConversation(ctx context.Context, conversationID string) (json.RawMessage, string, bool, error)
}

// BrokerRepositories binds domain persistence and optional outbox and ledger overrides.
type BrokerRepositories struct {
	OutboxStore      OutboxStorePort
	LedgerStore      LedgerReadStorePort
	Handover         HandoverRepository
	ResourceStore    ResourceRepository
	SquadLaunches    SquadLaunchRepository
	SessionBoards    SessionBoardRepository
	SessionPauses    SessionPauseRepository
	WorkItems        BrokerWorkItemRepository
	WorkBoard        BrokerWorkBoardRepository
	WorkTodos        BrokerTodoRepository
	WorkflowLaunches BrokerWorkflowRepository
}

type BrokerWorkItemRepository interface {
	WriteWorkV2(ctx context.Context, fn func(*store.WorkV2Tx) error) error
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error)
}

type BrokerWorkBoardRepository interface {
	WriteWork(ctx context.Context, fn func(*store.WorkTx) error) error
	WorkItem(ctx context.Context, id string) (work.Item, error)
}

type BrokerTodoRepository interface {
	TasksWithoutTodo(ctx context.Context, origin work.TodoOrigin) ([]string, error)
	OutstandingTodos(ctx context.Context) ([]store.TodoRow, error)
	TodoCounts(ctx context.Context, owner string) (map[work.TodoState]int, error)
	Todos(ctx context.Context, q store.TodoQuery) ([]store.TodoRow, error)
}

type BrokerWorkflowRepository interface {
	RecordWorkflowTerminal(ctx context.Context, launchID, terminalID string) error
	BindWorkflowConversation(ctx context.Context, launchID, terminalID, conversationID string) error
}
