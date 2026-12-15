package botsvc

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// BotCaller is the Bot whose own agent runs under a conversation id. It has
// no terminal: a route may accept it as a caller, never type into it.
type BotCaller struct {
	Key         pa.BotKey
	Name        string
	Assistant   string
	Directory   string
	PeerRequest bool
	// Fence, TurnID, and TurnAlive bind a Bot agent caller to the exact turn
	// that opened its native session, so a late request cannot borrow a later
	// turn's authority after a turn switch.
	Fence     pa.Fence
	TurnID    string
	TurnAlive func() bool
	// Dispatch is the running turn's own dispatch_work: `clawdline dispatch`
	// from the Bot's agent goes through the same admission, receipt and
	// chat link as the tool call. Nil: the turn has no dispatch tool.
	Dispatch func(ctx context.Context, id, title, brief string, claims []string, persona string) (pa.WorkLink, error)
}

// CallerSession projects the Bot caller without a terminal ID.
func (bot BotCaller) CallerSession(conversationID string) session.Session {
	return session.Session{ConversationID: conversationID, Assistant: session.Assistant(bot.Assistant),
		CWD: bot.Directory, Label: bot.Name}
}

// LiveCaller is LiveSession for the side of a route that only says who is
// asking: a live Session, or a Bot whose agent is running a turn under that
// conversation. The Bot's row has no terminal id, so a route that must type
// into the caller or hand it a tab keeps using LiveSession.
type WorkerReminder struct {
	TaskID          string                         `json:"task_id"`
	Round           int                            `json:"round"`
	Conversation    string                         `json:"conversation"`
	Conditions      model.WorkerReminderConditions `json:"conditions"`
	State           session.State                  `json:"state"`
	DeliveryUnknown bool                           `json:"delivery_unknown,omitempty"`
	Tail            string                         `json:"tail,omitempty"`
	Language        string                         `json:"language"`
	At              time.Time                      `json:"at"`
}

type RootReminder struct {
	AssignmentID string                       `json:"assignment_id"`
	Conversation string                       `json:"conversation"`
	Conditions   model.RootReminderConditions `json:"conditions"`
	State        session.State                `json:"state"`
	Commit       string                       `json:"commit,omitempty"`
	DevVersion   string                       `json:"dev_version,omitempty"`
	Tail         string                       `json:"tail,omitempty"`
	Language     string                       `json:"language"`
	At           time.Time                    `json:"at"`
}

type AssistantRootDelivery struct {
	AssignmentID string
	Title        string
	Summary      string
	ID           string
	Close        session.ReportClose
	ReportFiles  []session.ReportFile
	TerminalID   string
	// At is when the Root reported, the same on every retry.
	At    time.Time
	Owner model.RootBotOwner
	// LastAttempt is set when the retry window has ended.
	LastAttempt bool
}

type AssistantRootClosure struct {
	AssignmentID string
	TerminalID   string
	ClosedAt     time.Time
	Safe         bool
	Forced       bool
	Owner        model.RootBotOwner
	LastAttempt  bool
}

type WorkCloseBlocked struct {
	ID           string      `json:"id"`
	Terminal     string      `json:"terminal,omitempty"`
	ReportID     string      `json:"report_id,omitempty"`
	Link         pa.WorkLink `json:"link"`
	Conversation string      `json:"conversation"`
	Code         string      `json:"reason"`
	At           time.Time   `json:"at"`
}

type AssistantWorkSnapshot struct {
	Owner  model.AssistantOwner
	Link   pa.WorkLink
	Result string
	// LastAttempt is set by the outbox when its retry window has ended, so
	// a transient refusal of this attempt is final.
	LastAttempt bool
}
