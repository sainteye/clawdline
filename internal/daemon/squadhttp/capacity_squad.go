package squadhttp

import (
	"context"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/persona"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// squadCapacityMeasures measures every row of the register's "squad" area
// (capacity.AreaOf), one reading per row.
func (s *Service) squadCapacityMeasures() map[string]func() capacity.Reading {
	// The three squad rows are one query's three counts.
	squadUsage := sync.OnceValues(func() (squadstore.SquadCounts, error) {
		return squadstore.New(s.core().Store.DB()).SquadUsage(context.Background())
	})
	workflowUsage := sync.OnceValues(func() (workstore.WorkflowCounts, error) {
		return s.core().Store.Work.Workflow.WorkflowUsage(context.Background())
	})
	return map[string]func() capacity.Reading{
		capacity.WorkflowSnapshotBytes: func() capacity.Reading {
			if s.core().Store == nil {
				return capacity.Reading{Known: true, Note: "no store attached"}
			}
			usage, err := workflowUsage()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: usage.LargestSnapshotBytes, Note: "largest immutable workflow launch snapshot"}
		},
		capacity.PersonasCatalog: func() capacity.Reading {
			return capacity.Reading{Known: true, Used: int64(len(persona.All())), Note: "compiled in; refused at load"}
		},
		capacity.PersonasTextBytes: func() capacity.Reading {
			largest := 0
			for _, p := range persona.All() {
				largest = max(largest, len(p.Text()))
			}
			return capacity.Reading{Known: true, Used: int64(largest), Note: "the largest persona's injected text"}
		},
		capacity.SquadSnapshotBytes: func() capacity.Reading {
			if s.core().Store == nil {
				return capacity.Reading{Known: true, Note: "no store attached"}
			}
			used, err := squadstore.NewLaunch(s.core().Store.DB()).SquadLargestSnapshotBytes(context.Background())
			if err != nil {
				return capacity.Reading{Err: err.Error()}
			}
			return capacity.Reading{Known: true, Used: used, Note: "largest immutable squad launch document"}
		},
		capacity.SquadBuiltinRoleSkills: func() capacity.Reading {
			largest := 0
			for _, d := range squad.Builtins().Definitions {
				largest = max(largest, len(d.Skills))
			}
			return capacity.Reading{Known: true, Used: int64(largest), Note: "compiled in; the role with the most default skills"}
		},
		capacity.SquadConsoleActiveSkillBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-persona Console guard; no retained measurement"}
		},
		capacity.SquadRecoveryRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "bounded recovery page; later pending intents continue on following pages"}
		},
		capacity.SquadEventIDBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-event idempotency key; refused above the limit"}
		},
		capacity.SquadEventBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request skill event JSON body"}
		},
		capacity.SquadEventPageRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "cursor page; additional events remain in the store"}
		},
		capacity.SquadEventConversations: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read conversation filter; refused above the limit"}
		},
		capacity.SquadEventConversationsBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read conversation filter text; refused above the limit"}
		},
		capacity.SquadSnapshotConversations: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read snapshot batch; refused above the limit"}
		},
		capacity.SquadSnapshotConvBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read snapshot batch text; refused above the limit"}
		},
		capacity.PersonaSuggestionContextBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-turn Board role-classification input; released with the turn"}
		},
		capacity.SquadEntities: func() capacity.Reading {
			counts, err := squadUsage()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: counts.Entities}
		},
		capacity.SquadSettingsRows: func() capacity.Reading {
			counts, err := squadUsage()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: counts.Settings}
		},
		capacity.SquadReceipts: func() capacity.Reading {
			counts, err := squadUsage()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: counts.Receipts}
		},
		capacity.SquadBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-body guard; no retained buffer"}
		},
		capacity.SkillSourceSummaryRunes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-discovered-skill name and description; clipped in each list"}
		},
		capacity.SquadLaunchSkillWhenRunes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-skill line quoted into each launch prompt; clipped at publish"}
		},
		capacity.SquadRequestBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request guard; no retained buffer"}
		},
		capacity.SquadPlaceLookup: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read place catalog bound"}
		},
	}
}
