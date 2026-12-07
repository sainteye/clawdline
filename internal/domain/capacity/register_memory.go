package capacity

// memoryBounds is every registered row named memory.*.
func memoryBounds() []Entry {
	return []Entry{
		{
			// The active set and the durable overflow share the live listing.
			// Refuse only once both have reached their safety bounds. Nothing
			// is removed without the person, so they hear about it at 85%
			// (NoticeEntryLimit), with the count of entries the Project's
			// maintenance already suggests reviewing.
			Name: MemoryEntries, Class: Evidence, Unit: Rows,
			Limit: 1152, WarnAt: 0.85, NoticeOnWarn: true, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender, Health, Notice},
			EvictedBy: Person,
			Sources: []string{"internal/adapters/memory.LiveEntryLimit", "internal/adapters/memory.EntryCountLimit", "internal/adapters/memory.PendingEntryLimit",
				"internal/adapters/memory.NoticeEntryLimit"},
		},
		{
			// At the archive bound, candidates stay in the live set. Explicit
			// restore and forget can make room without losing any other entry.
			Name: MemoryArchiveEntries, Class: Evidence, Unit: Rows,
			Limit: 512, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Health},
			EvictedBy: Person,
			Sources:   []string{"internal/adapters/memory.ArchiveEntryLimit"},
		},
		// Model dreaming (docs/project-memory.md): the run log and the
		// suggestions it keeps, and the file that holds them.
		{Name: "memory.dream_runs", Class: Journal, Unit: Rows, Limit: 30, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/memory.MindRunLimit"}},
		{Name: "memory.dream_suggestions", Class: Evidence, Unit: Rows, Limit: 64, AtLimit: Refuse, Told: []Channel{Diagnostics, Health}, EvictedBy: Person, Sources: []string{"internal/adapters/memory.MindReviewLimit"}},
		{Name: "memory.dream_state_bytes", Class: Buffer, Unit: Bytes, Limit: 1 << 20, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/memory.mindFileReadLimit"}},
		{
			// One entry's body. An add or update past it is refused before
			// anything is written; the request body and the file read are
			// the same bound with room for the other fields.
			Name: MemoryEntryBytes, Class: Buffer, Unit: Bytes,
			Limit: 64 << 10, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender},
			EvictedBy: Daemon,
			Sources: []string{"internal/adapters/memory.EntryBodyLimit", "internal/adapters/memory.entryFileReadLimit", "internal/adapters/memory.RequestBodyLimit",
				"internal/daemon/projectsops.memoryRequestBodyLimit"},
		},
		{
			// One entry's one-line description: what the index a launched
			// session is given repeats for every entry.
			Name: MemoryDescriptionBytes, Class: Buffer, Unit: Bytes,
			Limit: 512, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender},
			EvictedBy: Daemon,
			Sources:   []string{"internal/adapters/memory.DescriptionByteLimit"},
		},
		{
			// One entry's name, which is also its file name.
			Name: MemoryNameBytes, Class: Buffer, Unit: Bytes,
			Limit: 64, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender},
			EvictedBy: Daemon,
			Sources:   []string{"internal/adapters/memory.nameByteLimit"},
		},
		{
			// One entry's optional enforced_by or needs_judgment line: the
			// name of the check that enforces it, or why it needs judgment.
			Name: MemoryClassificationBytes, Class: Buffer, Unit: Bytes,
			Limit: 256, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender},
			EvictedBy: Daemon,
			Sources:   []string{"internal/adapters/memory.ClassificationByteLimit"},
		},
		{
			// <state dir>/memory/<repo key>/GROUPS.json: the groups an
			// entry may be filed under. The index a launch carries names
			// every group, so the bound is what fits in it with room for
			// resident entries; one more is refused with 409 memory_full.
			Name: MemoryGroups, Class: Evidence, Unit: Rows,
			Limit: 16, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender, Health},
			EvictedBy: Person,
			Sources:   []string{"internal/adapters/memory.GroupCountLimit"},
		},
		{
			// One group's "read this when" line, which the index repeats.
			// The groups file read and a group request body are bounded
			// with room for every group at this length.
			Name: MemoryGroupDescriptionBytes, Class: Buffer, Unit: Bytes,
			Limit: 256, AtLimit: Refuse,
			Told:      []Channel{Diagnostics, Sender},
			EvictedBy: Daemon,
			Sources: []string{"internal/adapters/memory.GroupDescriptionByteLimit", "internal/adapters/memory.groupsFileReadLimit",
				"internal/daemon/projectsops.memoryGroupRequestBodyLimit"},
		},
	}
}
