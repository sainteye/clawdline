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
var ErrEffectTaken = taskstore.ErrEffectTaken
var ErrGateRespawnExists = taskstore.ErrGateRespawnExists
var ErrNoNotice = taskstore.ErrNoNotice
var ErrRootLandingsFull = taskstore.ErrRootLandingsFull
var ErrTaskExists = taskstore.ErrTaskExists

type LeaseChange = taskstore.LeaseChange
type LeaseRow = taskstore.LeaseRow
type LeaseState = taskstore.LeaseState
type NoticeCounts = taskstore.NoticeCounts
type NoticeExpect = taskstore.NoticeExpect
type OutboxCounts = taskstore.OutboxCounts
type ReceiptClaim = taskstore.ReceiptClaim
type ReceiptOutcome = taskstore.ReceiptOutcome
type ReceiptPolicy = taskstore.ReceiptPolicy
type ReceiptUse = taskstore.ReceiptUse
type Tx = taskstore.Tx
type WaitChange = taskstore.WaitChange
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
