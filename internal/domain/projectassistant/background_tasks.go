package projectassistant

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxBackgroundPending     = 20
	DefaultBackgroundThreads = 3
	MaxBackgroundThreads     = 6
)

// BackgroundConcurrency uses Codync's default for older saved Bots.
func (b Bot) BackgroundConcurrency() int {
	if b.BackgroundThreads == 0 {
		return DefaultBackgroundThreads
	}
	return b.BackgroundThreads
}

// BackgroundTask belongs to the Bot whose turn started it. Its
// brief and source message remain available when the worker's turn changes.
type BackgroundTask struct {
	ID              string    `json:"id"`
	Fence           Fence     `json:"fence"`
	OriginTurnID    string    `json:"origin_turn_id"`
	ExchangeID      string    `json:"exchange_id,omitempty"`
	OriginMessageID string    `json:"origin_message_id"`
	Title           string    `json:"title"`
	Brief           string    `json:"brief"`
	CreatedAt       time.Time `json:"created_at"`
}

// BackgroundBriefTurnID identifies the initial Bot-authored task in its thread.
func BackgroundBriefTurnID(taskID string) string {
	return taskID + "-initial"
}

func ValidateBackgroundBrief(title, brief string) error {
	if title != strings.TrimSpace(title) || title == "" || strings.ContainsAny(title, "\r\n") || !utf8.ValidString(title) || utf8.RuneCountInString(title) > MaxNameRunes {
		return &Failure{Code: Invalid, Field: "background_title"}
	}
	if err := ValidateMessage(brief); err != nil {
		return &Failure{Code: Code(err), Field: "background_brief"}
	}
	return nil
}

// CanDelegateBackground admits background work from any running turn of
// this machine. A request from another machine starts nothing here.
func CanDelegateBackground(turn Turn) bool {
	return turn.Network == nil && turn.Origin != NetworkRequestOrigin &&
		(turn.State == TurnRunning || turn.State == TurnWaitingPermission)
}

// BackgroundTaskSummary projects one item into its owner's chat. The worker
// gets its own ordinary, independently fenced transcript.
type BackgroundTaskSummary struct {
	ID              string
	Title           string
	State           string
	Activity        string
	Worker          *BotKey
	OriginMessageID string
	StartedAt       *time.Time
	EndedAt         *time.Time
}
