package sessionfeatures

import (
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func (s *Service) sessionCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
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
		capacity.SessionWaitingFor: s.waitTargetsReading,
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
		capacity.NamingContextBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-turn naming input; built and released with the turn"}
		},
		capacity.NamingTailEntries: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-turn transcript rows read for naming; released with the turn"}
		},
	}
}
