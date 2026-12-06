package projectassistant

import (
	"strings"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// WorkEventKind says what a work message records.
type WorkEventKind string

const (
	WorkEventReport       WorkEventKind = "report"
	WorkEventResult       WorkEventKind = "result"
	WorkEventReminder     WorkEventKind = "reminder"
	WorkEventCloseBlocked WorkEventKind = "close_blocked"
)

// WorkEvent is the language-neutral record of one work message, copied from
// the work link when the message is written so an older message keeps the
// round outcome it reported even after the link moves on.
type WorkEvent struct {
	TaskID        string              `json:"task_id"`
	Kind          WorkEventKind       `json:"kind"`
	Title         string              `json:"title,omitempty"`
	Round         int                 `json:"round,omitempty"`
	Status        string              `json:"status,omitempty"`
	State         WorkState           `json:"state,omitempty"`
	Summary       string              `json:"summary,omitempty"`
	Commit        string              `json:"commit,omitempty"`
	ReportFiles   []WorkReportFile    `json:"report_files,omitempty"`
	Close         session.ReportClose `json:"close,omitzero"`
	CloseBlocker  string              `json:"close_blocker,omitempty"`
	FailureReason string              `json:"failure_reason,omitempty"`
	Reminder      string              `json:"reminder,omitempty"`
	SessionState  string              `json:"session_state,omitempty"`
}

// WorkEventFromLink records a report or result from the link as it stands
// when its message is written. summary is the worker's own text.
func WorkEventFromLink(link WorkLink, summary string) *WorkEvent {
	kind := WorkEventResult
	if link.ReportRound > 0 && link.State == WorkAwaitingDispatcher {
		kind = WorkEventReport
	}
	if len(summary) > MaxMessageBytes {
		summary = strings.ToValidUTF8(summary[:MaxMessageBytes], "")
	}
	commit := link.DeliveryCommit
	if link.State == WorkLanded && link.LandingCommit != "" {
		commit = link.LandingCommit
	}
	return &WorkEvent{TaskID: link.TaskID, Kind: kind, Title: link.Title, Round: link.ReportRound,
		Status: link.ReportStatus, State: link.State, Summary: summary, Commit: commit,
		ReportFiles: link.ReportFiles, Close: link.Close, CloseBlocker: link.CloseBlocker,
		FailureReason: link.FailureReason}
}
