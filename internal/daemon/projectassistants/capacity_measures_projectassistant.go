package projectassistants

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *capacityHTTP) scratchBytesMeasure() capacity.Reading {
	if r := s.scratchReadings.Load(); r != nil {
		return r.bytes
	}
	return s.unscannedScratchReading()
}

func (s *capacityHTTP) scratchRetentionMeasure() capacity.Reading {
	if r := s.scratchReadings.Load(); r != nil {
		return r.age
	}
	r := s.unscannedScratchReading()
	r.WindowSeconds = capacity.BotScratchRetentionSecondsLimit
	return r
}

func (s *capacityHTTP) scratchSweepMeasure() capacity.Reading {
	if r := s.scratchReadings.Load(); r != nil {
		return capacity.Reading{Known: true, Used: int64(time.Since(r.at) / time.Second)}
	}
	return s.unscannedScratchReading()
}

func (s *capacityHTTP) unscannedScratchReading() capacity.Reading {
	if _, err := os.Lstat(s.hostRuntime().projectAssistantOutputs().ScratchDir); os.IsNotExist(err) {
		return capacity.Reading{Known: true}
	}
	return capacity.Unmeasured("Bot scratch has not been scanned yet")
}

func botWorkContinuationsMeasure() capacity.Reading {
	return capacity.Reading{Known: true, Note: "per-task continuation count, enforced from the durable round"}
}

func botWorkDispatcherWaitMeasure() capacity.Reading {
	return capacity.Reading{Known: true, Note: "per-report wait ceiling, enforced from the durable report time and task deadline"}
}

func botRestartAttemptsMeasure() capacity.Reading {
	return capacity.Reading{Known: true, Note: "per-turn recovery ceiling, enforced from the durable restart count"}
}

func (s *capacityHTTP) artifactMediaCacheMeasure() capacity.Reading {
	held, entries, evicted, lastAt := s.artifactMediaCache.Reading()
	return capacity.Reading{Known: true, Used: held,
		Counters: capacity.Counters{Evicted: evicted, LastActionAt: lastAt},
		Note:     fmt.Sprintf("%d split artifact(s) held", entries)}
}

func (s *capacityHTTP) projectAssistantUsage() (app.RuntimeUsage, bool) {
	p := &s.projectAssistants
	p.mu.RLock()
	h, failed := p.host, p.inspectionFailed
	p.mu.RUnlock()
	if h == nil {
		return app.RuntimeUsage{Known: !failed}, failed
	}
	_, err := h.Service()
	u := h.Usage()
	u.Known = u.Known && !failed
	return u, err == nil
}

func (s *capacityHTTP) projectAssistantCountMeasure(selectCount func(app.RuntimeUsage) int, note string) func() capacity.Reading {
	return func() capacity.Reading {
		u, installed := s.projectAssistantUsage()
		if !installed {
			return capacity.Reading{Known: true, Note: "source unconfigured or Bot schema never installed; no runtime allocation"}
		}
		return capacity.Reading{Known: u.Known, Used: int64(selectCount(u)), Note: note}
	}
}

func (s *capacityHTTP) projectAssistantSessionMeasure(selectCount func(app.SessionUsage) int, note string) func() capacity.Reading {
	return s.projectAssistantCountMeasure(func(u app.RuntimeUsage) int {
		// Each register bound applies to one native session. Expose its largest
		// observed occupancy, not an invented aggregate RPC count.
		n := 0
		for _, session := range u.Sessions {
			n = max(n, selectCount(session))
		}
		return n
	}, note)
}

func (s *capacityHTTP) projectAssistantUnobserved(note string) func() capacity.Reading {
	return func() capacity.Reading {
		_, installed := s.projectAssistantUsage()
		return capacity.Reading{Known: !installed, Note: note}
	}
}

func (s *capacityHTTP) projectAssistantServerCountMeasure(processes bool) func() capacity.Reading {
	return func() capacity.Reading {
		p := &s.projectAssistants
		p.mu.RLock()
		h, failed := p.host, p.inspectionFailed
		p.mu.RUnlock()
		if h == nil {
			return capacity.Reading{Known: !failed, Note: "no source server registry before feature installation"}
		}
		if _, err := h.Service(); err != nil {
			return capacity.Reading{Known: !failed, Note: "source server schema never installed"}
		}
		u, err := h.ServerUsage(context.Background())
		if err != nil || failed {
			return capacity.Unmeasured("source server catalog or registry unavailable")
		}
		if processes {
			return capacity.Reading{Known: u.Known, Used: int64(u.Processes), Note: "owned source attempts; unknown cleanup retains occupancy and is not zero"}
		}
		return capacity.Reading{Known: true, Used: int64(u.Definitions), Note: "actual admitted source definitions; removed-ID tombstones are separate"}
	}
}

func (s *capacityHTTP) projectAssistantReviewMeasure(sender bool) func() capacity.Reading {
	return func() capacity.Reading {
		p := &s.projectAssistants
		p.mu.RLock()
		h, failed := p.host, p.inspectionFailed
		p.mu.RUnlock()
		if h == nil {
			return capacity.Reading{Known: !failed, Note: "no installed Bot collaboration store"}
		}
		total, largest, err := h.CollaborationUsage(context.Background())
		if err != nil {
			return capacity.Unmeasured("durable collaboration count unavailable")
		}
		if sender {
			total = largest
		}
		return capacity.Reading{Known: true, Used: total, Note: "durable outstanding exchanges; historical facts and owned process cleanup are counted separately"}
	}
}

func (s *capacityHTTP) projectAssistantConfigCacheMeasure(age bool) func() capacity.Reading {
	return func() capacity.Reading {
		p := &s.projectAssistants
		p.mu.RLock()
		h, failed := p.host, p.inspectionFailed
		p.mu.RUnlock()
		if failed {
			return capacity.Unmeasured("Bot Host inspection failed")
		}
		if h == nil {
			return capacity.Reading{Known: true, Note: "no Bot configuration cache before installation"}
		}
		service, err := h.Service()
		if err != nil {
			return capacity.Reading{Known: true, Note: "Bot configuration service has not been installed"}
		}
		entries, oldestSeconds := service.ConfigurationCacheUsage()
		if age {
			return capacity.Reading{Known: true, Used: oldestSeconds, Note: "age of the oldest catalog still eligible for reuse"}
		}
		return capacity.Reading{Known: true, Used: int64(entries), Note: "retained native configuration catalogs"}
	}
}

func (s *capacityHTTP) projectAssistantConnectorSecretTargetsMeasure() capacity.Reading {
	p := &s.projectAssistants
	p.mu.RLock()
	h, failed := p.host, p.inspectionFailed
	p.mu.RUnlock()
	if h == nil {
		return capacity.Reading{Known: !failed, Note: "no active connector target registry"}
	}
	n, known := h.ConnectorSecretTargetUsage()
	return capacity.Reading{Known: known, Used: int64(n), Note: "actual live expiring connector credential targets"}
}

func (s *capacityHTTP) projectAssistantAgentRestMeasure() capacity.Reading {
	p := &s.projectAssistants
	p.mu.RLock()
	h, failed, clock := p.host, p.inspectionFailed, p.clock
	p.mu.RUnlock()
	if h == nil {
		return capacity.Reading{Known: !failed, Note: "no installed Bot store; no machine rest allocated"}
	}
	rests, err := h.AgentRests(context.Background())
	if err != nil {
		return capacity.Unmeasured("machine rest read failed")
	}
	now := time.Now()
	if clock != nil {
		now = clock()
	}
	var seconds int64
	for _, rest := range rests {
		if left := int64(rest.Until.Sub(now).Seconds()); left > seconds {
			seconds = left
		}
	}
	return capacity.Reading{Known: true, Used: seconds, Note: "largest remaining durable default-login rest on this machine, read without provider IO"}
}

func (s *capacityHTTP) projectAssistantConfigProbesMeasure() capacity.Reading {
	p := &s.projectAssistants
	p.mu.RLock()
	h, failed := p.host, p.inspectionFailed
	p.mu.RUnlock()
	if failed {
		return capacity.Unmeasured("Bot Host inspection failed")
	}
	if h == nil {
		return capacity.Reading{Known: true, Note: "no Bot Host or discovery allocation"}
	}
	return capacity.Reading{Known: true, Used: int64(h.ConfigurationUsage()), Note: "currently owned disposable native configuration probes"}
}

func (s *capacityHTTP) projectAssistantLoginSecretTargetsMeasure() capacity.Reading {
	p := &s.projectAssistants
	p.mu.RLock()
	h, failed := p.host, p.inspectionFailed
	p.mu.RUnlock()
	if failed {
		return capacity.Unmeasured("Bot Host inspection failed")
	}
	if h == nil {
		return capacity.Reading{Known: true, Note: "no Bot secret target owner"}
	}
	used, known := h.LoginSecretTargetUsage()
	if !known {
		return capacity.Unmeasured("Bot secret target owner cannot be inspected")
	}
	return capacity.Reading{Known: true, Used: int64(used), Note: "current unexpired Bot profile Secret Handoff targets"}
}

func botReviewReplyMeasure() capacity.Reading {
	u := pa.CollaborationReplyUsage()
	return capacity.Reading{Known: true, Used: u.Largest, Counters: capacity.Counters{Refused: u.Truncated}, Note: "largest stored Bot reply since start; refused counts replies whose tail was cut and marked for the requester"}
}

func (s *capacityHTTP) botServerProbeReadersMeasure() capacity.Reading {
	if !s.projectAssistants.nativeACP {
		return capacity.Unmeasured("Bot ACP adapter not wired")
	}
	return capacity.Reading{Known: true, Used: int64(projectassistantacp.SourceTCPReaders()), Note: "actual active source TCP observations; busy readers refuse without queuing another OS probe"}
}

func (s *capacityHTTP) measures() map[string]func() capacity.Reading {
	pure := httptransport.NoteReading("effect-free input validator or request-owned bounded page; no retained allocation")
	unobserved := s.projectAssistantUnobserved("no allocation before installation; installed durable queues, native descendants and IO duration are not exposed by Host.Usage")
	serverUnobserved := s.projectAssistantUnobserved("no source runtime allocation before installation; Host does not expose retained server log/caller occupancy")

	measures := s.botRoutineHookCapacityMeasures()
	for key, measure := range map[string]func() capacity.Reading{
		capacity.BotsRestartAttempts:        botRestartAttemptsMeasure,
		"bots.server_definitions":           s.projectAssistantServerCountMeasure(false),
		"bots.server_processes":             s.projectAssistantServerCountMeasure(true),
		"bots.server_spec_bytes":            pure,
		"bots.server_log_bytes":             serverUnobserved,
		"bots.server_caller_receipts":       serverUnobserved,
		"bots.server_unconfirmed_notice_ms": httptransport.NoteReading("time an individual server's authority can be unknown before a notice is due"),
		"bots.server_probe_readers":         s.botServerProbeReadersMeasure,
		"bots.archive_bytes": func() capacity.Reading {
			return capacity.Unmeasured("offline CLI input is not retained or observed by the daemon")
		},
		"bots.cloud_receipts":                     s.networkHTTP().botCloudMeasure("receipts"),
		"bots.cloud_pending":                      s.networkHTTP().botCloudMeasure("pending"),
		"bots.cloud_frames":                       s.networkHTTP().botCloudMeasure("frames"),
		"bots.cloud_endpoints":                    s.networkHTTP().botCloudMeasure("endpoints"),
		"bots.cloud_lease_seconds":                s.networkHTTP().botCloudMeasure("lease"),
		"bots.cloud_refresh_seconds":              s.networkHTTP().botCloudMeasure("refresh"),
		"bots.network_grants":                     s.networkHTTP().botNetworkGrantMeasure,
		"bots.assistant_frames":                   s.networkHTTP().botAssistantFramesMeasure,
		"bots.assistant_grants":                   s.networkHTTP().botAssistantRowsMeasure("project_assistant_gateway_grants"),
		"bots.assistant_receipts":                 s.networkHTTP().botAssistantRowsMeasure("project_assistant_gateway_receipts"),
		"bots.network_receipts":                   s.networkHTTP().botNetworkReceiptMeasure,
		"bots.connector_credentials":              func() capacity.Reading { return s.connectorRows("project_assistant_connector_credentials") },
		"bots.connector_credential_holds":         func() capacity.Reading { return s.connectorRows("project_assistant_connector_holds") },
		"bots.connector_secret_targets":           s.projectAssistantConnectorSecretTargetsMeasure,
		capacity.BotsSkillAssetFiles:              func() capacity.Reading { return s.extensionFilesMeasure(true) },
		capacity.BotsConnectorProcesses:           func() capacity.Reading { return s.extensionFilesMeasure(false) },
		capacity.BotsManagerCardUnits:             pure,
		capacity.BotsManagerApprovalSeconds:       unobserved,
		capacity.BotsManagerPending:               unobserved,
		"bots.routine_event_name_bytes":           pure,
		"bots.tower_zone_shown":                   pure,
		"bots.tower_floors":                       pure,
		"bots.tower_floor_projects":               pure,
		"bots.decision_offers":                    pure,
		"bots.decision_suggested_replies":         pure,
		"bots.decision_question_bytes":            pure,
		"bots.decision_answer_bytes":              pure,
		"bots.decision_reply_bytes":               pure,
		"bots.decision_request_quote_bytes":       pure,
		"bots.decision_offer_seconds":             unobserved,
		"bots.tower_floor_project_bytes":          pure,
		"bots.message_search_query_bytes":         pure,
		"bots.message_search_terms":               pure,
		"bots.message_search_rows":                pure,
		"bots.message_search_bot_hits":            pure,
		"bots.message_search_find_hits":           pure,
		"bots.routine_preview_field_bytes":        pure,
		"bots.routine_event_filters":              pure,
		"bots.routine_filter_key_bytes":           pure,
		"bots.routine_filter_value_bytes":         pure,
		"bots.routine_webhook_body_bytes":         pure,
		"bots.routine_delivery_id_bytes":          pure,
		"bots.routine_github_event_bytes":         pure,
		"bots.routine_hook_secret_bytes":          unobserved,
		"bots.follow_up_pending":                  unobserved,
		"bots.follow_up_seconds":                  pure,
		"bots.follow_up_chain":                    pure,
		"bots.follow_up_tokens":                   pure,
		"bots.follow_up_title_characters":         pure,
		"bots.routine_retry_attempts":             unobserved,
		"bots.routine_retry_delay_seconds":        pure,
		"bots.routine_webhook_interval_seconds":   pure,
		"bots.routine_coalesced_events":           pure,
		"bots.routine_coalesced_event_bytes":      pure,
		"bots.routine_coalesced_count":            pure,
		capacity.BotsContinuationMessages:         pure,
		capacity.BotsContinuationQuoteBytes:       pure,
		capacity.BotsReviewPending:                s.projectAssistantReviewMeasure(false),
		capacity.BotsReviewPerSender:              s.projectAssistantReviewMeasure(true),
		capacity.BotsReviewHops:                   pure,
		capacity.BotsReviewQuoteRounds:            pure,
		capacity.BotsReviewQuoteBytes:             pure,
		capacity.BotsReviewRequest:                pure,
		capacity.BotsReviewReply:                  botReviewReplyMeasure,
		"bots.notify_summary_bytes":               boundReading(pa.NotifySummaryBytesUsage, "longest notify_person summary a Bot sent since start; refused counts longer ones"),
		"bots.notify_detail_bytes":                boundReading(pa.NotifyDetailBytesUsage, "longest notify_person detail a Bot sent since start; refused counts longer ones"),
		"bots.peer_note_bytes":                    boundReading(pa.PeerNoteBytesUsage, "largest note a Bot sent its own chat while handling another Bot's request since start; refused counts longer notes"),
		"bots.peer_notes_per_request":             boundReading(pa.PeerNotesPerRequestUsage, "most notes one request from another Bot has led to since start; refused counts notes past the bound"),
		capacity.BotsRoomPictures:                 boundReading(pa.RoomPictureUsage, "most pictures on one person line in a room since start; refused counts lines with more"),
		"bots.runtime_orphan_grace_seconds":       httptransport.NoteReading("grace period before an unheld leased Bot runtime scratch directory is removed as a crash orphan"),
		"bots.adapter_previous_versions_kept":     httptransport.NoteReading("previous sealed Bot adapter versions retained for rollback per adapter manifest"),
		capacity.BotsFallbacks:                    pure,
		capacity.BotsSettingsRebaseAttempts:       pure,
		capacity.BotsAgentRestSeconds:             s.projectAssistantAgentRestMeasure,
		capacity.BotsErrorKindBytes:               pure,
		capacity.BotsRoutineDefinitions:           unobserved,
		capacity.BotsRoutineProgressTokens:        pure,
		capacity.BotsRoutineTriggers:              pure,
		capacity.BotsRoutineTickMilliseconds:      pure,
		"bots.background_waiting":                 unobserved,
		"bots.ended_command_seconds":              unobserved,
		"bots.background_threads":                 unobserved,
		"bots.routine_background_threads":         unobserved,
		"bots.routine_background_waiting":         unobserved,
		"bots.routine_retained_workers":           unobserved,
		capacity.BotsRoutinePending:               unobserved,
		capacity.BotsRoutineNameBytes:             pure,
		capacity.BotsRoutineInstructionBytes:      pure,
		capacity.BotsRoutineIntervalSeconds:       pure,
		capacity.BotsRoutineTimeoutSeconds:        unobserved,
		capacity.BotsRoutineFinishedRuns:          unobserved,
		capacity.BotsInputBytes:                   pure,
		capacity.BotsInputChunkBytes:              pure,
		capacity.BotsConnectorNotifications:       unobserved,
		capacity.BotsRosterSubscribers:            unobserved,
		capacity.BotsRosterWakeups:                unobserved,
		capacity.BotsRosterLifetime:               pure,
		capacity.BotsRosterRecheck:                pure,
		capacity.BotDiscoveryPageRows:             pure,
		capacity.BotDiscoveryRoundTitleCharacters: pure,
		capacity.BotDiscoveryInboxPageRows:        pure,
		capacity.BotsDispatchedStripRows: func() capacity.Reading {
			return capacity.Unmeasured("each browser composes its dispatched-work strip; the source does not observe the rendered row count")
		},
		capacity.BotsCompletionWakeRetrySeconds: pure,
		capacity.BotsGroupPreviewAvatars: func() capacity.Reading {
			return capacity.Unmeasured("each browser composes its group avatar preview; the source does not observe the rendered member count")
		},
		capacity.BotsRosterClientRows: func() capacity.Reading {
			return capacity.Unmeasured("each browser owns its retained Bot rows and removal revisions; the source does not observe client occupancy")
		},
		capacity.BotsArtifactTitleBytes:         pure,
		capacity.BotsScratchBytes:               s.scratchBytesMeasure,
		capacity.BotsScratchRetention:           s.scratchRetentionMeasure,
		capacity.BotsScratchSweep:               s.scratchSweepMeasure,
		capacity.BotsOutputBytes:                pure,
		capacity.BotsArtifactBytes:              pure,
		"bots.artifact_deferred_asset_bytes":    pure,
		"bots.artifact_preview_edge_pixels":     pure,
		"bots.artifact_asset_cache_bytes":       s.artifactMediaCacheMeasure,
		capacity.BotsLibraryPruneSeconds:        pure,
		capacity.BotsLibraryPruneMessages:       pure,
		capacity.BotsOutputChunkBytes:           pure,
		capacity.BotsInlineImageBytes:           pure,
		capacity.BotsOwnedDescendants:           unobserved,
		capacity.BotsReadViewCursorBytes:        pure,
		capacity.BotsFailureDetailBytes:         pure,
		capacity.BotsNameRunes:                  pure,
		capacity.BotsGroupDescriptionRunes:      pure,
		capacity.BotsInstructionBytes:           pure,
		capacity.BotsMessageBytes:               pure,
		capacity.BotsUserMessageBytes:           pure,
		capacity.BotsAutomationBacklog:          unobserved,
		capacity.BotsPageRows:                   pure,
		capacity.BotsEventRows:                  pure,
		"bots.chat_initial_page_rows":           pure,
		"bots.exchange_excerpt_characters":      pure,
		capacity.BotsActors:                     s.projectAssistantCountMeasure(func(u app.RuntimeUsage) int { return u.ActiveActors }, "actual Host.Usage actors; pending or unknown cleanup is not known zero"),
		capacity.BotsRPCPending:                 s.projectAssistantSessionMeasure(func(u app.SessionUsage) int { return u.PendingRPC }, "largest occupied owned MCP HTTP request pool"),
		capacity.BotsFrames:                     unobserved,
		capacity.BotsProcessCensusBytes:         unobserved,
		capacity.BotsProcessCensusAttempts:      unobserved,
		capacity.BotsStderr:                     s.projectAssistantSessionMeasure(func(u app.SessionUsage) int { return u.StderrBytes }, "largest session-reported stderr byte count; no content is exposed"),
		capacity.BotsMCPWrite:                   unobserved,
		capacity.BotsCleanup:                    unobserved,
		capacity.BotsCleanupRetries:             unobserved,
		capacity.BotsCleanupRetryDelay:          unobserved,
		capacity.BotsCleanupSlowRetryDelay:      unobserved,
		capacity.BotsUnscannedCensusGap:         unobserved,
		capacity.BotsCleanupSlowRetries:         unobserved,
		capacity.BotsRPCDeadline:                unobserved,
		capacity.BotsTurnControlWindow:          unobserved,
		capacity.BotsSurvey:                     pure,
		capacity.BotsChatGap:                    pure,
		capacity.BotsEventRefresh:               pure,
		capacity.BotsWorkerIdleSeconds:          pure,
		capacity.BotsAdapterInstallSeconds:      pure,
		capacity.BotsToolProbe:                  pure,
		capacity.BotsToolProbeBytes:             pure,
		capacity.BotsFeatureProbeBytes:          pure,
		capacity.BotsPermissionActionBytes:      pure,
		capacity.BotsSendBodyBytes:              pure,
		capacity.BotsAttachmentBytes:            pure,
		capacity.BotsMemoryEntries:              pure,
		"bots.config_probes":                    s.projectAssistantConfigProbesMeasure,
		"bots.config_cache_entries":             s.projectAssistantConfigCacheMeasure(false),
		"bots.config_cache_seconds":             s.projectAssistantConfigCacheMeasure(true),
		"bots.dispatch_rules":                   s.botDispatchRulesMeasure,
		capacity.BotsWorkMessageBytes:           pure,
		capacity.BotsWorkContinuations:          botWorkContinuationsMeasure,
		capacity.BotsWorkDispatcherWait:         botWorkDispatcherWaitMeasure,
		"bots.login_profiles":                   s.loginProfileMeasure,
		"bots.login_secret_targets":             s.projectAssistantLoginSecretTargetsMeasure,
		"bots.extensions":                       s.memorySettingsMeasure(`SELECT coalesce(max(coalesce(json_array_length(CAST(data AS TEXT),'$.Bot.extensions.skills'),0)+coalesce(json_array_length(CAST(data AS TEXT),'$.Bot.extensions.connectors'),0)),0) FROM project_assistant_bots`, "largest persisted application extension selection per Bot"),
		"bots.config_options":                   s.memorySettingsMeasure(`SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM project_assistant_bots b,json_each(CAST(b.data AS TEXT),'$.Bot.runtime_settings.options') GROUP BY b.machine,b.bot)`, "largest persisted configuration option count per Bot; discovery catalogs hold no retained allocation"),
		"bots.config_value_bytes":               s.memorySettingsMeasure(`SELECT coalesce(max(max(length(CAST(t.value AS BLOB)),length(CAST(t.key AS BLOB)))),0) FROM project_assistant_bots b,json_tree(CAST(b.data AS TEXT),'$.Bot.runtime_settings') t WHERE t.type='text'`, "largest persisted model, option key or value in UTF-8 bytes per Bot"),
		"bots.login_probe_attempts":             httptransport.NoteReading("attempt limit per login-profile probe, with no shared retry queue"),
		"bots.login_probe_backoff_milliseconds": httptransport.NoteReading("maximum wait between attempts inside a login-profile probe"),
		"bots.login_status_milliseconds":        httptransport.NoteReading("deadline for one native sign-in status read inside a check; nothing is retained after it"),
		"bots.config_choices":                   pure,
		"bots.memory_preview":                   pure,
		"bots.dream_messages":                   pure,
		"bots.dream_message_characters":         pure,
		"bots.dream_reply_characters":           pure,
		"bots.dream_changes":                    pure,
		"bots.dream_runs":                       pure,
		"bots.dispatch_hint_bytes":              pure,
		"bots.dispatch_kind_bytes":              pure,
		"bots.dispatch_kind_rules":              pure,
		"bots.dispatch_model_bytes":             pure,
		"bots.dispatch_rule_agents":             pure,
		"bots.shared_memory_entries":            pure,
		"bots.shared_memory_entry_bytes":        pure,
		"bots.shared_memory_opt_outs":           pure,
		"bots.shared_memory_total_bytes":        pure,
		"bots.shared_scope_projects":            pure,
		"bots.shared_settings_body_bytes":       pure,
		capacity.BotsMemorySearchResults:        pure,
		capacity.BotsSteerAnswer:                pure,
		capacity.BotsAutoSteer:                  pure,
		capacity.BotsRulesFileBytes:             pure,
		capacity.BotsSteerSettlements:           s.projectAssistantCountMeasure(steeringSettlementsUsed, "reserved native steer attempts and answers awaiting storage"),
		capacity.BotsSteerSettlementTime:        unobserved,
		capacity.BotsSteerSettlementRetries:     unobserved,
		capacity.BotsUnrecordedStartRetries:     unobserved,
		capacity.BotsGroupRounds:                pure,
		capacity.BotsGroupReplies:               pure,
		capacity.BotsGroupLateTurns:             pure,
		capacity.BotsGroupMemberWaitSeconds:     pure,
		"bots.decision_log_token_bytes":         pure,
		"bots.decision_trace_bytes":             pure,
		"bots.human_reactions":                  pure,
		"bots.reaction_emoji_bytes":             pure,
		capacity.BotsGroupHistoryLines:          pure,
		capacity.BotsGroupPeerLineChars:         pure,
		capacity.BotsManagerCreated:             unobserved,
	} {
		measures[key] = measure
	}
	return s.withCharterCapacityMeasures(measures)
}

// A rule is durable and the limit is per Bot. Read through the query-only pool
// so periodic diagnostics do not wait for the Bot writer.
func (s *capacityHTTP) botDispatchRulesMeasure() capacity.Reading {
	if s.Store == nil {
		return capacity.Unmeasured("Bot dispatch rule store unavailable")
	}
	db := s.Store.ProjectAssistantReader()
	var exists, used int64
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='project_assistant_dispatch_rules'`).Scan(&exists); err != nil {
		return capacity.Unmeasured("Bot dispatch rule table cannot be inspected")
	}
	if exists == 0 {
		return capacity.Reading{Known: true, Note: "optional Bot dispatch rule table is absent"}
	}
	if err := db.QueryRow(`SELECT coalesce(max(n),0) FROM (SELECT count(*) n FROM project_assistant_dispatch_rules GROUP BY machine,bot)`).Scan(&used); err != nil {
		return capacity.Unmeasured("Bot dispatch rules cannot be read")
	}
	return capacity.Reading{Known: true, Used: used, Note: "largest saved dispatch permission rule count per Bot"}
}

func steeringSettlementsUsed(usage app.RuntimeUsage) int {
	return usage.SteeringSettlements
}

// boundReading reports a Bot bound's largest use since start and how many
// attempts past it were refused.
func boundReading(read func() pa.BoundUsage, note string) func() capacity.Reading {
	return func() capacity.Reading {
		u := read()
		return capacity.Reading{Known: true, Used: u.Largest, Counters: capacity.Counters{Refused: u.Refused}, Note: note}
	}
}
