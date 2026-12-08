package ledger

import (
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
)

var (
	ErrWorkGateRoundsFull = errors.New("verification round detail capacity full")
	ErrWorkGateActive     = errors.New("verification round already active")
	ErrWorkGateEscalated  = errors.New("verification escalation unresolved")
)

// WorkGateAuthorization is the exact tuple that may open merging or later
// name a landing. Invalidated rows remain for audit and never authorize.
type WorkGateAuthorization struct {
	ItemID, RoundID, CriteriaDigest, CandidateCommit, CandidateTree string
	Cycle, CriteriaVersion                                          int64
	Kind, Actor, Reason                                             string
	CreatedAt, InvalidatedAt                                        time.Time
}

type WorkGateFeedback struct {
	ID, ItemID, RoundID, SessionID, Body, State string
	CreatedAt, UpdatedAt                        time.Time
}

// WorkGateEscalationRecord adds coordinator-only routing state to the public
// escalation contract. The public projection deliberately does not disclose
// session identifiers or notification internals.
type WorkGateEscalationRecord struct {
	contract.WorkGateEscalation
	ParentOwner, NotificationState, ResolutionReason string
	OwnerOfflineSince                                int64
}

type WorkGateDue struct {
	Round      contract.WorkGateRound
	Attempt    contract.WorkGateAttempt
	BaseCommit string
}
