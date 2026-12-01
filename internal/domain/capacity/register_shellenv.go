package capacity

const (
	BotShellCacheRows         = "diagnostics.bot_shell_cache_rows"
	BotShellCacheSeconds      = "diagnostics.bot_shell_cache_seconds"
	BotShellFishConfigEntries = "diagnostics.bot_shell_fish_config_entries"
	BotShellProbeBytes        = "diagnostics.bot_shell_probe_bytes"
	BotShellProbeMilliseconds = "diagnostics.bot_shell_probe_milliseconds"
)

func shellEnvBounds() []Entry {
	return []Entry{
		{Name: BotShellCacheRows, Class: Cache, Unit: Rows, Limit: 1, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/shellenv.CacheRowsLimit"}},
		{Name: BotShellCacheSeconds, Class: Cache, Unit: Seconds, Limit: 300, AtLimit: Expire, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/shellenv.CacheSecondsLimit"}},
		{Name: BotShellFishConfigEntries, Class: Buffer, Unit: Rows, Limit: 128, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/shellenv.FishConfigEntriesLimit"}},
		{Name: BotShellProbeBytes, Class: Buffer, Unit: Bytes, Limit: 65536, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/shellenv.ProbeBytesLimit"}},
		{Name: BotShellProbeMilliseconds, Class: Cache, Unit: Milliseconds, Limit: 2000, AtLimit: Expire, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/adapters/shellenv.ProbeMillisecondsLimit"}},
	}
}
