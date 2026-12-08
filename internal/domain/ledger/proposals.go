package ledger

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// ProposalOpenLimit is the most proposals that may wait for a person at once:
// the register's `proposals.open`. At it a new proposal is refused, and the
// work it was about stays with its to-dos — the answer a person who never
// saw it would have got anyway.
const ProposalOpenLimit = 500

// DecisionOpenLimit is the most decisions that may wait for a person at
// once: the register's `decisions.open`. At it a new decision is refused in
// the answer to the session that asked; none already asked is let go.
const DecisionOpenLimit = 256

// DigestKeepLimit is how many digests are kept: about two years of daily and
// weekly ones. Past it the oldest is let go in the transaction that writes
// the newest; every fact a digest summarised is still in `moves`, the
// proposals and the decisions.
const DigestKeepLimit = 800

// ErrNoProposal and ErrNoDecision are "no row has that id", distinct from a
// read that failed.
var (
	ErrNoProposal = errors.New("no such proposal")
	ErrNoDecision = errors.New("no such decision")
	// ErrProposalsFull and ErrDecisionsFull are a new row refused at its
	// register row's limit.
	ErrProposalsFull = errors.New("proposals full")
	ErrDecisionsFull = errors.New("decisions full")
)

// ProposalQuery is one page of proposals, newest first.
type ProposalQuery struct {
	// State narrows the page; empty is every state.
	State   work.ProposalState
	Project string
	Session string
	// AfterCreated and AfterID are the last row of the page before.
	AfterCreated int64
	AfterID      string
	Limit        int
}

// ProposalTally is what /v1/diagnostics says about proposals, counted from
// the rows — durable, and the same numbers after a restart.
type ProposalTally struct {
	// AskTrue is the proposals the server let be asked in the conversation;
	// AskFalse the ones it put in the "to confirm" area.
	AskTrue  int64
	AskFalse int64
	// AskedInline is the proposals a session reported asking in the
	// conversation, and Unprompted those of them the server had said not to
	// ask: a briefing not followed.
	AskedInline int64
	Unprompted  int64
	// ByState is every proposal by its state.
	ByState map[work.ProposalState]int64
	// OldestPending is when the proposal waiting longest was made.
	OldestPending time.Time
}

// UnproposedLine is a named line of work the rules may propose: a work id an
// owed to-do carries, with no work item and no proposal yet, and one of its
// to-dos to speak for it.
type UnproposedLine struct {
	WorkID  string
	Task    string
	Owner   string
	Title   string
	Project string
}

// DecisionQuery is one page of decisions, newest first.
type DecisionQuery struct {
	State        work.DecisionState
	Session      string
	AfterCreated int64
	AfterID      string
	Limit        int
}

// DigestRow is one digest as stored.
type DigestRow struct {
	Key       string
	Kind      work.DigestKind
	From      time.Time
	To        time.Time
	Body      json.RawMessage
	CreatedAt time.Time
}

// DigestMove is one move in a digest's window, with the item's title.
type DigestMove struct {
	WorkMove
	Title string
}
