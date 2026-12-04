package http

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// sessionCapacityMeasures measures every row of the register's "session" area
// (capacity.AreaOf), one reading per row.
func (s *Server) sessionCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		"session.message_board_boards":          func() capacity.Reading { return s.sessionBoardOccupancy("boards") },
		"session.message_board_members":         func() capacity.Reading { return s.sessionBoardOccupancy("members") },
		"session.message_board_posts":           func() capacity.Reading { return s.sessionBoardOccupancy("posts") },
		"session.message_board_page":            sessionBoardPolicy,
		"session.message_board_name_bytes":      sessionBoardPolicy,
		"session.message_board_text_bytes":      sessionBoardPolicy,
		"session.message_board_key_bytes":       sessionBoardPolicy,
		"session.message_board_archive_seconds": sessionBoardPolicy,

		"session.prompt_suggestion_turns": func() capacity.Reading {
			turns, _ := s.promptSuggestions.usage()
			return capacity.Reading{Known: true, Used: int64(turns)}
		},
		"session.prompt_suggestion_runs": func() capacity.Reading {
			_, runs := s.promptSuggestions.usage()
			return capacity.Reading{Known: true, Used: int64(runs)}
		},
		"session.prompt_suggestion_context_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "maximum text from one completed turn"}
		},
		"session.prompt_suggestion_text_runes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "maximum length of one suggestion"}
		},
		"session.prompt_suggestion_age_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "maximum age of an eligible completed turn"}
		},
		"session.prompt_suggestion_run_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "deadline for one model invocation"}
		},
		"session.recap_rows": func() capacity.Reading {
			return capacity.Reading{Known: true, Used: int64(s.recaps.Rows())}
		},
		"session.recap_detail_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-recap cut of the copilot's fuller account"}
		},
		"session.recap_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-recap cut of the fork's answer"}
		},
		"session.recap_fork_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-fork deadline; a slower fork is tried again later"}
		},
		"session.recap_on_demand_forks": func() capacity.Reading {
			return capacity.Reading{Known: true, Used: int64(s.recaps.Running())}
		},
		"session.recap_wait_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request wait; the fork goes on and is kept"}
		},
		"session.rotation_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-conversation reminder threshold; provider files are never changed"}
		},
		"session.rotation_idle_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-delivery inactivity reminder; no retained timer or automatic handoff"}
		},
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
			if s.secretHandoffs == nil {
				return capacity.Reading{Known: true, Note: "no handoff service attached"}
			}
			_, largest := s.secretHandoffs.Usage()
			return capacity.Reading{Known: true, Used: largest, Note: "largest pending value; content and identifiers omitted"}
		},
		capacity.SecretHandoffPending: func() capacity.Reading {
			if s.secretHandoffs == nil {
				return capacity.Reading{Known: true, Note: "no handoff service attached"}
			}
			pending, _ := s.secretHandoffs.Usage()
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
		capacity.SessionWaitingFor:     waitTargetsReading,
		capacity.SessionCloseScheduled: s.scheduledClosesReading,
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
		capacity.OrchestratorDeferredEffectRetrySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "retry delay for explicitly deferred idempotent broker effects"}
		},
		capacity.SessionWorkAutoCloseIdleSeconds:      func() capacity.Reading { return capacity.Reading{Known: true, Note: "fallback idle interval"} },
		capacity.SessionWorkAutoCloseSweepSeconds:     func() capacity.Reading { return capacity.Reading{Known: true, Note: "fixed fallback cadence"} },
		capacity.SessionWorkAutoCloseAttempts:         func() capacity.Reading { return capacity.Reading{Known: true, Note: "sequential attempts per pass"} },
		capacity.SessionWorkAutoCloseViewers:          s.workClose.viewerReading,
		capacity.SessionWorkAutoCloseViewLeaseSeconds: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-terminal console view clock"} },
		capacity.SessionCloseScheduledPerTerminal: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-terminal guard: a repeat is the same request"}
		},
		capacity.SessionCloseScheduledSeconds: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-request clock"} },
		// The two snippet rows (snippets.go): one COUNT each, over at most a
		// hundred rows.
		capacity.SnippetsTotal: func() capacity.Reading { return s.snippetsReading(false) },
		capacity.SnippetsScope: func() capacity.Reading { return s.snippetsReading(true) },
		capacity.SessionTitleRequestBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.SessionTitleCharacters: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard; no retained buffer"}
		},
		capacity.SessionTitleRows: func() capacity.Reading {
			v, err := s.settingsFile().Read()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: int64(len(ownSessionTitles(v, time.Now())))}
		},
		capacity.SessionTitleAge: func() capacity.Reading {
			v, err := s.settingsFile().Read()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			now := time.Now()
			rows := ownSessionTitles(v, now)
			reading := capacity.Reading{Known: true}
			if len(rows) > 0 {
				reading.Used = max(0, int64(now.Sub(rows[0].UpdatedAt.Time()).Seconds()))
				reading.OldestAt = rows[0].UpdatedAt.Time()
			}
			return reading
		},
		capacity.SessionExecutions: func() capacity.Reading {
			used, err := s.store.ExecutionCount(context.Background(), s.executionMachine())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: used, Note: "current Cloud machine's durable terminal executions"}
		},
		capacity.SessionNoMovement: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-row record-movement threshold; no retained wait"}
		},
		capacity.SessionDirectTodos: func() capacity.Reading {
			return s.workV2CapacityReading("direct_todos")
		},
		capacity.HumanInterventionsOpen: func() capacity.Reading {
			return s.humanInterventionCapacityReading(true)
		},
		capacity.HumanInterventionsTotal: func() capacity.Reading {
			return s.humanInterventionCapacityReading(false)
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
		capacity.NamingContextBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-turn naming input; built and released with the turn"}
		},
		capacity.NamingTailEntries: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-turn transcript rows read for naming; released with the turn"}
		},
	}
}

func sessionBoardPolicy() capacity.Reading {
	return capacity.Reading{Known: true, Note: "Session message board request and retention policy"}
}

func (s *Server) sessionBoardOccupancy(kind string) capacity.Reading {
	if s.store == nil {
		return capacity.Reading{Note: "Session message board store unavailable"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	n, err := s.store.SessionBoardOccupancy(ctx, kind)
	return countedCapacityReading(n, err, "machine total for boards, highest occupancy of one board for members and posts")
}
