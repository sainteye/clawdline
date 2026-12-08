package store

import "github.com/sainteye/clawdline/internal/adapters/taskstore"

type BrokerHead = taskstore.BrokerHead
type BrokerNote = taskstore.BrokerNote
type BrokerNotice = taskstore.BrokerNotice
type BrokerTally = taskstore.BrokerTally
type BrokerWrite = taskstore.BrokerWrite
type CoordinatorExpect = taskstore.CoordinatorExpect
type CoordinatorStatus = taskstore.CoordinatorStatus

var ErrCoordinatorExists = taskstore.ErrCoordinatorExists
var ErrNoNotice = taskstore.ErrNoNotice
var ErrRootLandingsFull = taskstore.ErrRootLandingsFull

type LeaseRow = taskstore.LeaseRow
type NoticeCounts = taskstore.NoticeCounts
type ReceiptOutcome = taskstore.ReceiptOutcome
type ReceiptPolicy = taskstore.ReceiptPolicy
type Tx = taskstore.Tx
type WaitRow = taskstore.WaitRow
type WaiterRow = taskstore.WaiterRow

const (
	CoordinatorAbsent      = taskstore.CoordinatorAbsent
	CoordinatorReady       = taskstore.CoordinatorReady
	CoordinatorCorrupt     = taskstore.CoordinatorCorrupt
	CoordinatorUnsupported = taskstore.CoordinatorUnsupported
	ReceiptNew             = taskstore.ReceiptNew
	ReceiptReplay          = taskstore.ReceiptReplay
	ReceiptMismatch        = taskstore.ReceiptMismatch
	ReceiptPending         = taskstore.ReceiptPending
	ReceiptExpired         = taskstore.ReceiptExpired
	ReceiptFull            = taskstore.ReceiptFull
	ReceiptOrphaned        = taskstore.ReceiptOrphaned
	ReceiptMissing         = taskstore.ReceiptMissing
)
