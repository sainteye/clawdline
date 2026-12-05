// Package capacityprobe holds stateless, adapter-free capacity register
// measurements separated from HTTP transport wiring.
package capacityprobe

import (
	"strings"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func noted(out map[string]func() capacity.Reading, note string, names ...string) {
	fn := func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
	for _, name := range names {
		out[name] = fn
	}
}

func unmeasured(out map[string]func() capacity.Reading, note string, names ...string) {
	fn := func() capacity.Reading { return capacity.Unmeasured(note) }
	for _, name := range names {
		out[name] = fn
	}
}

func errored(out map[string]func() capacity.Reading, msg string, names ...string) {
	fn := func() capacity.Reading { return capacity.Reading{Err: msg} }
	for _, name := range names {
		out[name] = fn
	}
}

// CallbackMeasures measures every row of the register's "callback" area.
func CallbackMeasures() map[string]func() capacity.Reading {
	out := make(map[string]func() capacity.Reading, 6)
	noted(out, "per-callback guard", capacity.CallbackArgs, capacity.CallbackCommandBytes)
	noted(out, "checked at each start", capacity.CallbacksPerRoot, capacity.CallbacksPerMachine)
	noted(out, "per-callback log, kept by the beat", capacity.CallbackOutputBytes)
	noted(out, "per-verdict read", capacity.CallbackTailBytes)
	return out
}

// UpdateMeasures measures every row of the register's "update" area.
func UpdateMeasures() map[string]func() capacity.Reading {
	out := make(map[string]func() capacity.Reading, 4)
	noted(out, "refresh period of the update check; one answer is held, replaced only by a good new one", capacity.UpdateRefreshSeconds)
	noted(out, "per-read timing ceiling for the cloud's BUILD.json; no retained buffer", capacity.UpdateFetchTimeoutSeconds)
	noted(out, "per-read guard on one BUILD.json body; no retained buffer", capacity.UpdateBuildBodyBytes)
	noted(out, "a per-read guard of the release updater; no retained buffer", capacity.UpdateApplyBodyBytes)
	return out
}

// ReleaseMeasures measures every row of the register's "release" area.
func ReleaseMeasures() map[string]func() capacity.Reading {
	out := make(map[string]func() capacity.Reading, 26)
	noted(out, "restart readiness check deadline; no retained queue", capacity.ReleaseBotRestartWaitSeconds)
	noted(out, "per-verification guard: one manifest and one signature read; no retained queue", capacity.ReleaseMetadataConcurrency)
	noted(out, "per-read guard on one release manifest; no retained buffer", capacity.ReleaseManifestBytes)
	noted(out, "per-read guard on one manifest signature list; no retained buffer", capacity.ReleaseSignatureBytes)
	noted(out, "a timing ceiling of the release updater; no retained buffer",
		capacity.ReleaseCheckIntervalSeconds,
		capacity.ReleaseCheckJitterSeconds,
		capacity.ReleaseFetchTimeoutSeconds,
		capacity.ReleaseDownloadTimeoutSeconds,
		capacity.ReleaseSmokeTimeoutSeconds,
		capacity.ReleaseHealthWaitSeconds,
		capacity.ReleasePendingDeadlineSeconds,
		capacity.ReleaseLockStaleSeconds,
		capacity.ReleaseAppSwapPollSeconds,
		capacity.ReleaseAppRelistSeconds,
		capacity.ReleaseAutoApplyRetrySeconds,
		capacity.ReleaseApplyFollowSeconds,
	)
	noted(out, "a per-read guard of the release updater; no retained buffer",
		capacity.ReleaseArtifactBytes,
		capacity.ReleaseListBytes,
		capacity.ReleaseUnpackedBytes,
		capacity.ReleaseStateFileBytes,
	)
	noted(out, "a count the release updater keeps in its state directory",
		capacity.ReleaseArchiveEntries,
		capacity.ReleaseBootAttempts,
		capacity.ReleaseSupervisorRuns,
		capacity.ReleaseBackupsKept,
		capacity.ReleasePreviousKept,
		capacity.ReleaseFailedVersions,
	)
	return out
}

// PerformanceMeasures returns static external-surface measurements for both
// cloud service-monitor rows and console performance rows.
func PerformanceMeasures() map[string]func() capacity.Reading {
	out := make(map[string]func() capacity.Reading, 42)
	noted(out, "this daemon holds no browser performance state; another page occupancy is unavailable here",
		"console.service_performance_body_bytes",
		"console.service_performance_points",
		"console.service_performance_routes",
		"console.service_performance_deployments",
		"console.service_performance_alerts",
		"console.service_performance_refresh_ms",
		"console.service_performance_timeout_ms",
		"console.local_performance_body_bytes",
		"console.local_performance_points",
		"console.local_performance_routes",
		"console.local_performance_slow_rows",
		"console.local_performance_inflight",
		"console.local_performance_refresh_ms",
		"console.local_performance_timeout_ms",
	)
	noted(out, "this daemon holds no service-monitor state; remote occupancy is unavailable here; inspect Admin monitoring",
		"cloud.service_monitor_minute_retention_seconds",
		"cloud.service_monitor_sample_seconds",
		"cloud.service_monitor_retention_seconds",
		"cloud.service_monitor_store_bytes",
		"cloud.service_monitor_batch_bytes",
		"cloud.service_monitor_routes",
		"cloud.service_monitor_batches_per_hour",
		"cloud.service_monitor_query_seconds",
		"cloud.service_monitor_query_bytes",
		"cloud.service_monitor_history_points",
		"cloud.service_monitor_query_points",
		"cloud.service_monitor_readers",
		"cloud.service_monitor_delete_rows",
		"cloud.service_monitor_deployment_rows",
		"cloud.service_monitor_fresh_seconds",
		"cloud.service_monitor_alert_attempts",
		"cloud.service_monitor_outbox_rows",
		"cloud.service_monitor_active_requests",
		"cloud.service_monitor_minute_buckets",
		"cloud.service_monitor_upload_attempts",
		"cloud.service_monitor_upload_deadline_ms",
		"cloud.service_monitor_alert_targets",
		"cloud.service_monitor_alert_lease_seconds",
		"cloud.service_monitor_host_command_seconds",
		"cloud.service_monitor_source_bytes",
		"cloud.service_monitor_runtime_memory_bytes",
		"cloud.service_monitor_runtime_tasks",
		"cloud.service_monitor_wal_bytes",
	)
	return out
}

// ConsoleMeasures measures every row of the register's "console" area.
func ConsoleMeasures() map[string]func() capacity.Reading {
	out := make(map[string]func() capacity.Reading, 160)
	addConsoleCoreMeasures(out)
	addConsoleHealthMeasures(out)
	addConsoleCopilotAndRelayMeasures(out)
	for name, measure := range PerformanceMeasures() {
		if strings.HasPrefix(name, "console.") {
			out[name] = measure
		}
	}
	for _, row := range capacity.Register() {
		if strings.HasPrefix(row.Name, "console.view_plugin_") {
			unmeasured(out, "browser-local plugin package or message bound; the daemon does not observe browser storage or frames", row.Name)
		}
	}
	return out
}

func addConsoleCoreMeasures(out map[string]func() capacity.Reading) {
	unmeasured(out, "quota and schedule reads are held in a browser tab; this daemon has no per-tab wait or occupancy measurements",
		"console.quota_read_wait_milliseconds",
		"console.schedule_read_wait_milliseconds",
		"console.schedule_retry_first_milliseconds",
		"console.schedule_retry_ceiling_milliseconds",
		"console.reads_out_per_target",
		"console.held_read_lost_milliseconds",
	)
	unmeasured(out, "per-call presentation batch; at most two Sessions, separate from task allowance", "console.copilot_session_report_batch")
	unmeasured(out, "call-local verified spoken identities; no browser speech state is read by the daemon", "console.copilot_session_report_refs")
	unmeasured(out, "per-call report scope; overflow remains unread and is disclosed, never presented as complete", "console.copilot_session_report_sessions")
	noted(out, "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store",
		"console.public_analytics_activems",
		"console.public_analytics_countries",
		"console.public_analytics_hours",
		"console.public_analytics_days",
		"console.public_analytics_page",
		"console.public_analytics_path",
		"console.public_analytics_readms",
		"console.public_analytics_rows",
	)
	noted(out, "Cloud edge preview deadline; this daemon does not observe hosted requests", "console.community_share_fetch_seconds")
	noted(out, "Cloud edge public-response guard; this daemon does not observe hosted response sizes", "console.community_share_response_bytes")
	noted(out, "public preview text guard shared by edge and browser; this daemon does not observe individual previews", "console.community_share_text_characters")
	noted(out, "per-browser support image guard; daemon cannot measure another browser's image state",
		"console.support_image_count",
		"console.support_image_source_bytes",
		"console.support_image_bytes",
		"console.support_image_edge",
		"console.support_image_upload_seconds",
	)
	noted(out, "per-browser help request deadline; no machine Session read", "console.support_request_seconds")
	noted(out, "per-browser visible help thread refresh interval", "console.support_refresh_seconds")
	noted(out, "per-browser support title input guard; Cloud independently validates titles", "console.support_title_characters")
	noted(out, "per-request HTTP body limit; the preview does not retain audio between requests", "console.whisper_preview_body_bytes")
	noted(out, "per-request preview deadline; the final transcription has a separate deadline", "console.whisper_preview_milliseconds")
	noted(out, "per-request limit for one 16 kHz mono PCM preview window", "console.whisper_preview_pcm_bytes")
	noted(out, "per-browser dictation recovery policy; this daemon cannot measure another browser's audio or processing",
		"console.voice_recording_bytes",
		"console.voice_stop_milliseconds",
		"console.voice_prepare_milliseconds",
		"console.voice_read_milliseconds",
	)
	noted(out, "per-browser representative video frame sampling; daemon cannot measure another device's decoder", "console.video_preview_frames")
	noted(out, "per-browser automatic video poster guard; daemon cannot measure another device's decoder",
		"console.video_preview_reads",
		"console.video_preview_side",
		"console.video_preview_bytes",
		"console.video_preview_milliseconds",
	)
	noted(out, "per-browser next-message cards; daemon cannot measure another device's queued inputs", "console.next_messages")
	noted(out, "per-Console older-page recovery guard; daemon cannot measure another device's restart count", "console.transcript_revision_restarts")
	errored(out, "live browser transcript failure counts are not observed by the daemon", "console.transcript_quiet_failures")
	noted(out, "per-Console Bot chat fallback timer; daemon cannot observe a browser's timers", "console.bot_chat_pushed_fallback_milliseconds")
	errored(out, "live browser transcript recovery timers are not observed by the daemon", "console.transcript_quiet_milliseconds")
	noted(out, "per-Console wheel fling guard; daemon cannot observe a browser's wheel events",
		"console.transcript_fling_gap_milliseconds",
		"console.transcript_fling_hold_milliseconds",
	)
	errored(out, "live browser transcript loading timers are not observed by the daemon", "console.transcript_slow_milliseconds")
	noted(out, "per-Console inventory read deadline; daemon cannot measure another device's pending read", "console.assistant_facts_read_milliseconds")
}

func addConsoleHealthMeasures(out map[string]func() capacity.Reading) {
	noted(out, "per-Console operator tab bound; daemon cannot measure another device's health page",
		capacity.ConsoleHealthUIRequestSeconds,
		capacity.ConsoleHealthUIBudgetSeconds,
		capacity.ConsoleHealthUIRefreshSeconds,
		capacity.ConsoleHealthUIParallelReads,
		capacity.ConsoleHealthUIQueuedReads,
		capacity.ConsoleHealthUIRetrySeconds,
		capacity.ConsoleHealthUIReadsPerLoad,
		capacity.ConsoleHealthUIBodyBytes,
		capacity.ConsoleHealthUIPageRows,
		capacity.ConsoleHealthUIEventPages,
		capacity.ConsoleHealthUIExportBytes,
		capacity.ConsoleHealthUIIDCharacters,
		capacity.ConsoleHealthUIIncidentPages,
		capacity.ConsoleHealthUIProbeTargets,
		capacity.ConsoleHealthUIProbeHosts,
		capacity.ConsoleHealthUIProbeClaims,
		capacity.ConsoleHealthUIInvestigations,
		capacity.ConsoleHealthUIInvestigationRefs,
		capacity.ConsoleHealthUITrendLanes,
		capacity.ConsoleHealthUITrendSignals,
		capacity.ConsoleHealthUIIncidentRows,
		capacity.ConsoleHealthUIIncidentExportBytes,
		capacity.ConsoleHealthUIIncidentWindowSeconds,
	)
	noted(out, "per-browser connection-health producer bound; the daemon cannot read another device's page",
		capacity.ConsoleViewerHealthBodyBytes,
		capacity.ConsoleViewerHealthBatchRows,
		capacity.ConsoleViewerHealthBufferRows,
		capacity.ConsoleViewerHealthSendEverySeconds,
		capacity.ConsoleViewerHealthCoalesceSeconds,
		capacity.ConsoleViewerHealthHourlyRequests,
		capacity.ConsoleViewerHealthHourlyBytes,
		capacity.ConsoleViewerHealthAttempts,
		capacity.ConsoleViewerHealthBackoffSeconds,
		capacity.ConsoleViewerHealthRetryAfterSeconds,
		capacity.ConsoleViewerHealthRequestSeconds,
		capacity.ConsoleViewerHealthElapsedSeconds,
		capacity.ConsoleViewerHealthCountRows,
	)
	noted(out, "per-Settings window cadence; daemon cannot measure live browser timers", capacity.ConsoleOwnerRetentionPollSeconds)
	noted(out, "per-Settings window read deadline; daemon cannot measure another window's wait", capacity.ConsoleOwnerRetentionRequestSeconds)
	noted(out, "per-browser encoded carrier queue; daemon cannot measure another device's held bytes", "console.carrier_receive_bytes")
	noted(out, "per-browser authentication queue; daemon cannot measure another device's pending envelopes", "console.carrier_receive_rows")
	noted(out, "per-Console opening recovery guard; daemon cannot measure another device's recovery attempts", capacity.ConsoleExecutionRecoveryAttempts)
	noted(out, "bounded per-browser terminal close receipts; daemon cannot measure another device's presentation cache", capacity.ConsoleClosedSessionReceipts)
	noted(out, "per-confirmed-start browser retry cadence; daemon cannot measure another device's timers", capacity.ConsoleStartedSessionRetry)
	noted(out, "per-confirmed-start browser follow window; daemon cannot measure another device's timers", capacity.ConsoleStartedSessionFollow)
	noted(out, "per-confirmed-start browser read budget; daemon cannot measure another device's attempts", capacity.ConsoleStartedSessionReads)
	noted(out, "per-Console tab cadence; daemon cannot measure live browser timers",
		capacity.ConsoleTranscriptSafetySeconds,
		capacity.ConsoleTranscriptFollowFast,
		capacity.ConsoleTranscriptFollowLater,
		capacity.ConsoleHealthLive,
		capacity.ConsoleSessionNotesSafety,
		capacity.ConsoleTranscriptFollowSeconds,
		capacity.ConsoleMachineListPoll,
	)
}

func addConsoleCopilotAndRelayMeasures(out map[string]func() capacity.Reading) {
	noted(out, "per-call list read budget; daemon cannot measure another device's reads", "console.copilot_list_transcript_reads")
	noted(out, "per-answer guide sections; daemon cannot measure another device's reads", "console.copilot_help_sections")
	noted(out, "per-section clip of the user guide; daemon cannot measure another device's reads", "console.copilot_help_section_characters")
	noted(out, "per-recap paging budget; daemon cannot measure another device's reads", "console.copilot_recap_pages")
	noted(out, "per-explanation recent reply count; enforced in the console", "console.copilot_recent_replies")
	noted(out, "per-explanation clip of a last reply; daemon cannot measure another device's reads", "console.copilot_reply_characters")
	noted(out, "per-note cut on a spoken Session recap; enforced in the console", "console.copilot_live_note_characters")
	noted(out, "per-append cut of GPT-Live context; enforced in the console", "console.copilot_live_append_tokens")
	noted(out, "per-note cut on a Session's newest reports; enforced in the console", "console.copilot_live_update_characters")
	noted(out, "per-call final usage wait after hangup; enforced in the console", "console.copilot_live_close_wait_milliseconds")
	noted(out, "per-call wait for the opening to be said; enforced in the console", "console.copilot_live_opening_wait_milliseconds")
	noted(out, "per-read age limit when the latest recap is asked for; enforced in the console", "console.copilot_fresh_recap_seconds")
	noted(out, "per-read age limit on a background recap; enforced in the console", "console.copilot_kept_recap_seconds")
	noted(out, "default recent-idle report window; elapsed idle time is estimated from confirmed activity", "console.copilot_recent_idle_seconds")
	noted(out, "fallback idle report window used only when the default window has no matches", "console.copilot_idle_fallback_seconds")
	noted(out, "per-call rename list guard; daemon cannot measure another device's calls", "console.copilot_smart_rename_sessions")
	noted(out, "per-read paging budget; daemon cannot measure another device's reads", "console.copilot_update_pages")
	noted(out, "per-browser report marks; daemon cannot measure another device's storage", "console.copilot_update_marks")
	noted(out, "per-screen-read retry budget; daemon cannot measure another device's reads", "console.copilot_screen_reads")
	noted(out, "per-call drawing cadence; daemon cannot measure a browser's frames", "console.copilot_orb_frames_per_second")
	noted(out, "per-call canvas density; daemon cannot measure a browser's canvas", "console.copilot_orb_pixel_ratio")
	noted(out, "per-Console opening history fill budget; daemon cannot measure another device’s reads", capacity.ConsoleTranscriptFillPages)
	noted(out, "per-Console tab guard; daemon cannot measure a tab's merged page", capacity.ConsoleTranscriptMergedRows)
	noted(out, "per-Console tab cadence; daemon cannot measure live browser retries", capacity.ConsoleTranscriptBackoffSeconds)
	noted(out, "per-Console relay reader cadence; daemon cannot measure another device's reads", capacity.ConsoleRelayTranscriptExpectReask)
	noted(out, "per-Console relay reader wait for this machine's own word list; daemon cannot measure another device's reads", capacity.ConsoleRelayFeatureWait)
	noted(out, "per-Console retry of a missing Cloud status row; daemon cannot measure another device's reads", capacity.ConsoleStatusGapRetry)
	noted(out, "per-Console retry of a transient role catalog failure; daemon cannot measure another device's reads", capacity.ConsolePersonaRetry)
	noted(out, "per-Console retry of a missing Cloud status inventory; daemon cannot measure another device's reads", capacity.ConsoleStatusMarkerRetry)
	noted(out, "per-Console pinned machine list read deadline; daemon cannot measure another device's wait", capacity.ConsolePinnedListReadTimeout)
	noted(out, "macOS shell's deadline for saving a pairing's permission; the daemon answers the save but does not see the shell's timer", capacity.ConsoleNativePairingSaveSeconds)
	noted(out, "per-Console retained inventory replay deadline; daemon cannot measure another device's wait", capacity.ConsoleStatusMarkerRecoveryWait)
	noted(out, "per-Console relay reader cadence for the opened Session's own row; daemon cannot measure another device's reads", capacity.ConsoleOpenedRowRestate)
	noted(out, "per-Console tab wait before the pane says the row has not come; daemon cannot measure live browser timers", capacity.ConsoleOpenedRowQuiet)
	noted(out, "per-browser direct-attempt record in that browser's storage; daemon cannot read another device's storage",
		capacity.ConsoleDirectHistoryHours,
		capacity.ConsoleDirectHistoryMachines,
	)
	noted(out, "per-browser last quota reading in that browser's storage; daemon cannot read another device's storage",
		capacity.ConsoleQuotaLastReadingMachines,
		capacity.ConsoleQuotaLastReadingAge,
	)
	noted(out, "per-Console tab cadence while an Ops link is being read; daemon cannot measure live browser timers", capacity.ConsoleOpsResolvingPoll)
	noted(out, "per-Console retry of a transient Bot Project catalog failure; daemon cannot measure another device's reads", capacity.ConsoleBotProjectCatalogRetry)
	unmeasured(out, "the console aborts local Bot reads with its own timer; the daemon cannot observe the browser's deadline or timeout result", "console.local_bot_read_timeout")
	unmeasured(out, "the browser tab caches the latest Sessions and task frames; the daemon cannot observe which frames the tab retains", "console.local_fleet_stream_frames")
	unmeasured(out, "the browser tab times its waits between fleet stream reconnects; the daemon does not observe those waits",
		"console.fleet_retry_first_milliseconds",
		"console.fleet_retry_ceiling_milliseconds",
	)
	noted(out, "per-Console Bot chat offline notice hold; daemon cannot observe a browser's timers", "console.chat_offline_notice_grace_milliseconds")
	noted(out, "per-browser thread page threshold; the daemon serves step times and does not judge staleness", "console.thread_progress_stuck_seconds")
	noted(out, "per-browser thread page list length; every step stays readable behind show all", "console.thread_progress_recent_steps")
	unmeasured(out, "the browser's Web Locks manager owns the lease per origin; an open daemon event stream does not reveal its lock state", "console.local_fleet_stream_lease")
}
