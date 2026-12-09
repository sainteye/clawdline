package store

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// BrokerStore groups the persistence repositories backed by one SQLite handle.
type BrokerStore struct {
	Store         *Store
	Tasks         *BrokerTaskStore
	Notices       *taskstore.NoticeStore
	Coord         *taskstore.CoordStore
	Outbox        *taskstore.OutboxStore
	Receipts      *taskstore.ReceiptStore
	Handovers     *proposalstore.HandoverStore
	Resources     *usagestore.ResourceStore
	Launches      *squadstore.LaunchStore
	WorkBoard     *BrokerWorkBoardStore
	WorkItems     *BrokerWorkItemStore
	Workflow      *workstore.WorkflowStore
	SessionBoards *sessionstore.BoardStore
	Sessions      *sessionstore.Store
}

func NewBrokerStore(st *Store) *BrokerStore {
	db := st.DB()
	return &BrokerStore{
		Store:         st,
		Tasks:         &BrokerTaskStore{TaskStore: st.Tasks.Broker},
		Notices:       st.Tasks.Notices,
		Coord:         st.Tasks.Coord,
		Outbox:        st.Tasks.Outbox,
		Receipts:      st.Tasks.Receipts,
		Handovers:     proposalstore.NewHandover(db),
		Resources:     usagestore.NewResource(db),
		Launches:      squadstore.NewLaunch(db),
		WorkBoard:     &BrokerWorkBoardStore{BoardStore: &st.Work.Board},
		WorkItems:     &BrokerWorkItemStore{ItemStore: &st.Work.Items},
		Workflow:      &st.Work.Workflow,
		SessionBoards: sessionstore.NewBoard(db),
		Sessions:      sessionstore.New(db),
	}
}

// BrokerTaskStore adapts taskstore.TaskStore transaction callbacks to ports.BrokerTaskTx.
type BrokerTaskStore struct {
	*taskstore.TaskStore
}

type brokerTaskTx struct{ *taskstore.Tx }

func (t brokerTaskTx) Todo(id string) (ledger.TodoRow, error) { return t.Todos().Todo(id) }
func (t brokerTaskTx) PutTodo(next work.Todo, prev *ledger.TodoRow, events ...ledger.Event) error {
	return t.Todos().PutTodo(next, prev, events...)
}

func (s *BrokerTaskStore) CreateBrokerTaskTx(ctx context.Context, row ledger.BrokerRow, events []ledger.Event, effects []ledger.Effect, also func(ports.BrokerTaskTx) error) ([]int64, error) {
	if also == nil {
		return s.TaskStore.CreateBrokerTaskTx(ctx, row, events, effects, nil)
	}
	return s.TaskStore.CreateBrokerTaskTx(ctx, row, events, effects, func(tx *taskstore.Tx) error {
		return also(brokerTaskTx{tx})
	})
}

func (s *BrokerTaskStore) UpdateBrokerTask(ctx context.Context, id string, change func(ports.BrokerTaskTx, ledger.BrokerRow) (*ledger.BrokerWrite, error)) (ledger.BrokerRow, []int64, error) {
	return s.TaskStore.UpdateBrokerTask(ctx, id, func(tx *taskstore.Tx, row ledger.BrokerRow) (*ledger.BrokerWrite, error) {
		return change(brokerTaskTx{tx}, row)
	})
}

// BrokerWorkBoardStore adapts workstore.BoardStore transaction callbacks to ports.BrokerWorkTx.
type BrokerWorkBoardStore struct {
	*workstore.BoardStore
}

func (s *BrokerWorkBoardStore) WriteWork(ctx context.Context, fn func(ports.BrokerWorkTx) error) error {
	return s.BoardStore.WriteWork(ctx, func(tx *workstore.WorkTx) error { return fn(tx) })
}

// BrokerWorkItemStore adapts workstore.ItemStore transaction callbacks to ports.BrokerWorkV2Tx.
type BrokerWorkItemStore struct {
	*workstore.ItemStore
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

func (s *BrokerWorkItemStore) WriteWorkV2(ctx context.Context, fn func(ports.BrokerWorkV2Tx) error) error {
	return s.ItemStore.WriteWorkV2(ctx, func(tx *workstore.WorkV2Tx) error { return fn(brokerWorkV2Tx{tx}) })
}
