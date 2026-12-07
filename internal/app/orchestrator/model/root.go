package model

import (
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// openedSession is a tab this broker opened for somebody who is not its child.
type OpenedSession struct {
	TerminalID string `json:"terminal_id"`
	Backend    string `json:"backend"`
	OpenedAt   int64  `json:"opened_at"`
	// AutoCompactWindow is the window a Claude session was opened with, 0
	// for none; null for Codex, which is never given one, and on a record
	// from before it was kept (compact.go).
	AutoCompactWindow *int64 `json:"auto_compact_window"`
}

// Assignment is the five things a Feature Root is briefed with, and nothing
// else.
type Assignment struct {
	Objective          string `json:"objective"`
	Scope              string `json:"scope"`
	Constraints        string `json:"constraints"`
	RelevantReferences string `json:"relevant_references"`
	Acceptance         string `json:"acceptance"`
}

// RootAssignment is one Feature Root as this broker keeps it. It carries no
// child lineage: no task, parent, secret, timeout, result or landing — the
// role contract says so, and a reader must be able to tell by its shape.
type RootAssignment struct {
	ID              string `json:"id"`
	RequestID       string `json:"request_id"`
	Assistant       string `json:"assistant"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ProjectDir      string `json:"project_dir"`
	Label           string `json:"label"`
	// AgentNamed distinguishes a Root's own task name from the Board title
	// that was used before the Root had read its assignment.
	AgentNamed bool           `json:"agent_named,omitempty"`
	State      string         `json:"state"`
	Assignment Assignment     `json:"assignment"`
	CreatedAt  int64          `json:"created_at"`
	Ownership  string         `json:"ownership"`
	Executor   *OpenedSession `json:"executor,omitempty"`
	BriefPath  string         `json:"brief_path"`
	Persona    string         `json:"persona,omitempty"`
	// BriefLanguage preserves the launch preference through a startup dialog.
	BriefLanguage string `json:"brief_language,omitempty"`
	// BriefAttemptedAt is durable before the keystroke (O5).
	BriefAttemptedAt int64  `json:"brief_attempted_at,omitempty"`
	BriefedAt        int64  `json:"briefed_at,omitempty"`
	Failure          string `json:"failure,omitempty"`
	// Closure is a separate receipt: briefed remains a launch state.
	Closure *RootAssignmentClosure `json:"closure,omitempty"`
	// Cleanup is a fresh, read-only projection, never stored with the row.
	Cleanup *RootCleanupEligibility `json:"cleanup,omitempty"`
	// AwaitingDialogSince is when the briefing stopped on a dialog, zero when
	// it never did (root_dialog.go).
	AwaitingDialogSince int64 `json:"awaiting_dialog_since,omitempty"`
	// BotOwner is the Bot that opened this Root, nil for every other door.
	BotOwner *RootBotOwner `json:"bot_owner,omitempty"`
}

// RootAssignmentClosure records a close or a proved absence of this
// assignment's executor. Only a safe close supplies completion evidence.
type RootAssignmentClosure struct {
	TerminalID     string `json:"terminal_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	Method         string `json:"method"`
	Forced         bool   `json:"forced"`
	Safe           bool   `json:"safe"`
	ClosedAt       int64  `json:"closed_at"`
}

// RootCleanupEligibility keeps the independent cleanup gates visible. There
// is no aggregate deletion grant; registered resources have independent plans.
type RootCleanupEligibility struct {
	Eligible     bool   `json:"eligible"`
	Reason       string `json:"reason"`
	NextOwner    string `json:"next_owner"`
	Completion   bool   `json:"completion"`
	Owner        string `json:"owner"`
	Scratch      string `json:"scratch"`
	Preservation string `json:"preservation"`
}

// RootBotOwner records which Bot, turn and request opened a Root, so the
// opening Bot can be told once when the Root reports delivery.
type RootBotOwner struct {
	Fence         pa.Fence                   `json:"fence"`
	TurnID        string                     `json:"turn_id"`
	Command       pa.Command                 `json:"command"`
	RequestHash   string                     `json:"request_hash"`
	BotName       string                     `json:"bot_name,omitempty"`
	BotAppearance pa.Appearance              `json:"bot_appearance,omitzero"`
	BoardItemID   string                     `json:"board_item_id,omitempty"`
	AutoClose     *bool                      `json:"auto_close,omitempty"`
	PeerDispatch  pa.PeerDispatchAttribution `json:"peer_dispatch,omitzero"`
	PeerOrigin    bool                       `json:"peer_origin,omitempty"`
	Reminders     RootReminderConditions     `json:"reminders,omitempty"`
	// DeliveredAt is when the opening Bot accepted the delivery notice; it
	// is set on the stored row only, never in a request.
	DeliveredAt         int64                `json:"delivered_at,omitempty"`
	DeliveryID          string               `json:"delivery_id,omitempty"`
	DeliverySummary     string               `json:"delivery_summary,omitempty"`
	DeliveryClose       session.ReportClose  `json:"delivery_close,omitzero"`
	DeliveryReportFiles []session.ReportFile `json:"delivery_report_files,omitempty"`
	WorkInputRevision   int64                `json:"work_input_revision,omitempty"`
	CloseRequestedFor   string               `json:"close_requested_for,omitempty"`
}

type RootReminderConditions uint8

const (
	RootUnreportedIdle RootReminderConditions = 1 << iota
	RootUnreportedStuck
	RootUnreportedLanded
)

// Root Assignment states, the Swift app's (OrchestratorRootAssignmentShape.swift:23-26)
// less the three this daemon does not observe yet (`prompt_ready` is folded
// into the wait, `active` and `inactive` are a session list's reading).
const (
	AssignmentAccepted       = "accepted"
	AssignmentTerminalOpened = "terminal_opened"
	AssignmentBriefed        = "briefed"
	AssignmentFailed         = "failed"
	// AssignmentAwaitingDialog is a Feature Root whose first screen was a
	// dialog, left in its tab for a person to answer (root_dialog.go).
	AssignmentAwaitingDialog = "awaiting_dialog"
)
