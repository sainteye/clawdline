package brokerstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// StoreRepos groups the narrow persistence repositories used by the broker.
// Each field carries one cohesive repository surface instead of one combined
// interface.
type StoreRepos struct {
	Events        BrokerEventRepository
	Tasks         BrokerTaskRepository
	Notices       BrokerNoticeRepository
	Coord         BrokerCoordinationRepository
	Outbox        BrokerOutboxRepository
	Receipts      BrokerReceiptRepository
	Handovers     HandoverRepository
	Resources     ResourceRepository
	SessionBoards SessionBoardRepository
	SessionPauses SessionPauseRepository
	Launches      SquadLaunchRepository
	WorkBoard     BrokerWorkBoardRepository
	WorkItems     BrokerWorkItemRepository
	Todos         BrokerTodoRepository
	Workflow      BrokerWorkflowRepository
}

func (s *StoreRepos) EffectStore() outboxsvc.EffectStore {
	if s == nil {
		return outboxsvc.EffectStore{}
	}
	return outboxsvc.EffectStore{Outbox: s.Outbox, Receipts: s.Receipts}
}

func (s *StoreRepos) LedgerStore() outboxsvc.LedgerStore {
	if s == nil {
		return outboxsvc.LedgerStore{}
	}
	return outboxsvc.LedgerStore{Tasks: s.Tasks, Notices: s.Notices}
}

func (s *StoreRepos) LineStore() outboxsvc.LineStore {
	if s == nil {
		return outboxsvc.LineStore{}
	}
	return outboxsvc.LineStore{Board: s.WorkBoard, Items: s.WorkItems}
}

func (s *StoreRepos) MessageStore() outboxsvc.MessageStore {
	if s == nil {
		return outboxsvc.MessageStore{}
	}
	return outboxsvc.MessageStore{Receipts: s.Receipts, Outbox: s.Outbox}
}

func (s *StoreRepos) NoticeLedger() outboxsvc.NoticeLedger {
	if s == nil {
		return outboxsvc.NoticeLedger{}
	}
	return outboxsvc.NoticeLedger{Coord: s.Coord, Notices: s.Notices}
}

func (s *StoreRepos) CompletionReader() outboxsvc.CompletionReader {
	if s == nil {
		return outboxsvc.CompletionReader{}
	}
	return outboxsvc.CompletionReader{Notices: s.Notices, Coord: s.Coord}
}

func (s *StoreRepos) ResourceStore() resourcesvc.Store {
	if s == nil {
		return resourcesvc.Store{}
	}
	return resourcesvc.Store{
		Events:    s.Events,
		Coord:     s.Coord,
		Receipts:  s.Receipts,
		Resources: s.Resources,
		Handovers: s.Handovers,
	}
}

type rootDeliveryJournal struct {
	HandoverRepository
	BrokerEventRepository
}

func (s *StoreRepos) RootDeliveryJournal() botsvc.RootDeliveryJournal {
	if s == nil || s.Handovers == nil || s.Events == nil {
		return nil
	}
	return rootDeliveryJournal{HandoverRepository: s.Handovers, BrokerEventRepository: s.Events}
}

type rootSweepJournal struct {
	botsvc.RootCloseJournal
	botsvc.RootAssignmentJournal
	botsvc.RootReminderJournal
	botsvc.CloseNoticeJournal
}

func (s *StoreRepos) RootSweepJournal() botsvc.RootSweepJournal {
	if s == nil || s.Handovers == nil || s.Events == nil {
		return nil
	}
	return rootSweepJournal{
		RootCloseJournal:      s.Handovers,
		RootAssignmentJournal: s.Handovers,
		RootReminderJournal:   s.Handovers,
		CloseNoticeJournal:    s.Events,
	}
}

type BrokerEventRepository interface {
	Append(ctx context.Context, e ledger.Event) error
	AppendWithEffects(ctx context.Context, e ledger.Event, effects ...ledger.Effect) ([]int64, error)
	LatestEvents(ctx context.Context, kind string, subjects []string) (map[string]ledger.Event, error)
	PruneDoneEffects(ctx context.Context, now time.Time, keepLatest []string) (int64, error)
	PruneReceiptTombstones(ctx context.Context, now time.Time) (int64, error)
	Reading(dir string) capacity.Reading
}

type BrokerTaskRepository interface {
	AppendBrokerNote(ctx context.Context, taskID, note string) (ledger.BrokerNote, bool, error)
	BrokerNotes(ctx context.Context, taskID string, limit int) ([]ledger.BrokerNote, error)
	BrokerNoticesFor(ctx context.Context, ids []string) (map[string]ledger.BrokerNotice, error)
	BrokerTask(ctx context.Context, id string) (ledger.BrokerRow, error)
	BrokerTaskHeads(ctx context.Context) ([]ledger.BrokerHead, error)
	BrokerTaskHeadsSince(ctx context.Context, since time.Time) ([]ledger.BrokerHead, error)
	BrokerTaskRecords(ctx context.Context, ids []string) (map[string]ledger.BrokerRow, error)
	BrokerTasksForWorker(ctx context.Context, conversation string) ([]ledger.BrokerRow, error)
	BrokerTasksInState(ctx context.Context, states []string) ([]ledger.BrokerRow, error)
	BrokerTasksOwingLanding(ctx context.Context) ([]ledger.BrokerRow, error)
	BrokerTaskTally(ctx context.Context) (ledger.BrokerTally, error)
	CreateBrokerTaskTx(ctx context.Context, row ledger.BrokerRow, events []ledger.Event, effects []ledger.Effect,
		also func(tx ports.BrokerTaskTx) error) ([]int64, error)
	HasBrokerNote(ctx context.Context, taskID, note string) (bool, error)
	NotificationCounts(ctx context.Context, taskID string) (perTask, perHour int, err error)
	RecordNotification(ctx context.Context, taskID, title, body string) (perTask, perHour int, err error)
	RootLandings(ctx context.Context, workID string, limit int) ([]ledger.RootLanding, error)
	SaveBrokerTaskWithNotice(ctx context.Context, row ledger.BrokerRow, notice *ledger.BrokerNotice, events []ledger.Event) error
	UpdateBrokerTask(ctx context.Context, id string, change func(tx ports.BrokerTaskTx, row ledger.BrokerRow) (*ledger.BrokerWrite, error)) (ledger.BrokerRow, []int64, error)
}

type BrokerCoordinationRepository interface {
	CompletionNotices(ctx context.Context, since time.Time, all bool, limit int) ([]ledger.BrokerNotice, error)
	Coordinator(ctx context.Context) (*coordinator.Record, ledger.CoordinatorStatus, error)
	DecideLease(ctx context.Context, resource, key string, decide func(ledger.LeaseState) (ledger.LeaseChange, error)) error
	DecideWaits(ctx context.Context, decide func(open []ledger.WaitRow) (ledger.WaitChange, error)) ([]int64, error)
	Lease(ctx context.Context, resource, key string) (ledger.LeaseState, error)
	Leases(ctx context.Context) ([]ledger.LeaseState, error)
	OpenWaits(ctx context.Context) ([]ledger.WaitRow, error)
	UpdateBrokerNoticeWith(ctx context.Context, expect ledger.NoticeExpect, next ledger.BrokerNotice, events []ledger.Event, effects []ledger.Effect) (bool, []int64, error)
	WaitByID(ctx context.Context, id string) (ledger.WaitRow, error)
}

type BrokerOutboxRepository interface {
	AdoptEffects(ctx context.Context) ([]ledger.Effect, error)
	AppendEffectTx(ctx context.Context, tx *sql.Tx, effect ledger.Effect) error
	Effects(ctx context.Context, kind, subject string) ([]ledger.Effect, error)
	FinishEffect(ctx context.Context, id int64, state, outcome string, events []ledger.Event, receipt *receipt.Answer) error
	OwnOpenEffects(ctx context.Context) ([]ledger.Effect, error)
	Owner() string
	OwnerGone(name string) bool
	RecordIntent(ctx context.Context, events []ledger.Event, effects []ledger.Effect) ([]int64, error)
	StartEffect(ctx context.Context, id int64) (ledger.Effect, error)
}

type BrokerReceiptRepository interface {
	ClaimReceipt(ctx context.Context, k receipt.Key, digest string, p receipt.Policy, now time.Time) (receipt.Claim, error)
	CompleteReceipt(ctx context.Context, k receipt.Key, a receipt.Answer) error
	ExpireReceipts(ctx context.Context, scope string, p receipt.Policy, now time.Time) (int64, error)
	LookupReceipt(ctx context.Context, k receipt.Key) (receipt.Claim, error)
	ReleaseReceipt(ctx context.Context, key receipt.Key) error
}

type BrokerNoticeRepository interface {
	BrokerNotice(ctx context.Context, taskID string) (ledger.BrokerNotice, error)
	BrokerNotices(ctx context.Context) (map[string]ledger.BrokerNotice, error)
	DueBrokerNotices(ctx context.Context, now time.Time, limit int) ([]ledger.BrokerNotice, error)
}

type HandoverRepository interface {
	CreateOpened(ctx context.Context, table string, o ledger.Opened, events []ledger.Event) error
	CreateOpenedWithReceipt(ctx context.Context, table string, o ledger.Opened, events []ledger.Event, key receipt.Key, answer receipt.Answer) error
	LatestRootAssignmentsForTerminals(ctx context.Context, terminals []string) ([]ledger.Opened, error)
	Lingers(ctx context.Context) ([]ledger.Linger, error)
	ListOpened(ctx context.Context, table string, limit int) ([]ledger.Opened, error)
	ListOpenedIn(ctx context.Context, table, state string, limit int) ([]ledger.Opened, error)
	MarkReclaim(ctx context.Context, r ledger.Reclaim, event *ledger.Event) (fresh bool, err error)
	PendingBoardHandoffs(ctx context.Context, limit int) ([]ledger.Opened, error)
	PendingBotRootClosures(ctx context.Context, after string, limit int) ([]json.RawMessage, string, error)
	ReadOpened(ctx context.Context, table, id string) (ledger.Opened, error)
	ReclaimOf(ctx context.Context, task, subject string) (ledger.Reclaim, error)
	Reclaims(ctx context.Context) ([]ledger.Reclaim, error)
	TakeLinger(ctx context.Context, task string, events []ledger.Event, effects []ledger.Effect) ([]int64, error)
	UpdateOpened(ctx context.Context, table, id string, change func(ledger.Opened) (*ledger.Opened, []ledger.Event, error)) (ledger.Opened, error)
	UpdateOpenedWithEffects(ctx context.Context, table, id string, change func(ledger.Opened) (*ledger.Opened, []ledger.Event, []ledger.Effect, error)) (ledger.Opened, []int64, error)
	UpdateRootWithEffectState(ctx context.Context, id, kind string, change func(ledger.Opened, string) (*ledger.Opened, []ledger.Event, []ledger.Effect, error)) (ledger.Opened, []int64, error)
}

type ResourceRepository interface {
	taskresources.ResourceRepository
	GoCachesByOwner(ctx context.Context, kind, id string) ([]ledger.GoCache, error)
	MarkGoCacheCleanup(ctx context.Context, path, kind, id, outcome, reason string, at time.Time) error
	RegisterGoCache(ctx context.Context, c ledger.GoCache) error
	TaskResourceSourcePage(ctx context.Context, after string) ([]ledger.BrokerRow, string, error)
}

type SessionBoardRepository interface {
	ActiveSessionBoardIDs(ctx context.Context, project, actor string) ([]string, error)
}

type SessionPauseRepository interface {
	DecidePause(ctx context.Context, target string,
		decide func(*ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error)) (ledger.PauseRow, []int64, error)
	Pause(ctx context.Context, id string) (ledger.PauseRow, error)
}

type SquadLaunchRepository interface {
	AuthenticateSquadActor(ctx context.Context, capability string) (ledger.SquadActor, bool, error)
	BindSquadConversation(ctx context.Context, launchID, conversationID string) error
	FailSquadLaunch(ctx context.Context, launchID string) error
	PrepareSquadLaunch(ctx context.Context, document json.RawMessage) (ledger.SquadLaunch, error)
	RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error
	SquadHasLaunchForSession(ctx context.Context, terminalID, conversationID string) (bool, error)
	SquadSnapshotForConversation(ctx context.Context, conversationID string) (json.RawMessage, string, bool, error)
}

type BrokerWorkItemRepository interface {
	WriteWorkV2(ctx context.Context, fn func(ports.BrokerWorkV2Tx) error) error
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error)
}

type BrokerWorkBoardRepository interface {
	WriteWork(ctx context.Context, fn func(ports.BrokerWorkTx) error) error
	WorkItem(ctx context.Context, id string) (work.Item, error)
}

type BrokerTodoRepository interface {
	TasksWithoutTodo(ctx context.Context, origin work.TodoOrigin) ([]string, error)
	OutstandingTodos(ctx context.Context) ([]ledger.TodoRow, error)
	TodoCounts(ctx context.Context, owner string) (map[work.TodoState]int, error)
	Todos(ctx context.Context, q ledger.TodoQuery) ([]ledger.TodoRow, error)
}

type BrokerWorkflowRepository interface {
	RecordWorkflowTerminal(ctx context.Context, launchID, terminalID string) error
	BindWorkflowConversation(ctx context.Context, launchID, terminalID, conversationID string) error
}
