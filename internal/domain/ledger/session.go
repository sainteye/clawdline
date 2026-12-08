package ledger

import (
	"time"
)

// PauseRow is the receiver's durable coordination receipt. Delivery is never
// confused with observation or the receiver's safe-point acknowledgement.
type PauseRow struct {
	Target, ID, Requester, Reason, WakeCondition string
	AcceptedAt, DeliveredAt, ObservedAt, SafeAt  time.Time
	WakeRequestedAt, WakeDeliveredAt, ResumedAt  time.Time
	DeliveryError, WakeError                     string
}

// ArchiveRow is one archived conversation.
type ArchiveRow struct {
	ConversationID string
	Assistant      string
	CWD            string
	Place          string
	// Title is the label the Session row showed when it was archived.
	Title string
	// Persona is the built-in persona the Session was launched with; empty
	// for none.
	Persona    string
	Backend    string
	ArchivedAt time.Time
}

// The two answers a person can give about a row. A row with neither is still
// on offer.
const (
	RestoreRestored  = "restored"
	RestoreDismissed = "dismissed"
)

// RestoreRow is one conversation that was open in one boot.
type RestoreRow struct {
	ConversationID string
	Assistant      string
	CWD            string
	Place          string
	Title          string
	Backend        string
	// Persona is the built-in persona the session's command line was
	// launched with, as the reading saw it; empty for none. Restoring the
	// conversation launches it with the same one.
	Persona   string
	FirstSeen time.Time
	LastSeen  time.Time
	// Resolution is empty, RestoreRestored or RestoreDismissed.
	Resolution string
	ResolvedAt time.Time
	// GoneAt is when the first complete reading that no longer showed the
	// conversation was taken; zero while it is open.
	GoneAt time.Time
	// ClosedAt is when the person closed it through this daemon; zero when
	// they did not, or when it was open again afterwards.
	ClosedAt time.Time
}

// RestoreBoot is one boot this store has rows, or had a reading, for.
type RestoreBoot struct {
	ID        string
	FirstSeen time.Time
	LastSeen  time.Time
}

// BootReading is one complete reading of the machine, as RecordBoot keeps it.
type BootReading struct {
	Boot string
	// Rows is every conversation the reading showed.
	Rows []RestoreRow
	// At is when the reading is recorded. ScannedAt is when the scan behind
	// it began; zero is At.
	At, ScannedAt time.Time
	// KeepBoots is how many of the most recently seen boots are kept, Boot
	// among them; KeepRows how many rows one boot keeps.
	KeepBoots, KeepRows int
	// Unread are the backends the reading did not look at (a terminal the
	// person turned off). A row of one of them that the reading does not
	// show is left as it is: not shown is not gone when nobody looked.
	Unread []string
}
