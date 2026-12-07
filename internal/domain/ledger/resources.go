package ledger

import (
	"time"
)

// retained after removal so a restarted sweep can explain its last outcome.
type GoCache struct {
	Path        string
	OwnerKind   string
	OwnerID     string
	Purpose     string
	Rebuildable bool
	CreatedAt   time.Time
	LastOutcome string
	LastReason  string
	LastAt      time.Time
}

const TextInstructions = "instructions"

const TextSummary = "summary"
