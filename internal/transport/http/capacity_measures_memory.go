package http

import (
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// memoryCapacityMeasures measures every row of the register's "memory" area
// (capacity.AreaOf), one reading per row.
func (s *Server) memoryCapacityMeasures() map[string]func() capacity.Reading {
	return map[string]func() capacity.Reading{
		// A Project's shared memory (docs/project-memory.md): the fullest
		// Project's entries and groups, and five per-write guards.
		capacity.MemoryEntries: func() capacity.Reading {
			n, suggestions, err := s.memoryStore().FullestProject()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			r := capacity.Reading{Known: true, Used: int64(n), Note: "active and pending entries in the fullest Project"}
			if suggestions >= 0 {
				r.Reclaimable, r.HasReclaimable = int64(suggestions), true
			}
			return r
		},
		capacity.MemoryArchiveEntries: func() capacity.Reading {
			n, err := s.memoryStore().MostEntries(true)
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: int64(n), Note: "archived entries in the fullest Project"}
		},
		capacity.MemoryEntryBytes:       func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-write guard"} },
		capacity.MemoryDescriptionBytes: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-write guard"} },
		capacity.MemoryNameBytes:        func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-write guard"} },
		capacity.MemoryClassificationBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-write guard"}
		},
		capacity.MemoryGroups: func() capacity.Reading {
			n, err := s.memoryStore().MostGroups()
			if err != nil {
				return capacity.Unmeasured(err.Error())
			}
			return capacity.Reading{Known: true, Used: int64(n), Note: "groups in the Project with the most"}
		},
		capacity.MemoryGroupDescriptionBytes: func() capacity.Reading { return capacity.Reading{Known: true, Note: "per-write guard"} },
		// Model dreaming: the fullest Project's run log, waiting suggestions
		// and state file.
		"memory.dream_runs": s.mindReading(func(runs, _, _ int) (int, string) { return runs, "dream runs kept by the Project with the most" }),
		"memory.dream_suggestions": s.mindReading(func(_, waiting, _ int) (int, string) {
			return waiting, "dream suggestions waiting in the Project with the most"
		}),
		"memory.dream_state_bytes": s.mindReading(func(_, _, size int) (int, string) { return size, "largest dream state file" }),
	}
}

func (s *Server) mindReading(pick func(runs, suggestions, bytes int) (int, string)) func() capacity.Reading {
	return func() capacity.Reading {
		runs, suggestions, bytes, err := s.memoryStore().MindMost()
		if err != nil {
			return capacity.Unmeasured(err.Error())
		}
		n, note := pick(runs, suggestions, bytes)
		return capacity.Reading{Known: true, Used: int64(n), Note: note}
	}
}
