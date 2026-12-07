package sessions

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// SessionCapacityMeasures measures every row of the register's "session" area
// (capacity.AreaOf), one reading per row.
func (s *Service) SessionCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		"session.message_board_boards":          func() capacity.Reading { return s.sessionBoardOccupancy("boards") },
		"session.message_board_members":         func() capacity.Reading { return s.sessionBoardOccupancy("members") },
		"session.message_board_posts":           func() capacity.Reading { return s.sessionBoardOccupancy("posts") },
		"session.message_board_page":            sessionBoardPolicy,
		"session.message_board_name_bytes":      sessionBoardPolicy,
		"session.message_board_text_bytes":      sessionBoardPolicy,
		"session.message_board_key_bytes":       sessionBoardPolicy,
		"session.message_board_archive_seconds": sessionBoardPolicy,

		"session.transcript_delta_rows": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-baseline comparison ceiling; larger provider expansions return a full page"}
		},
		"session.inline_tool_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-entry projection; full stored body remains available"}
		},
		"session.tool_preview_runes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-entry preview; full stored body remains available"}
		},
		"session.patch_detail_lines": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-patch initial detail; full stored body remains available"}
		},
		"session.tool_preview_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read byte guard; no retained buffer"}
		},
		"schedule.history_page_rows": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-console reveal batch; older returned runs remain available"}
		},
		capacity.SessionCodexPastPage: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-provider-page guard; no retained buffer"}
		},
		capacity.SecretHandoffBytes: func() capacity.Reading {
			if s.runtime.Core.SecretUsage == nil {
				return capacity.Reading{Known: true, Note: "no handoff service attached"}
			}
			_, largest := s.runtime.Core.SecretUsage()
			return capacity.Reading{Known: true, Used: largest, Note: "largest pending value; content and identifiers omitted"}
		},
		capacity.SecretHandoffPending: func() capacity.Reading {
			if s.runtime.Core.SecretUsage == nil {
				return capacity.Reading{Known: true, Note: "no handoff service attached"}
			}
			pending, _ := s.runtime.Core.SecretUsage()
			return capacity.Reading{Known: true, Used: pending}
		},
		capacity.SecretHandoffSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-value expiry; no retained wait"}
		},
		capacity.SecretHandoffDeliverySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-loopback delivery deadline; no retained wait"}
		},
		capacity.ScheduleRunTranscriptsProbed: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-lookup guard; no retained buffer"}
		},
		capacity.ScheduleRunTranscriptHead: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-file read guard; no retained buffer"}
		},
		capacity.SessionCloseScheduled: s.runtime.Core.ScheduledClosesReading,
		capacity.SessionRootReminderStuckSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "known inactivity while a Bot Root is working"}
		},
		capacity.SessionRootReminderTailBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "maximum quoted transcript bytes per reminder"}
		},
		capacity.SessionWorkerEarlyIdleSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "early silence threshold after worker startup with no progress"}
		},
		capacity.SessionReportFilesPerReport: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-report attached file count guard; no retained buffer"}
		},
		capacity.SessionReportFileBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-file UTF-8 report attachment byte guard"}
		},
		capacity.SessionReportFilesTotalBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-report combined attachment byte guard"}
		},
		capacity.SessionReportFileNameBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-file report attachment filename length guard"}
		},
		capacity.SessionDeliveryRequestBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request HTTP body ceiling on session delivery reports"}
		},
		capacity.SessionWorkAutoCloseIdleSeconds:      func() capacity.Reading { return capacity.Reading{Known: true, Note: "fallback idle interval"} },
		capacity.SessionWorkAutoCloseSweepSeconds:     func() capacity.Reading { return capacity.Reading{Known: true, Note: "fixed fallback cadence"} },
		capacity.SessionWorkAutoCloseAttempts:         func() capacity.Reading { return capacity.Reading{Known: true, Note: "sequential attempts per pass"} },
		capacity.SessionWorkAutoCloseViewers:          s.runtime.Core.WorkViewerReading,
		capacity.SessionWorkAutoCloseViewLeaseSeconds: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-terminal console view clock"} },
		capacity.SessionCloseScheduledPerTerminal: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-terminal guard: a repeat is the same request"}
		},
		capacity.SessionCloseScheduledSeconds: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-request clock"} },
		// The two snippet rows (snippets.go): one COUNT each, over at most a
		// hundred rows.
		capacity.SnippetsTotal: func() capacity.Reading { return s.SnippetsReading(false) },
		capacity.SnippetsScope: func() capacity.Reading { return s.SnippetsReading(true) },
		capacity.SessionExecutions: func() capacity.Reading {
			used, err := sessionstore.New(s.runtime.Store.DB()).ExecutionCount(context.Background(), s.runtime.Core.ExecutionMachine())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: used, Note: "current Cloud machine's durable terminal executions"}
		},
		capacity.SessionNoMovement: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-row record-movement threshold; no retained wait"}
		},
		capacity.SessionDirectTodos: func() capacity.Reading {
			counts, err := s.runtime.Store.Work.Items.WorkV2CapacityCounts(context.Background())
			return daemonports.CountedCapacityReading(counts["direct_todos"], err, "")
		},
		capacity.HumanInterventionsOpen: func() capacity.Reading {
			return s.runtime.Core.HumanInterventionCapacityReading(true)
		},
		capacity.HumanInterventionsTotal: func() capacity.Reading {
			return s.runtime.Core.HumanInterventionCapacityReading(false)
		},
		capacity.HumanInterventionsRecent: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read recent-history window"}
		},
		capacity.HumanInterventionTitle: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write field guard"}
		},
		capacity.HumanInterventionText: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write field guard"}
		},
		capacity.HumanInterventionDetail: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write field guard"}
		},
		capacity.HumanInterventionDocument: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write field guard"}
		},
		capacity.HumanInterventionDraft: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write field guard"}
		},
		capacity.SessionDirectTodoBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard; no retained buffer"}
		},
		capacity.SessionTodoBatchRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.ReportOpenTodoRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-answer window over the open to-dos; no retained buffer"}
		},
		capacity.ReportOpenTodoCharacters: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-row preview in one answer; no retained buffer"}
		},
	}
}

func sessionBoardPolicy() capacity.Reading {
	return capacity.Reading{Known: true, Note: "Session message board request and retention policy"}
}

func (s *Service) sessionBoardOccupancy(kind string) capacity.Reading {
	if s.runtime.Store == nil {
		return capacity.Reading{Note: "Session message board store unavailable"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	n, err := sessionstore.NewBoard(s.runtime.Store.DB()).SessionBoardOccupancy(ctx, kind)
	return daemonports.CountedCapacityReading(n, err, "machine total for boards, highest occupancy of one board for members and posts")
}
