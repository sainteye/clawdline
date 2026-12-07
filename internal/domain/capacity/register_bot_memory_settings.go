package capacity

import pa "github.com/sainteye/clawdline/internal/domain/projectassistant"

func memorySettingsBounds() []Entry {
	return []Entry{
		{Name: "bots.cloud_receipts", Class: Evidence, Unit: Rows, Limit: pa.MaxNetworkCloudReceipts, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxNetworkCloudReceipts"}},
		{Name: "bots.cloud_pending", Class: Buffer, Unit: Rows, Limit: pa.MaxNetworkCloudPending, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxNetworkCloudPending"}},
		{Name: "bots.cloud_frames", Class: Buffer, Unit: Rows, Limit: pa.MaxNetworkCloudFrames, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxNetworkCloudFrames", "internal/adapters/botnetwork.NewCloudRail:chan(pa.MaxNetworkCloudFrames)"}},
		{Name: "bots.cloud_endpoints", Class: Buffer, Unit: Rows, Limit: pa.MaxNetworkCloudEndpoints, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxNetworkCloudEndpoints"}},
		{Name: "bots.cloud_lease_seconds", Class: Cache, Unit: Seconds, Limit: pa.MaxNetworkCloudLeaseSeconds, AtLimit: Expire, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxNetworkCloudLeaseSeconds"}},
		{Name: "bots.cloud_refresh_seconds", Class: Cache, Unit: Seconds, Limit: pa.MaxNetworkCloudRefreshSeconds, AtLimit: Expire, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxNetworkCloudRefreshSeconds"}},
		{Name: "bots.network_grants", Class: Evidence, Unit: Rows, Limit: pa.MaxNetworkGrants, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxNetworkGrants"}},
		{Name: "bots.assistant_grants", Class: Evidence, Unit: Rows, Limit: pa.MaxNetworkAssistantGrants, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxNetworkAssistantGrants"}},
		{Name: "bots.assistant_frames", Class: Buffer, Unit: Rows, Limit: pa.MaxNetworkCloudFrames, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/daemon/projectassistants.(*localAssistantSource).attach:chan(pa.MaxNetworkCloudFrames)"}},
		{Name: "bots.assistant_receipts", Class: Evidence, Unit: Rows, Limit: pa.MaxNetworkAssistantReceipts, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxNetworkAssistantReceipts"}},
		{Name: "bots.network_receipts", Class: Evidence, Unit: Rows, Limit: pa.MaxNetworkReceipts, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxNetworkReceipts"}},
		{Name: "bots.connector_credentials", Class: Buffer, Unit: Rows, Limit: pa.MaxConfigurationChoices, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxConfigurationChoices"}},
		{Name: "bots.connector_secret_targets", Class: Buffer, Unit: Rows, Limit: pa.MaxLoginSecretTargets, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxLoginSecretTargets"}},
		{Name: "bots.connector_credential_holds", Class: Buffer, Unit: Rows, Limit: pa.MaxLoginSecretTargets, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxLoginSecretTargets"}},
		{Name: "bots.login_secret_targets", Class: Buffer, Unit: Rows, Limit: pa.MaxLoginSecretTargets, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxLoginSecretTargets"}},
		{Name: "bots.extensions", Class: Buffer, Unit: Rows, Limit: pa.MaxBotExtensions, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxBotExtensions"}},
		{Name: "bots.login_probe_attempts", Class: Buffer, Unit: Rows, Limit: pa.MaxLoginProbeAttempts, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxLoginProbeAttempts"}},
		{Name: "bots.login_probe_backoff_milliseconds", Class: Buffer, Unit: Milliseconds, Limit: pa.MaxLoginProbeBackoffMilliseconds, AtLimit: Refuse, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxLoginProbeBackoffMilliseconds"}},
		{Name: "bots.login_status_milliseconds", Class: Buffer, Unit: Milliseconds, Limit: pa.MaxLoginStatusMilliseconds, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxLoginStatusMilliseconds"}},
		{Name: "bots.login_profiles", Class: Buffer, Unit: Rows, Limit: pa.MaxLoginProfiles, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxLoginProfiles"}},
		{Name: "bots.config_probes", Class: Buffer, Unit: Rows, Limit: pa.MaxConfigurationProbes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxConfigurationProbes", "internal/adapters/projectassistanthost.New:chan(pa.MaxConfigurationProbes)"}},
		{Name: "bots.config_cache_seconds", Class: Cache, Unit: Seconds, Limit: pa.MaxConfigurationCacheSeconds, AtLimit: Expire, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxConfigurationCacheSeconds"}},
		{Name: "bots.config_cache_entries", Class: Cache, Unit: Rows, Limit: pa.MaxConfigurationCacheEntries, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxConfigurationCacheEntries"}},
		{Name: "bots.config_options", Class: Buffer, Unit: Rows, Limit: pa.MaxConfigurationOptions, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxConfigurationOptions"}},
		{Name: "bots.config_choices", Class: Buffer, Unit: Rows, Limit: pa.MaxConfigurationChoices, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxConfigurationChoices"}},
		{Name: "bots.config_value_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxConfigurationValueBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxConfigurationValueBytes"}},
		{Name: "bots.memory_preview", Class: Buffer, Unit: Characters, Limit: pa.MaxMemoryPreviewRunes, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxMemoryPreviewRunes"}},
		// Dreaming (docs/project-assistants-dreaming.md): what one daily run
		// reads and changes, and how many runs the Dreams view keeps for undo.
		{Name: "bots.dream_messages", Class: Buffer, Unit: Rows, Limit: pa.MaxDreamMessages, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxDreamMessages"}},
		{Name: "bots.dream_message_characters", Class: Buffer, Unit: Characters, Limit: pa.MaxDreamMessageRunes, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxDreamMessageRunes"}},
		{Name: "bots.dream_reply_characters", Class: Buffer, Unit: Characters, Limit: pa.MaxDreamReplyRunes, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxDreamReplyRunes"}},
		{Name: "bots.dream_changes", Class: Buffer, Unit: Rows, Limit: pa.MaxDreamChanges, AtLimit: Coalesce, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxDreamChanges"}},
		{Name: "bots.dream_runs", Class: Journal, Unit: Rows, Limit: pa.MaxDreamRuns, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxDreamRuns"}},
	}
}

func sharedSettingsBounds() []Entry {
	return []Entry{
		{Name: "bots.shared_memory_entries", Class: Evidence, Unit: Rows, Limit: pa.MaxSharedMemoryEntries, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxSharedMemoryEntries"}},
		{Name: "bots.shared_memory_entry_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxSharedMemoryEntryBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxSharedMemoryEntryBytes"}},
		{Name: "bots.shared_memory_total_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxSharedMemoryTotalBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxSharedMemoryTotalBytes"}},
		{Name: "bots.dispatch_kind_rules", Class: Evidence, Unit: Rows, Limit: pa.MaxDispatchRules, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender, Health}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxDispatchRules"}},
		{Name: "bots.dispatch_rule_agents", Class: Buffer, Unit: Rows, Limit: pa.MaxDispatchRuleAgents, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxDispatchRuleAgents"}},
		{Name: "bots.shared_scope_projects", Class: Buffer, Unit: Rows, Limit: pa.MaxProjectsPerScope, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxProjectsPerScope"}},
		{Name: "bots.dispatch_kind_bytes", Class: Buffer, Unit: Bytes, Limit: 64, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.maxDispatchKindBytes"}},
		{Name: "bots.dispatch_hint_bytes", Class: Buffer, Unit: Bytes, Limit: 300, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.maxDispatchHintBytes"}},
		{Name: "bots.dispatch_model_bytes", Class: Buffer, Unit: Bytes, Limit: 64, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.maxDispatchModel"}},
		{Name: "bots.shared_memory_opt_outs", Class: Buffer, Unit: Rows, Limit: pa.MaxSharedMemoryOptOuts, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxSharedMemoryOptOuts"}},
		{Name: "bots.shared_settings_body_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxSharedSettingsBodyBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxSharedSettingsBodyBytes"}},
	}
}

// charterBounds are the team charter's rows (docs/bots.md, "Team charter").
// Versions are history the daemon trims oldest-first; the current version is
// never removed. Pending proposals wait for the person to apply or dismiss.
func charterBounds() []Entry {
	return []Entry{
		{Name: "bots.charter_text_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterTextBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterTextBytes"}},
		{Name: "bots.charter_versions", Class: Journal, Unit: Rows, Limit: pa.MaxCharterVersions, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxCharterVersions"}},
		{Name: "bots.charter_proposals", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterProposals, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterProposals"}},
		{Name: "bots.charter_reason_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterReasonBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterReasonBytes"}},
		{Name: "bots.charter_request_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterRequestBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterRequestBytes"}},
		{Name: "bots.charter_body_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterBodyBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxCharterBodyBytes"}},
		{Name: "bots.charter_projects", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterProjects, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterProjects"}},
		// Conflict reports wait for the person; handled ones are kept to show
		// what became of them and trimmed oldest-first.
		{Name: "bots.charter_conflicts", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterConflicts, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterConflicts"}},
		{Name: "bots.charter_conflicts_resolved", Class: Journal, Unit: Rows, Limit: pa.MaxCharterConflictsResolved, AtLimit: EvictOldest, Told: []Channel{Diagnostics}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxCharterConflictsResolved"}},
		{Name: "bots.charter_conflict_sentence_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterConflictSentenceBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterConflictSentenceBytes"}},
		// Playbooks are part of the charter document: the person writes them,
		// so every bound refuses and nothing is evicted.
		{Name: "bots.charter_playbooks", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterPlaybooks, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterPlaybooks"}},
		{Name: "bots.charter_playbook_text_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterPlaybookTextBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterPlaybookTextBytes"}},
		{Name: "bots.charter_playbook_title_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterPlaybookTitleBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterPlaybookTitleBytes"}},
		{Name: "bots.charter_playbook_bots", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterPlaybookBots, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterPlaybookBots"}},
		{Name: "bots.charter_playbook_id_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterPlaybookIDBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Daemon, Sources: []string{"internal/domain/projectassistant.MaxCharterPlaybookIDBytes"}},
		{Name: "bots.charter_document_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterDocumentBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterDocumentBytes"}},
		// The workflow is part of the charter document. The lead proposes it
		// or a Session writes it on the person's words; every bound refuses
		// and the refusal names the state or transition to fix.
		{Name: "bots.charter_workflow_states", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterWorkflowStates, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterWorkflowStates"}},
		{Name: "bots.charter_workflow_transitions", Class: Buffer, Unit: Rows, Limit: pa.MaxCharterWorkflowTransitions, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterWorkflowTransitions"}},
		{Name: "bots.charter_workflow_title_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterWorkflowTitleBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterWorkflowTitleBytes"}},
		{Name: "bots.charter_workflow_note_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterWorkflowNoteBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterWorkflowNoteBytes"}},
		{Name: "bots.charter_workflow_id_bytes", Class: Buffer, Unit: Bytes, Limit: pa.MaxCharterWorkflowIDBytes, AtLimit: Refuse, Told: []Channel{Diagnostics, Sender}, EvictedBy: Person, Sources: []string{"internal/domain/projectassistant.MaxCharterWorkflowIDBytes"}},
	}
}
