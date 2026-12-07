package orchestratorhttp

import (
	"context"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// BrokerCapacityMeasures measures every row of the register's "broker" area
// (capacity.AreaOf), one reading per row.
func (s *Service) BrokerCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		"orchestrator.delivery_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-delivery evidence admission guard"}
		},
		"orchestrator.bot_decision_push_runes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-notification cut; the chat card keeps the whole question"}
		},
		"orchestrator.bot_viewing_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-report age ceiling; reports live in memory only"}
		},
		"orchestrator.bot_viewing_hold_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-push hold ceiling, read from the outbox row's created time"}
		},
		"orchestrator.bot_viewing_chats": func() capacity.Reading {
			b := s.broker()
			if b == nil {
				return capacity.Unmeasured("no broker")
			}
			return capacity.Reading{Known: true, Used: int64(b.Bots.ViewingCount())}
		},
		"orchestrator.result_carries": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-result admission guard"}
		},
		"orchestrator.delivery_commits": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-delivery evidence admission guard"}
		},
		capacity.OrchestratorDeferredEffectRetrySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "retry delay for explicitly deferred idempotent broker effects"}
		},
		capacity.DispatchAlsoWorkIDs: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-dispatch guard"} },
		capacity.DispatchBriefEnterPresses: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-task press count, kept on the task record; no retained buffer"}
		},
		capacity.DispatchBriefHeldGraceSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-task grace after the last press; the press time persists on the task record, the held reading is in memory; no retained buffer"}
		},
		capacity.HandoffWorktrees:  func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-handoff guard"} },
		capacity.HandoffPatchBytes: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-handoff guard"} },
		capacity.HandoffPackBytes:  func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-handoff guard"} },
		capacity.HandoffPackageRetentionSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-package age; an hourly sweep removes ended handoffs' packages and logs what it kept"}
		},
		capacity.HandoffPackageSweepRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-sweep batch; the rest wait for the next sweep"}
		},
		capacity.OpeningStuckSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-row age ceiling; the row's updated time persists; no retained buffer"}
		},
		// W5's three rows, read from the store the broker writes them to.
		capacity.LeasesQueue: func() capacity.Reading {
			st := s.snapshot().Store
			if st == nil {
				return capacity.Unmeasured("no store")
			}
			leases, err := st.Tasks.Coord.Leases(context.Background())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			r := capacity.Reading{Known: true}
			for _, l := range leases {
				if n := int64(len(l.Waiters)); n > r.Used {
					r.Used, r.Note = n, "longest line: "+l.Resource
				}
			}
			return r
		},
		capacity.CoordinatorAliases: func() capacity.Reading {
			st := s.snapshot().Store
			if st == nil {
				return capacity.Unmeasured("no store")
			}
			rec, _, err := st.Tasks.Coord.Coordinator(context.Background())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			r := capacity.Reading{Known: true}
			if rec != nil {
				r.Used = int64(len(rec.Aliases))
			}
			return r
		},
		capacity.CoordinatorBindAttempts: func() capacity.Reading {
			// Bind retries live only inside a separate, short-lived CLI process.
			// The daemon retains no attempts; each CLI prints the refusal itself.
			return capacity.Reading{Known: true, Note: "CLI-local attempts; none retained by the daemon"}
		},
		capacity.WaitsOpen: func() capacity.Reading {
			st := s.snapshot().Store
			if st == nil {
				return capacity.Unmeasured("no store")
			}
			n, err := st.Tasks.Coord.OpenWaitCount(context.Background())
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: int64(n)}
		},
	}
}
