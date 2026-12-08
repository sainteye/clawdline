package store

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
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
	*squadstore.LaunchStore
	*workstore.BoardStore
	*workstore.ItemStore
	*workstore.WorkflowStore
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
		LaunchStore:   squadstore.NewLaunch(db),
		BoardStore:    &st.Work.Board,
		ItemStore:     &st.Work.Items,
		WorkflowStore: &st.Work.Workflow,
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

func (s *BrokerStore) Reading(dir string) capacity.Reading {
	return s.Store.Reading(dir)
}

func (s *BrokerStore) Stats() sqlitedb.WriteStats {
	return s.Store.Stats()
}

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

func (s *BrokerStore) WriteWork(ctx context.Context, fn func(ports.BrokerWorkTx) error) error {
	return s.BoardStore.WriteWork(ctx, func(tx *workstore.WorkTx) error { return fn(tx) })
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
	return s.ItemStore.WriteWorkV2(ctx, func(tx *workstore.WorkV2Tx) error { return fn(brokerWorkV2Tx{tx}) })
}
