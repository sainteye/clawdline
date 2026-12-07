package ledger

import (
	"errors"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// TodoQuery is one page of one owner's to-dos, newest first.
type TodoQuery struct {
	Owner string
	// States narrows the page; empty is every state.
	States []work.TodoState
	// AfterCreated and AfterID are the last row of the page before (a
	// position, not an offset): rows strictly after it in the order.
	AfterCreated int64
	AfterID      string
	Limit        int
}

var ErrNoWorkV2 = errors.New("no such v2 work item")
