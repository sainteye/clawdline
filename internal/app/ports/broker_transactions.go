package ports

import (
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/sessionboard"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type BrokerTaskTx interface {
	PutLinger(ledger.Linger) error
	AppendEvent(ledger.Event) error
	AppendNote(taskID, note string, at time.Time) (ledger.BrokerNote, bool, error)
	BrokerBatchRows(batchID string) ([]ledger.BrokerRow, error)
	FinishEffect(id int64, state, outcome string, events []ledger.Event, answer *receipt.Answer) error
	Notice(taskID string) (ledger.BrokerNotice, error)
	Todo(id string) (ledger.TodoRow, error)
	PutTodo(next work.Todo, prev *ledger.TodoRow, events ...ledger.Event) error
}

type BrokerWorkTx interface {
	Item(id string) (work.Item, error)
	Put(prev, next work.Item, move ledger.WorkMove) error
	PriorProposals(workID, taskID string) ([]work.Proposal, error)
}

type BrokerWorkV2Tx interface {
	ActiveAssignment(workID string) (work.AssignmentV2, error)
	BrokerTask(id string) (ledger.BrokerRow, error)
	CreateAssignment(work.AssignmentV2) error
	HandOverItem(prev, next work.ItemV2, kind, actor, payload string) error
	InvalidateWorkV2VerificationAuthorization(prev, next work.ItemV2, reason string) error
	Item(id string) (work.ItemV2, error)
	PendingAssignment(workID string) (work.AssignmentV2, error)
	PlanDocuments(workID string) ([]work.DocumentV2, error)
	TransferSessionBoards(project, from string, to sessionboard.Actor, ids []string) error
	UpdateAssignment(work.AssignmentV2) error
	UpdateOpened(table, id string, change func(ledger.Opened) (*ledger.Opened, []ledger.Event, error)) (ledger.Opened, error)
}
