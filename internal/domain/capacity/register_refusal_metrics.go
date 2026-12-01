package capacity

// Owner-local permission denial and error-code history, never uploaded to an
// operator. Every row is diagnostic-only, bounded on disk and in memory.
func refusalMetricsBounds() []Entry {
	row := func(name string, unit Unit, n int64, action Action, sources ...string) Entry {
		class := Buffer
		if action == EvictOldest {
			class = Observation
		}
		for i := range sources {
			sources[i] = "internal/domain/refusalmetrics." + sources[i]
		}
		return Entry{
			Name:      "diagnostics.refusal_" + name,
			Class:     class,
			Unit:      unit,
			Limit:     n,
			AtLimit:   action,
			Routine:   action == EvictOldest,
			Told:      []Channel{Diagnostics},
			EvictedBy: Daemon,
			Sources:   sources,
		}
	}
	return []Entry{
		row("queue", Rows, 1024, Refuse, "MaxQueue", "New:chan(queue)"),
		row("field_bytes", Bytes, 128, Refuse, "MaxFieldBytes"),
		row("target_bytes", Bytes, 256, Refuse, "MaxTargetBytes"),
		row("hours", Rows, 721, EvictOldest, "MaxHours"),
		row("retention", Seconds, 721*60*60, EvictOldest, "MaxRetentionSeconds"),
		row("bucket_rows", Rows, 50000, EvictOldest, "MaxBucketRows"),
		row("recent_rows", Rows, 2000, EvictOldest, "MaxRecentRows"),
		row("query_rows", Rows, 200, Refuse, "MaxQueryRows", "topLimit"),
		row("readers", Rows, 2, Refuse, "MaxReaders", "New:chan(readers)"),
		row("query_bytes", Bytes, 2<<20, Refuse, "MaxQueryBytes"),
		row("query_seconds", Seconds, 2, Refuse, "MaxQuerySeconds"),
		row("store", Bytes, 32<<20, Refuse, "MaxStoreBytes"),
	}
}
