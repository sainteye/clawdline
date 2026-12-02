package http

import (
	"strings"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// consoleCapacityMeasures measures every row of the register's "console" area
// (capacity.AreaOf), one reading per row.
func (s *Server) consoleCapacityMeasures() map[string]func() capacity.Reading {
	out := map[string]func() capacity.Reading{
		"console.quota_read_wait_milliseconds":        quotaScheduleReadMeasurement,
		"console.schedule_read_wait_milliseconds":     quotaScheduleReadMeasurement,
		"console.schedule_retry_first_milliseconds":   quotaScheduleReadMeasurement,
		"console.schedule_retry_ceiling_milliseconds": quotaScheduleReadMeasurement,
		"console.reads_out_per_target":                quotaScheduleReadMeasurement,
		"console.held_read_lost_milliseconds":         quotaScheduleReadMeasurement,
		"console.copilot_session_report_batch": func() capacity.Reading {
			return capacity.Unmeasured("per-call presentation batch; at most two Sessions, separate from task allowance")
		},
		"console.copilot_session_report_refs": func() capacity.Reading {
			return capacity.Unmeasured("call-local verified spoken identities; no browser speech state is read by the daemon")
		},
		"console.copilot_session_report_sessions": func() capacity.Reading {
			return capacity.Unmeasured("per-call report scope; overflow remains unread and is disclosed, never presented as complete")
		},
		"console.public_analytics_activems": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_countries": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_hours": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_days": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_page": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_path": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_readms": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},
		"console.public_analytics_rows": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser public visit report guard; this daemon cannot measure another browser or the Cloud visit store"}
		},

		"console.community_share_fetch_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "Cloud edge preview deadline; this daemon does not observe hosted requests"}
		},
		"console.community_share_response_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "Cloud edge public-response guard; this daemon does not observe hosted response sizes"}
		},
		"console.community_share_text_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "public preview text guard shared by edge and browser; this daemon does not observe individual previews"}
		},
		"console.support_image_count": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser support image guard; daemon cannot measure another browser's image state"}
		},
		"console.support_image_source_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser support image guard; daemon cannot measure another browser's image state"}
		},
		"console.support_image_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser support image guard; daemon cannot measure another browser's image state"}
		},
		"console.support_image_edge": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser support image guard; daemon cannot measure another browser's image state"}
		},
		"console.support_image_upload_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser support image guard; daemon cannot measure another browser's image state"}
		},
		"console.support_request_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser help request deadline; no machine Session read"}
		},
		"console.support_refresh_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser visible help thread refresh interval"}
		},
		"console.support_title_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser support title input guard; Cloud independently validates titles"}
		},
		"console.whisper_preview_body_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request HTTP body limit; the preview does not retain audio between requests"}
		},
		"console.whisper_preview_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request preview deadline; the final transcription has a separate deadline"}
		},
		"console.whisper_preview_pcm_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-request limit for one 16 kHz mono PCM preview window"}
		},
		"console.voice_recording_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser dictation recovery policy; this daemon cannot measure another browser's audio or processing"}
		},
		"console.voice_stop_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser dictation recovery policy; this daemon cannot measure another browser's audio or processing"}
		},
		"console.voice_prepare_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser dictation recovery policy; this daemon cannot measure another browser's audio or processing"}
		},
		"console.voice_read_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser dictation recovery policy; this daemon cannot measure another browser's audio or processing"}
		},
		"console.video_preview_frames": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser representative video frame sampling; daemon cannot measure another device's decoder"}
		},
		"console.video_preview_reads": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser automatic video poster guard; daemon cannot measure another device's decoder"}
		},
		"console.video_preview_side": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser automatic video poster guard; daemon cannot measure another device's decoder"}
		},
		"console.video_preview_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser automatic video poster guard; daemon cannot measure another device's decoder"}
		},
		"console.video_preview_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser automatic video poster guard; daemon cannot measure another device's decoder"}
		},
		"console.next_messages": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser next-message cards; daemon cannot measure another device's queued inputs"}
		},
		"console.transcript_revision_restarts": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console older-page recovery guard; daemon cannot measure another device's restart count"}
		},
		"console.transcript_quiet_failures": func() capacity.Reading {
			return capacity.Reading{Err: "live browser transcript failure counts are not observed by the daemon"}
		},
		"console.bot_chat_pushed_fallback_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console Bot chat fallback timer; daemon cannot observe a browser's timers"}
		},
		"console.transcript_quiet_milliseconds": func() capacity.Reading {
			return capacity.Reading{Err: "live browser transcript recovery timers are not observed by the daemon"}
		},
		"console.transcript_fling_gap_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console wheel fling guard; daemon cannot observe a browser's wheel events"}
		},
		"console.transcript_fling_hold_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console wheel fling guard; daemon cannot observe a browser's wheel events"}
		},
		"console.transcript_slow_milliseconds": func() capacity.Reading {
			return capacity.Reading{Err: "live browser transcript loading timers are not observed by the daemon"}
		},
		"console.assistant_facts_read_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console inventory read deadline; daemon cannot measure another device's pending read"}
		},
		// The connection-health page's bounds live in each open operator tab.
		capacity.ConsoleHealthUIRequestSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIBudgetSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIRefreshSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIParallelReads: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIQueuedReads: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIRetrySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIReadsPerLoad: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIPageRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIEventPages: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIExportBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIIDCharacters: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIIncidentPages: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIProbeTargets: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIProbeHosts: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIProbeClaims: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIInvestigations: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIInvestigationRefs: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUITrendLanes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUITrendSignals: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIIncidentRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIIncidentExportBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		capacity.ConsoleHealthUIIncidentWindowSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console operator tab bound; daemon cannot measure another device's health page"}
		},
		// The browser connection-health producer's bounds live in each signed-in page that turned
		// it on; the page counts its own drops (ViewerHealthProducer.status), the daemon sees none.
		capacity.ConsoleViewerHealthBodyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthBatchRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthBufferRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthSendEverySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthCoalesceSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthHourlyRequests: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthHourlyBytes: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthAttempts: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthBackoffSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthRetryAfterSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthRequestSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthElapsedSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		capacity.ConsoleViewerHealthCountRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser connection-health producer bound; the daemon cannot read another device's page"}
		},
		// Settings → Remote's owner-diagnostics block reads on its own cadence in each open window.
		capacity.ConsoleOwnerRetentionPollSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Settings window cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleOwnerRetentionRequestSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Settings window read deadline; daemon cannot measure another window's wait"}
		},
		"console.carrier_receive_bytes": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser encoded carrier queue; daemon cannot measure another device's held bytes"}
		},
		"console.carrier_receive_rows": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser authentication queue; daemon cannot measure another device's pending envelopes"}
		},
		capacity.ConsoleExecutionRecoveryAttempts: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console opening recovery guard; daemon cannot measure another device's recovery attempts"}
		},
		capacity.ConsoleClosedSessionReceipts: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "bounded per-browser terminal close receipts; daemon cannot measure another device's presentation cache"}
		},
		capacity.ConsoleStartedSessionRetry: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-confirmed-start browser retry cadence; daemon cannot measure another device's timers"}
		},
		capacity.ConsoleStartedSessionFollow: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-confirmed-start browser follow window; daemon cannot measure another device's timers"}
		},
		capacity.ConsoleStartedSessionReads: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-confirmed-start browser read budget; daemon cannot measure another device's attempts"}
		},
		// The console's transcript cadence lives in each open tab; the
		// daemon serves the reads and cannot count a tab's timers.
		capacity.ConsoleTranscriptSafetySeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleTranscriptFollowFast: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleTranscriptFollowLater: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleHealthLive: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleSessionNotesSafety: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleTranscriptFollowSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		"console.copilot_list_transcript_reads": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-call list read budget; daemon cannot measure another device's reads"}
		},
		"console.copilot_help_sections": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-answer guide sections; daemon cannot measure another device's reads"}
		},
		"console.copilot_help_section_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-section clip of the user guide; daemon cannot measure another device's reads"}
		},
		"console.copilot_recap_pages": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-recap paging budget; daemon cannot measure another device's reads"}
		},
		"console.copilot_recent_replies": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-explanation recent reply count; enforced in the console"}
		},
		"console.copilot_reply_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-explanation clip of a last reply; daemon cannot measure another device's reads"}
		},
		"console.copilot_live_note_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-note cut on a spoken Session recap; enforced in the console"}
		},
		"console.copilot_live_append_tokens": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-append cut of GPT-Live context; enforced in the console"}
		},
		"console.copilot_live_update_characters": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-note cut on a Session's newest reports; enforced in the console"}
		},
		"console.copilot_live_close_wait_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-call final usage wait after hangup; enforced in the console"}
		},
		"console.copilot_live_opening_wait_milliseconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-call wait for the opening to be said; enforced in the console"}
		},
		"console.copilot_fresh_recap_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read age limit when the latest recap is asked for; enforced in the console"}
		},
		"console.copilot_kept_recap_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read age limit on a background recap; enforced in the console"}
		},
		"console.copilot_recent_idle_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "default recent-idle report window; elapsed idle time is estimated from confirmed activity"}
		},
		"console.copilot_idle_fallback_seconds": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "fallback idle report window used only when the default window has no matches"}
		},

		"console.copilot_smart_rename_sessions": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-call rename list guard; daemon cannot measure another device's calls"}
		},
		"console.copilot_update_pages": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-read paging budget; daemon cannot measure another device's reads"}
		},
		"console.copilot_update_marks": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser report marks; daemon cannot measure another device's storage"}
		},
		"console.copilot_screen_reads": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-screen-read retry budget; daemon cannot measure another device's reads"}
		},
		"console.copilot_orb_frames_per_second": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-call drawing cadence; daemon cannot measure a browser's frames"}
		},
		"console.copilot_orb_pixel_ratio": func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-call canvas density; daemon cannot measure a browser's canvas"}
		},
		capacity.ConsoleTranscriptFillPages: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console opening history fill budget; daemon cannot measure another device’s reads"}
		},
		capacity.ConsoleTranscriptMergedRows: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab guard; daemon cannot measure a tab's merged page"}
		},
		capacity.ConsoleTranscriptBackoffSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser retries"}
		},
		capacity.ConsoleRelayTranscriptExpectReask: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console relay reader cadence; daemon cannot measure another device's reads"}
		},
		capacity.ConsoleRelayFeatureWait: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console relay reader wait for this machine's own word list; daemon cannot measure another device's reads"}
		},
		capacity.ConsoleStatusGapRetry: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console retry of a missing Cloud status row; daemon cannot measure another device's reads"}
		},
		capacity.ConsolePersonaRetry: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console retry of a transient role catalog failure; daemon cannot measure another device's reads"}
		},
		capacity.ConsoleStatusMarkerRetry: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console retry of a missing Cloud status inventory; daemon cannot measure another device's reads"}
		},
		capacity.ConsolePinnedListReadTimeout: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console pinned machine list read deadline; daemon cannot measure another device's wait"}
		},
		capacity.ConsoleNativePairingSaveSeconds: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "macOS shell's deadline for saving a pairing's permission; the daemon answers the save but does not see the shell's timer"}
		},
		capacity.ConsoleStatusMarkerRecoveryWait: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console retained inventory replay deadline; daemon cannot measure another device's wait"}
		},
		capacity.ConsoleOpenedRowRestate: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console relay reader cadence for the opened Session's own row; daemon cannot measure another device's reads"}
		},
		capacity.ConsoleOpenedRowQuiet: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab wait before the pane says the row has not come; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleDirectHistoryHours: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser direct-attempt record in that browser's storage; daemon cannot read another device's storage"}
		},
		capacity.ConsoleDirectHistoryMachines: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser direct-attempt record in that browser's storage; daemon cannot read another device's storage"}
		},
		capacity.ConsoleQuotaLastReadingMachines: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser last quota reading in that browser's storage; daemon cannot read another device's storage"}
		},
		capacity.ConsoleQuotaLastReadingAge: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-browser last quota reading in that browser's storage; daemon cannot read another device's storage"}
		},
		capacity.ConsoleMachineListPoll: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence; daemon cannot measure live browser timers"}
		},
		capacity.ConsoleOpsResolvingPoll: func() capacity.Reading {
			return capacity.Reading{Known: true, Note: "per-Console tab cadence while an Ops link is being read; daemon cannot measure live browser timers"}
		},
	}
	for name, measure := range performanceCapacityMeasures() {
		if strings.HasPrefix(name, "console.") {
			out[name] = measure
		}
	}
	for _, row := range capacity.Register() {
		if strings.HasPrefix(row.Name, "console.view_plugin_") {
			out[row.Name] = func() capacity.Reading {
				return capacity.Unmeasured("browser-local plugin package or message bound; the daemon does not observe browser storage or frames")
			}
		}
	}
	return withLocalConsoleCapacityMeasures(out)
}

func withLocalConsoleCapacityMeasures(out map[string]func() capacity.Reading) map[string]func() capacity.Reading {
	out[capacity.ConsoleBotProjectCatalogRetry] = func() capacity.Reading {
		return capacity.Reading{Known: true, Note: "per-Console retry of a transient Bot Project catalog failure; daemon cannot measure another device's reads"}
	}
	out["console.local_bot_read_timeout"] = func() capacity.Reading {
		return capacity.Unmeasured("the console aborts local Bot reads with its own timer; the daemon cannot observe the browser's deadline or timeout result")
	}
	out["console.local_fleet_stream_frames"] = func() capacity.Reading {
		return capacity.Unmeasured("the browser tab caches the latest Sessions and task frames; the daemon cannot observe which frames the tab retains")
	}
	for _, name := range []string{"console.fleet_retry_first_milliseconds", "console.fleet_retry_ceiling_milliseconds"} {
		out[name] = func() capacity.Reading {
			return capacity.Unmeasured("the browser tab times its waits between fleet stream reconnects; the daemon does not observe those waits")
		}
	}
	out["console.chat_offline_notice_grace_milliseconds"] = func() capacity.Reading {
		return capacity.Reading{Known: true, Note: "per-Console Bot chat offline notice hold; daemon cannot observe a browser's timers"}
	}
	out["console.thread_progress_stuck_seconds"] = func() capacity.Reading {
		return capacity.Reading{Known: true, Note: "per-browser thread page threshold; the daemon serves step times and does not judge staleness"}
	}
	out["console.thread_progress_recent_steps"] = func() capacity.Reading {
		return capacity.Reading{Known: true, Note: "per-browser thread page list length; every step stays readable behind show all"}
	}
	out["console.local_fleet_stream_lease"] = func() capacity.Reading {
		return capacity.Unmeasured("the browser's Web Locks manager owns the lease per origin; an open daemon event stream does not reveal its lock state")
	}
	return out
}

func quotaScheduleReadMeasurement() capacity.Reading {
	return capacity.Unmeasured("quota and schedule reads are held in a browser tab; this daemon has no per-tab wait or occupancy measurements")
}
