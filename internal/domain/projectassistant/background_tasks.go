package projectassistant

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/work"
)

const (
	MaxBackgroundPending        = 20
	DefaultBackgroundThreads    = 3
	MaxBackgroundThreads        = 6
	MaxRoutineBackgroundThreads = 2
	MaxRoutineBackgroundPending = 20
	MaxRetainedRoutineWorkers   = 30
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
type DiscoveryTask struct {
	Round   work.DiscoveryRound `json:"round"`
	Project ProjectScope        `json:"project"`
	Path    string              `json:"path"`
}

// RoutineTask links a background worker thread to an isolated routine run
// owned by its parent Bot. Schedule, timeout, retry and event state remain
// authoritative on the parent's Routine and RoutineRun records.
type RoutineTask struct {
	RoutineID    string `json:"routine_id"`
	RoutineRunID string `json:"routine_run_id"`
}

// RoutineBackgroundTaskID deterministically names the background task for an
// isolated routine run so admission and worker lookup are idempotent.
func RoutineBackgroundTaskID(runID string) string {
	return "routine-" + runID
}

type BackgroundTask struct {
	Discovery       *DiscoveryTask `json:"discovery,omitempty"`
	Routine         *RoutineTask   `json:"routine,omitempty"`
	ID              string         `json:"id"`
	Fence           Fence          `json:"fence"`
	OriginTurnID    string         `json:"origin_turn_id"`
	ExchangeID      string         `json:"exchange_id,omitempty"`
	OriginMessageID string         `json:"origin_message_id"`
	Title           string         `json:"title"`
	SenderName      string         `json:"sender_name,omitempty"`
	Brief           string         `json:"brief"`
	CreatedAt       time.Time      `json:"created_at"`
	// Supplements admitted before the worker is created, in admission order.
	Supplements []ExchangeSupplementInput `json:"supplements,omitempty"`
}

type ExchangeSupplementInput struct {
	TurnID    string    `json:"turn_id"`
	Requester string    `json:"requester"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
	Hops      int       `json:"hops,omitempty"`
}

// BackgroundBriefTurnID identifies the initial Bot-authored task in its thread.
func BackgroundBriefTurnID(taskID string) string {
	return taskID + "-initial"
}

func ValidateBackgroundBrief(title, brief string) error {
	if !validBackgroundTitle(title) {
		return &Failure{Code: Invalid, Field: "background_title"}
	}
	if err := ValidateMessage(brief); err != nil {
		return &Failure{Code: Code(err), Field: "background_brief"}
	}
	return nil
}

func validBackgroundTitle(title string) bool {
	return title != "" && title == strings.TrimSpace(title) && !strings.ContainsAny(title, "\r\n") &&
		utf8.ValidString(title) && utf8.RuneCountInString(title) <= MaxNameRunes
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
	SenderName      string
	State           string
	Activity        string
	Worker          *BotKey
	OriginMessageID string
	StartedAt       *time.Time
	EndedAt         *time.Time
}
