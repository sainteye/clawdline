package projectassistant

import (
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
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
func WorkReportText(link WorkLink, summary, language string) string {
	var parts []string
	if len(link.ReportFiles) > 0 {
		names := make([]string, 0, len(link.ReportFiles))
		for _, f := range link.ReportFiles {
			names = append(names, f.Name)
		}
		command := "work_status(task_id=" + strconv.Quote(link.TaskID) + `, report_file="<name>")`
		parts = append(parts, productcopy.Format(language, "bot.work.report_files", map[string]string{"files": strings.Join(names, ", "), "command": command}))
	}
	if link.Close.Decision != "" {
		note := ""
		switch {
		case link.Close.Unstated:
			note = productcopy.Format(language, "bot.work.close_unstated", nil)
		case link.Close.Decision == "keep":
			note = productcopy.Format(language, "bot.work.close_keep", nil) + "\n" + link.Close.Reason
			if link.Close.Until == "landing" {
				note += "\n" + productcopy.Format(language, "bot.work.close_landing", nil)
			}
		default:
			note = productcopy.Format(language, "bot.work.close_ready", nil)
		}
		if link.CloseBlocker != "" {
			note += "\n" + productcopy.Format(language, "bot.work.close_blocker", map[string]string{"code": link.CloseBlocker})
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
