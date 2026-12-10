package capacity

// One decision-card trace event the local console posts to the daemon log
// (internal/daemon/projectassistants/decision_trace.go).
func decisionTraceBounds() []Entry {
	return []Entry{
		{Name: "bots.decision_log_token_bytes", Class: Buffer, Unit: Bytes, Limit: 128, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/daemon/projectassistants.maxSafeLogTokenBytes"}},
		{Name: "bots.decision_trace_bytes", Class: Buffer, Unit: Bytes, Limit: 2 << 10, AtLimit: Refuse, Told: []Channel{Sender, Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/daemon/projectassistants.maxDecisionTraceBodyBytes"}},
	}
}
