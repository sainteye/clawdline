package projectassistant

import (
	"github.com/sainteye/clawdline/internal/domain/work"
	"strings"
)

const WorkCompletionPrefix = "runtime-work-completion-"

func WorkCompletionTask(turn Turn) string {
	if turn.Origin != HostNoticeOrigin || turn.RoutineRunID != "" || turn.Room != nil || turn.Network != nil {
		return ""
	}
	id, ok := strings.CutPrefix(turn.IdempotencyKey, WorkCompletionPrefix)
	if !ok {
		return ""
	}
	task, _, _ := strings.Cut(id, "/")
	return task
}

func QueuedWorkCompletion(turn Turn) bool {
	return WorkCompletionTask(turn) != "" && turn.State == TurnQueued && turn.StartedAt == nil
}

// IsWorkReminderTurn reports whether turn is an unreported-work reminder
// (worker-reminder or root-reminder) rather than a finished work-result review.
func IsWorkReminderTurn(turn Turn) bool {
	if WorkCompletionTask(turn) == "" {
		return false
	}
	return strings.Contains(turn.IdempotencyKey, "/worker-reminder/") ||
		strings.Contains(turn.IdempotencyKey, "/reminder/")
}

// IsWorkResultTurn reports whether turn is a finished or reported work-result
// review turn (distinct from proactive unreported-work reminders).
func IsWorkResultTurn(turn Turn) bool {
	return WorkCompletionTask(turn) != "" && !IsWorkReminderTurn(turn)
}

// ReviewsWork reports the per-Bot default: every dispatched task queues one
// review turn unless the person turned the setting off.
func (b Bot) ReviewsWork() bool { return b.WorkReview != "off" }

// WorkReportText presents the decision and any attached report files in the
// persisted Bot report itself.
func WorkReportText(link WorkLink, summary string) string {
	var parts []string
	if len(link.ReportFiles) > 0 {
		names := make([]string, 0, len(link.ReportFiles))
		for _, f := range link.ReportFiles {
			names = append(names, f.Name)
		}
		parts = append(parts, "Attached report files / 附加報告檔案: "+strings.Join(names, ", ")+
			" (read with work_status(task_id=\""+link.TaskID+"\", report_file=\"<name>\"))")
	}
	if link.Close.Decision != "" {
		note := ""
		switch {
		case link.Close.Unstated:
			note = "Close decision: not stated (kept until dispatcher decides). The agent did not state a decision. / 關閉決策：未說明（暫時保留，待派工者決定是否關閉）。"
		case link.Close.Decision == "keep":
			note = "Close decision: keep / 關閉決策：保留\n" + link.Close.Reason
			if link.Close.Until == "landing" {
				note += "\nRecheck on landing. / 落地時重新檢查。"
			}
		default:
			note = "Close decision: ready / 關閉決策：可關閉"
		}
		if link.CloseBlocker != "" {
			note += "\nAutomatic close blocked / 無法自動關閉: " + link.CloseBlocker
		}
		parts = append(parts, note)
	}
	if len(parts) == 0 {
		return summary
	}
	note := strings.Join(parts, "\n")
	// Preserve the full decision and attached file list even when the worker
	// filled the Bot message budget.
	if n := MaxMessageBytes - len(note) - len("\n\n"); len(summary) > n {
		summary = strings.ToValidUTF8(summary[:n], "")
	}
	return summary + "\n\n" + note
}

// DiscoveryHandoffWork identifies a source-owned notice; a person's text or
// idempotency key cannot opt a user turn into this authority.
func DiscoveryHandoffWork(turn Turn) string {
	if turn.Origin != HostNoticeOrigin {
		return ""
	}
	id, ok := strings.CutPrefix(turn.IdempotencyKey, work.DiscoveryHandoffPrefix)
	if !ok {
		return ""
	}
	return id
}
