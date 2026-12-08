package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// BrokerStore composes the repositories backed by one SQLite handle.
type BrokerStore struct {
	Store *Store
	*taskstore.TaskStore
	*taskstore.NoticeStore
	*taskstore.CoordStore
	*taskstore.OutboxStore
	*taskstore.ReceiptStore
	*proposalstore.HandoverStore
	*usagestore.ResourceStore
	launches      *squadstore.LaunchStore
	sessionBoards *sessionstore.BoardStore
	sessions      *sessionstore.Store
}

func NewBrokerStore(st *Store) *BrokerStore {
	db := st.DB()
	return &BrokerStore{
		Store:         st,
		TaskStore:     st.Tasks.Broker,
		NoticeStore:   st.Tasks.Notices,
		CoordStore:    st.Tasks.Coord,
		OutboxStore:   st.Tasks.Outbox,
		ReceiptStore:  st.Tasks.Receipts,
		HandoverStore: proposalstore.NewHandover(db),
		ResourceStore: usagestore.NewResource(db),
		launches:      squadstore.NewLaunch(db),
		sessionBoards: sessionstore.NewBoard(db),
		sessions:      sessionstore.New(db),
	}
}

func (s *BrokerStore) Append(ctx context.Context, e ledger.Event) error {
	return s.Store.Append(ctx, e)
}

func (s *BrokerStore) AppendWithEffects(ctx context.Context, e ledger.Event, effects ...ledger.Effect) ([]int64, error) {
	return s.Store.AppendWithEffects(ctx, e, effects...)
}

func (s *BrokerStore) LatestEvents(ctx context.Context, kind string, subjects []string) (map[string]ledger.Event, error) {
	return s.Store.LatestEvents(ctx, kind, subjects)
}

func (s *BrokerStore) PruneDoneEffects(ctx context.Context, now time.Time, keepLatest []string) (int64, error) {
	return s.Store.PruneDoneEffects(ctx, now, keepLatest)
}

func (s *BrokerStore) PruneReceiptTombstones(ctx context.Context, now time.Time) (int64, error) {
	return s.Store.PruneReceiptTombstones(ctx, now)
}

func (s *BrokerStore) Reading(dir string) capacity.Reading { return s.Store.Reading(dir) }

func (s *BrokerStore) Stats() WriteStats { return s.Store.Stats() }

func (s *BrokerStore) ActiveSessionBoardIDs(ctx context.Context, project, actor string) ([]string, error) {
	return s.sessionBoards.ActiveSessionBoardIDs(ctx, project, actor)
}

func (s *BrokerStore) DecidePause(ctx context.Context, target string,
	decide func(*ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error)) (ledger.PauseRow, []int64, error) {
	return s.sessions.DecidePause(ctx, target, decide)
}

func (s *BrokerStore) Pause(ctx context.Context, id string) (ledger.PauseRow, error) {
	return s.sessions.Pause(ctx, id)
}

func (s *BrokerStore) AuthenticateSquadActor(ctx context.Context, capability string) (ledger.SquadActor, bool, error) {
	return s.launches.AuthenticateSquadActor(ctx, capability)
}

func (s *BrokerStore) BindSquadConversation(ctx context.Context, launchID, conversationID string) error {
	return s.launches.BindSquadConversation(ctx, launchID, conversationID)
}

func (s *BrokerStore) FailSquadLaunch(ctx context.Context, launchID string) error {
	return s.launches.FailSquadLaunch(ctx, launchID)
}

func (s *BrokerStore) PrepareSquadLaunch(ctx context.Context, document json.RawMessage) (ledger.SquadLaunch, error) {
	return s.launches.PrepareSquadLaunch(ctx, document)
}

func (s *BrokerStore) RecordSquadTerminal(ctx context.Context, launchID, terminalID string) error {
	return s.launches.RecordSquadTerminal(ctx, launchID, terminalID)
}

func (s *BrokerStore) SquadHasLaunchForSession(ctx context.Context, terminalID, conversationID string) (bool, error) {
	return s.launches.SquadHasLaunchForSession(ctx, terminalID, conversationID)
}

func (s *BrokerStore) SquadSnapshotForConversation(ctx context.Context, conversationID string) (json.RawMessage, string, bool, error) {
	return s.launches.SquadSnapshotForConversation(ctx, conversationID)
}

type brokerTaskTx struct{ *taskstore.Tx }

func (t brokerTaskTx) Todo(id string) (ledger.TodoRow, error) { return t.Todos().Todo(id) }
func (t brokerTaskTx) PutTodo(next work.Todo, prev *ledger.TodoRow, events ...ledger.Event) error {
	return t.Todos().PutTodo(next, prev, events...)
}

func (s *BrokerStore) CreateBrokerTaskTx(ctx context.Context, row ledger.BrokerRow, events []ledger.Event, effects []ledger.Effect, also func(ports.BrokerTaskTx) error) ([]int64, error) {
	if also == nil {
		return s.TaskStore.CreateBrokerTaskTx(ctx, row, events, effects, nil)
	}
	return s.TaskStore.CreateBrokerTaskTx(ctx, row, events, effects, func(tx *taskstore.Tx) error {
		return also(brokerTaskTx{tx})
	})
}

func (s *BrokerStore) UpdateBrokerTask(ctx context.Context, id string, change func(ports.BrokerTaskTx, ledger.BrokerRow) (*ledger.BrokerWrite, error)) (ledger.BrokerRow, []int64, error) {
	return s.TaskStore.UpdateBrokerTask(ctx, id, func(tx *taskstore.Tx, row ledger.BrokerRow) (*ledger.BrokerWrite, error) {
		return change(brokerTaskTx{tx}, row)
	})
}

func (s *BrokerStore) WorkItem(ctx context.Context, id string) (work.Item, error) {
	return s.Store.Work.Board.WorkItem(ctx, id)
}

func (s *BrokerStore) WriteWork(ctx context.Context, fn func(ports.BrokerWorkTx) error) error {
	return s.Store.Work.Board.WriteWork(ctx, func(tx *workstore.WorkTx) error { return fn(tx) })
}

func (s *BrokerStore) WorkV2Item(ctx context.Context, id string) (work.ItemV2, error) {
	return s.Store.Work.Items.WorkV2Item(ctx, id)
}

func (s *BrokerStore) WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error) {
	return s.Store.Work.Items.WorkV2ItemsPage(ctx, project, owner, status, search, afterUpdated, afterID, limit)
}

func (s *BrokerStore) TasksWithoutTodo(ctx context.Context, origin work.TodoOrigin) ([]string, error) {
	return s.Store.Work.Workflow.TasksWithoutTodo(ctx, origin)
}

func (s *BrokerStore) OutstandingTodos(ctx context.Context) ([]ledger.TodoRow, error) {
	return s.Store.Work.Workflow.OutstandingTodos(ctx)
}

func (s *BrokerStore) TodoCounts(ctx context.Context, owner string) (map[work.TodoState]int, error) {
	return s.Store.Work.Workflow.TodoCounts(ctx, owner)
}

func (s *BrokerStore) Todos(ctx context.Context, q ledger.TodoQuery) ([]ledger.TodoRow, error) {
	return s.Store.Work.Workflow.Todos(ctx, q)
}

func (s *BrokerStore) RecordWorkflowTerminal(ctx context.Context, launchID, terminalID string) error {
	return s.Store.Work.Workflow.RecordWorkflowTerminal(ctx, launchID, terminalID)
}

func (s *BrokerStore) BindWorkflowConversation(ctx context.Context, launchID, terminalID, conversationID string) error {
	return s.Store.Work.Workflow.BindWorkflowConversation(ctx, launchID, terminalID, conversationID)
}

type brokerWorkV2Tx struct{ *workstore.WorkV2Tx }

func (t brokerWorkV2Tx) Item(id string) (work.ItemV2, error) { return t.Items().Item(id) }
func (t brokerWorkV2Tx) HandOverItem(prev, next work.ItemV2, kind, actor, payload string) error {
	return t.Items().HandOverItem(prev, next, kind, actor, payload)
}
func (t brokerWorkV2Tx) ActiveAssignment(id string) (work.AssignmentV2, error) {
	return t.Assignments().ActiveAssignment(id)
}
func (t brokerWorkV2Tx) PendingAssignment(id string) (work.AssignmentV2, error) {
	return t.Assignments().PendingAssignment(id)
}
func (t brokerWorkV2Tx) CreateAssignment(a work.AssignmentV2) error {
	return t.Assignments().CreateAssignment(a)
}
func (t brokerWorkV2Tx) UpdateAssignment(a work.AssignmentV2) error {
	return t.Assignments().UpdateAssignment(a)
}
func (t brokerWorkV2Tx) InvalidateWorkV2VerificationAuthorization(prev, next work.ItemV2, reason string) error {
	return t.Gates().InvalidateWorkV2VerificationAuthorization(prev, next, reason)
}
func (t brokerWorkV2Tx) PlanDocuments(id string) ([]work.DocumentV2, error) {
	return t.Documents().PlanDocuments(id)
}

func (s *BrokerStore) WriteWorkV2(ctx context.Context, fn func(ports.BrokerWorkV2Tx) error) error {
	return s.Store.Work.Items.WriteWorkV2(ctx, func(tx *workstore.WorkV2Tx) error { return fn(brokerWorkV2Tx{tx}) })
}
