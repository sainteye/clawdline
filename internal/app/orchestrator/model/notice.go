package model

import "time"

type NoticeState string

const (
	NoticePending      NoticeState = "pending"
	NoticeDelivered    NoticeState = "delivered"
	NoticeAcknowledged NoticeState = "acknowledged"
	NoticeDeadLetter   NoticeState = "dead_letter"
)

// NoticeError is why one delivery attempt did not happen, or why the last pass
// held the notice back instead of typing it. The Swift app's vocabulary is
// root_missing, identity_stale, conversation_ambiguous, root_choosing,
// terminal_timeout, transport_failed and acknowledgement_timeout; this broker
// adds terminal_busy and composer_occupied, the two holds (notice.go) it keeps
// on the record rather than in memory alone, so "is there anything I have not
// been told" can be answered from `GET /v1/orchestrator/completions`.
type NoticeError struct {
	Code    string    `json:"code"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// Notice is the durable envelope for "tell the root this finished".
//
// It is a ledger rather than a flag because the thing it records is a promise
// to somebody who is not here: a line typed into a terminal is not evidence
// anybody read it, so a successful transport reschedules rather than stops, and
// only an ACK ends the sequence. Eight attempts, then dead letter — a notice
// that keeps retrying forever is a notice nobody ever has to answer.
type Notice struct {
	ID             string       `json:"notice_id"`
	State          NoticeState  `json:"state"`
	Attempts       int          `json:"attempts"`
	CreatedAt      time.Time    `json:"created_at"`
	LastAttemptAt  time.Time    `json:"last_attempt_at,omitempty"`
	NextRetryAt    time.Time    `json:"next_retry_at,omitempty"`
	DeliveredAt    time.Time    `json:"transport_delivered_at,omitempty"`
	ObservedAt     time.Time    `json:"observed_at,omitempty"`
	AcknowledgedAt time.Time    `json:"acknowledged_at,omitempty"`
	DeadLetterAt   time.Time    `json:"dead_letter_at,omitempty"`
	LastError      *NoticeError `json:"last_error,omitempty"`
	Recipient      string       `json:"recipient,omitempty"`
}

// AttemptLimit and the two ladders one notice climbs.
//
// **A notice has two waits in it, and they are not the same wait.** One is
// "nothing was typed, try again" — a root that is not on this machine yet, a
// terminal that refused the bytes. The other is "the line is on the root's
// screen, and nobody has said they read it". The Swift app's 5, 10, 20, 40, 80,
// 160, 300-second ladder was measured for the first and used for both, so a
// root that was merely busy integrating its child was told the same thing again
// five seconds later, and again ten seconds after that: the person watching saw
// one "task finished" four and five times inside a minute and asked whether the
// work had been dispatched twice.
//
// So the delivered case climbs its own ladder, with a first rung longer than a
// turn: 2, 4, 8, 16, 30, 30 … minutes. What it is waiting for is a person or an
// agent finishing what it is doing and answering, and nothing about that is
// helped by asking again inside a minute. Eight attempts in all either way, and
// then dead letter — the whole budget is about two and a half hours of
// unanswered delivery instead of ten minutes of shouting.
const (
	retryBase      = 5 * time.Second
	retryCeiling   = 300 * time.Second
	ackWaitBase    = 2 * time.Minute
	NoticeProtocol = "clawdline.notice"
	NoticeVersion  = 2
	// CompletionNoticeVersion is the version a task's completion notice and
	// its reminder are typed with (notice.go). The waits and handoff receipts
	// stay at NoticeVersion: only the completion notice changed shape.
	CompletionNoticeVersion = 3
	// ReminderKind is the `kind` of the short line typed instead of a
	// completion notice that has already reached its root's screen.
	ReminderKind = "task_reminder"
)

// RetryDelay is the wait before attempt n+1 when attempt n put nothing on the
// root's screen, given n attempts already made.
func RetryDelay(attempts int) time.Duration {
	return ladder(retryBase, retryCeiling, attempts)
}

// AckWaitDelay is the wait before the same line is typed at the same root
// again, given n attempts already made and the last one delivered.
func AckWaitDelay(attempts int, ceiling time.Duration) time.Duration {
	return ladder(ackWaitBase, ceiling, attempts)
}

// ladder doubles from base to ceiling. The shift is capped before it is taken:
// a notice re-armed by hand carries its old attempt count, and shifting a
// duration by sixty is zero rather than a long wait.
func ladder(base, ceiling time.Duration, attempts int) time.Duration {
	if attempts <= 0 {
		return 0
	}
	shift := attempts - 1
	if shift > 10 {
		shift = 10
	}
	d := base << shift
	if d > ceiling || d <= 0 {
		return ceiling
	}
	return d
}
