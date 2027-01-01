# Capacity contract in this build

Generated directly from `internal/domain/capacity.Register()`; these are default bounds. A runtime override may only lower one, so a default bound is not available room. An Agent does not read capacity before acting: send the request and handle the typed refusal it answers. A `retry_after` is a capacity answer: wait that long, then send the same request; other codes are in `clawdline guide refusals`. `GET /v1/capacity` (a paired device) and `GET /v1/diagnostics` (the machine key) show live state to a person; an Agent's credential is refused there, and that refusal is not a reason to stop the work.

| Name | Default bound | Unit | At limit | Told through | Current deviation |
| --- | ---: | --- | --- | --- | --- |
| `antigravity.acp_call_seconds` | 45 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `antigravity.acp_frame_bytes` | 8388608 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.acp_trace_bytes` | 16777216 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `antigravity.acp_trace_connections` | 1 | `rows` | `refuse` | `diagnostics` | — |
| `antigravity.acp_trace_queue_bytes` | 16777216 | `bytes` | `refuse` | `diagnostics` | — |
| `antigravity.acp_trace_queue_records` | 64 | `rows` | `refuse` | `diagnostics` | — |
| `antigravity.acp_trace_records` | 8192 | `rows` | `evict_oldest` | `diagnostics` | — |
| `antigravity.acp_trace_seconds` | 86400 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `antigravity.acp_view_bytes` | 1048576 | `bytes` | `evict_oldest` | `diagnostics, sender` | — |
| `antigravity.active_tool_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.ancestry_rows` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.context_history` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.context_index_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.context_receipts` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.first_input_slots` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.history_connections` | 1 | `rows` | `refuse` | `diagnostics` | — |
| `antigravity.hook_config_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.hook_connections` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.hook_frame_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.hook_payload_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.hook_request_seconds` | 2 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `antigravity.hook_timeout_seconds` | 3 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `antigravity.launch_context_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.live_bindings` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.managed_launches` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.native_process_file_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.native_tty_entries` | 4096 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.observation_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.process_read_seconds` | 3 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `antigravity.queued_prompt_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `antigravity.queued_prompts` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.retention_seconds` | 86400 | `seconds` | `expire` | `diagnostics, sender` | — |
| `antigravity.saved_launches` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `antigravity.state_age_seconds` | 15 | `seconds` | `expire` | `diagnostics, sender` | — |
| `artifacts.drops` | 268435456 | `bytes` | `evict_oldest` | `diagnostics, log` | — |
| `artifacts.drops_young` | 1 | `rows` | `evict_oldest` | `diagnostics, notice, log` | — |
| `artifacts.image_bytes` | 67108864 | `bytes` | `evict_oldest` | `diagnostics, notice, log` | — |
| `artifacts.images` | 256 | `rows` | `evict_oldest` | `diagnostics, notice, log` | — |
| `artifacts.output_files` | 200 | `rows` | `refuse` | `diagnostics, sender` | — |
| `artifacts.output_index_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `artifacts.output_path_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `artifacts.output_sessions` | 256 | `rows` | `evict_oldest` | `diagnostics, log` | — |
| `artifacts.output_store_bytes` | 67108864 | `bytes` | `evict_oldest` | `diagnostics, log` | — |
| `artifacts.report_image_pixels` | 16777216 | `rows` | `refuse` | `diagnostics, sender` | — |
| `artifacts.report_image_side` | 8192 | `rows` | `refuse` | `diagnostics, sender` | — |
| `artifacts.report_total_image_pixels` | 67108864 | `rows` | `refuse` | `diagnostics, sender` | — |
| `artifacts.video_bytes` | 33554432 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `artifacts.video_chunk_bytes` | 524288 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `audit.security` | 8388608 | `bytes` | `rotate` | `diagnostics, notice, health` | — |
| `board.receipts` | 4096 | `rows` | `refuse` | `diagnostics, notice` | — |
| `bots.actors` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.adapter_install_seconds` | 300 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `bots.adapter_previous_versions_kept` | 1 | `rows` | `evict_oldest` | `diagnostics` | — |
| `bots.agent_rest_seconds` | 21600 | `seconds` | `expire` | `diagnostics` | — |
| `bots.archive_bytes` | 33554432 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.artifact_asset_cache_bytes` | 16777216 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `bots.artifact_bytes` | 5242880 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.artifact_deferred_asset_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.artifact_preview_edge_pixels` | 1200 | `pixels` | `coalesce` | `diagnostics` | — |
| `bots.artifact_title_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.assistant_frames` | 16 | `rows` | `refuse` | `diagnostics` | — |
| `bots.assistant_grants` | 64 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.assistant_receipts` | 64 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.attachment_bytes` | 12582912 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.auto_steer_ms` | 20000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `bots.automation_backlog` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.background_threads` | 6 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.background_waiting` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.carry_messages` | 12 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.carry_quote_bytes` | 2000 | `bytes` | `coalesce` | `diagnostics` | — |
| `bots.charter_body_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_conflict_sentence_bytes` | 2048 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_conflicts` | 50 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_conflicts_resolved` | 50 | `rows` | `evict_oldest` | `diagnostics` | — |
| `bots.charter_document_bytes` | 131072 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_playbook_bots` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_playbook_id_bytes` | 64 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_playbook_text_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_playbook_title_bytes` | 120 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_playbooks` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_projects` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_proposals` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_reason_bytes` | 500 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_request_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_text_bytes` | 32768 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_versions` | 200 | `rows` | `evict_oldest` | `diagnostics` | — |
| `bots.charter_workflow_id_bytes` | 40 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_workflow_note_bytes` | 300 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_workflow_states` | 40 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_workflow_title_bytes` | 80 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.charter_workflow_transitions` | 80 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.chat_gap_ms` | 3600000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.chat_initial_page_rows` | 20 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.cleanup_ms` | 5000 | `milliseconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.cleanup_retries` | 5 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.cleanup_retry_ms` | 1000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.cleanup_slow_retries` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.cleanup_slow_retry_ms` | 300000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.cloud_endpoints` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.cloud_frames` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.cloud_lease_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `bots.cloud_pending` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.cloud_receipts` | 64 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.cloud_refresh_seconds` | 20 | `seconds` | `expire` | `diagnostics` | — |
| `bots.completion_wake_retry_seconds` | 86400 | `seconds` | `coalesce` | `diagnostics, sender` | — |
| `bots.config_cache_entries` | 32 | `rows` | `evict_oldest` | `diagnostics` | — |
| `bots.config_cache_seconds` | 600 | `seconds` | `expire` | `diagnostics` | — |
| `bots.config_choices` | 100 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.config_options` | 100 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.config_probes` | 1 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.config_value_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.connector_credential_holds` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.connector_credentials` | 100 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.connector_notifications` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.connector_processes` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.connector_secret_targets` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.decision_answer_bytes` | 507904 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.decision_log_token_bytes` | 128 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.decision_offer_seconds` | 86400 | `seconds` | `expire` | `diagnostics, sender` | — |
| `bots.decision_offers` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.decision_question_bytes` | 2000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.decision_reply_bytes` | 500 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.decision_request_quote_bytes` | 1500 | `bytes` | `coalesce` | `diagnostics` | — |
| `bots.decision_suggested_replies` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.decision_trace_bytes` | 2048 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `bots.discovery_inbox_page_rows` | 20 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.discovery_page_rows` | 3 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.discovery_round_title_characters` | 40 | `characters` | `coalesce` | `diagnostics, sender` | — |
| `bots.dispatch_hint_bytes` | 300 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.dispatch_kind_bytes` | 64 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.dispatch_kind_rules` | 12 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.dispatch_model_bytes` | 64 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.dispatch_rule_agents` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.dispatch_rules` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.dispatched_strip_rows` | 5 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.dream_changes` | 10 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.dream_message_characters` | 4000 | `characters` | `coalesce` | `diagnostics` | — |
| `bots.dream_messages` | 40 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.dream_reply_characters` | 1000 | `characters` | `coalesce` | `diagnostics` | — |
| `bots.dream_runs` | 60 | `rows` | `evict_oldest` | `diagnostics` | — |
| `bots.ended_command_seconds` | 1800 | `seconds` | `expire` | `diagnostics` | — |
| `bots.error_kind_bytes` | 40 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.event_rows` | 256 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.exchange_excerpt_characters` | 1000 | `characters` | `coalesce` | `diagnostics, sender` | — |
| `bots.extensions` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.failure_detail_bytes` | 512 | `bytes` | `coalesce` | `diagnostics, sender` | — |
| `bots.fallback_agents` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.feature_probe_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.follow_up_chain` | 24 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.follow_up_pending` | 10 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.follow_up_seconds` | 2592000 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `bots.follow_up_title_characters` | 40 | `characters` | `refuse` | `diagnostics, sender` | — |
| `bots.follow_up_tokens` | 500 | `tokens` | `refuse` | `diagnostics, sender` | — |
| `bots.frame_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.group_description_runes` | 500 | `characters` | `refuse` | `diagnostics, sender` | — |
| `bots.group_history_lines` | 24 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.group_late_turns` | 3 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.group_member_wait_seconds` | 600 | `seconds` | `coalesce` | `diagnostics` | — |
| `bots.group_peer_line_chars` | 2000 | `characters` | `coalesce` | `diagnostics` | — |
| `bots.group_preview_avatars` | 4 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.group_replies` | 10 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.group_rounds` | 3 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.hook_backoff_seconds` | 60 | `seconds` | `refuse` | `diagnostics` | — |
| `bots.hook_enroll_bytes` | 524288 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.hook_event_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.hook_header_bytes` | 200 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.hook_hooks` | 1000 | `rows` | `refuse` | `diagnostics` | — |
| `bots.hook_http_seconds` | 10 | `seconds` | `refuse` | `diagnostics` | — |
| `bots.hook_id_bytes` | 100 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.hook_local_bytes` | 16384 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.hook_pending` | 1 | `rows` | `refuse` | `diagnostics` | — |
| `bots.hook_poll_seconds` | 5 | `seconds` | `refuse` | `diagnostics` | — |
| `bots.hook_response_bytes` | 131072 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.hook_revision` | 9007199254740991 | `rows` | `refuse` | `diagnostics` | — |
| `bots.human_reactions` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.inline_image_bytes` | 20971520 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.input_bytes` | 104857600 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.input_chunk_bytes` | 393216 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.instruction_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.library_prune_messages` | 500 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.library_prune_seconds` | 315360000 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `bots.login_probe_attempts` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.login_probe_backoff_milliseconds` | 400 | `milliseconds` | `refuse` | `diagnostics` | — |
| `bots.login_profiles` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.login_secret_targets` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.login_status_milliseconds` | 10000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.manager_approval_seconds` | 270 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `bots.manager_card_units` | 2000 | `characters` | `refuse` | `diagnostics, sender` | — |
| `bots.manager_created` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.manager_pending` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.mcp_write_ms` | 2000 | `milliseconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.memory_entries` | 256 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.memory_preview` | 128 | `characters` | `coalesce` | `diagnostics` | — |
| `bots.memory_search_results` | 30 | `rows` | `refuse` | `diagnostics` | — |
| `bots.message_bytes` | 32768 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.message_search_bot_hits` | 3 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.message_search_find_hits` | 200 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.message_search_query_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.message_search_rows` | 400 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.message_search_terms` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.name_runes` | 128 | `characters` | `refuse` | `diagnostics, sender` | — |
| `bots.network_grants` | 64 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.network_receipts` | 64 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.notify_detail_bytes` | 4000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.notify_summary_bytes` | 300 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.output_bytes` | 104857600 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.output_chunk_bytes` | 393216 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.owned_children` | 256 | `rows` | `disconnect` | `diagnostics, sender` | — |
| `bots.page_rows` | 100 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.peer_note_bytes` | 2000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.peer_notes_per_request` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.permission_action_bytes` | 32768 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.process_census_attempts` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `bots.process_census_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.reaction_emoji_bytes` | 32 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.read_view_cursor_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.refresh_ms` | 3000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.restart_attempts` | 1 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.review_hops` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.review_pending` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.review_per_sender` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.review_quote_bytes` | 96000 | `bytes` | `coalesce` | `diagnostics` | — |
| `bots.review_quote_rounds` | 4 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.review_reply_bytes` | 32000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.review_request_bytes` | 32000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.room_pictures` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.roster_check_ms` | 250 | `milliseconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.roster_client_rows` | 1000 | `rows` | `disconnect` | `diagnostics, sender` | — |
| `bots.roster_seconds` | 3600 | `seconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.roster_subs` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.roster_wakes` | 1 | `rows` | `coalesce` | `diagnostics` | — |
| `bots.routine_background_threads` | 2 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.routine_background_waiting` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_coalesced_count` | 1048576 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.routine_coalesced_event_bytes` | 131072 | `bytes` | `coalesce` | `diagnostics, sender` | — |
| `bots.routine_coalesced_events` | 9 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.routine_definitions` | 1000 | `rows` | `refuse` | `diagnostics, health, sender` | — |
| `bots.routine_delivery_id_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_event_filters` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_event_name_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_filter_key_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_filter_value_bytes` | 4000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_finished_runs` | 1000 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `bots.routine_github_event_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_hook_secret_bytes` | 32 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_instruction_bytes` | 32000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_interval_seconds` | 31536000 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_name_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_pending` | 1 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_preview_field_bytes` | 1024 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_progress_tokens` | 2000 | `tokens` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_retained_workers` | 30 | `rows` | `evict_oldest` | `diagnostics` | — |
| `bots.routine_retry_attempts` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_retry_delay_seconds` | 900 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_tick_ms` | 1000 | `milliseconds` | `coalesce` | `diagnostics` | — |
| `bots.routine_timeout_seconds` | 86400 | `seconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.routine_triggers` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_webhook_body_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.routine_webhook_interval_seconds` | 3600 | `seconds` | `coalesce` | `diagnostics, sender` | — |
| `bots.rpc_ms` | 120000 | `milliseconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.rpc_rows` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.rules_file_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.runtime_orphan_grace_seconds` | 3600 | `seconds` | `expire` | `diagnostics` | — |
| `bots.scratch_bytes` | 1073741824 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `bots.scratch_retention_seconds` | 604800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `bots.scratch_sweep_seconds` | 60 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `bots.send_body_bytes` | 25165824 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.server_caller_receipts` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.server_definitions` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.server_log_bytes` | 65536 | `bytes` | `evict_oldest` | `diagnostics, sender` | — |
| `bots.server_probe_readers` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.server_processes` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.server_spec_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.server_unconfirmed_notice_ms` | 30000 | `milliseconds` | `coalesce` | `diagnostics, sender` | — |
| `bots.settings_rebase_attempts` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.shared_memory_entries` | 20 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `bots.shared_memory_entry_bytes` | 1024 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.shared_memory_opt_outs` | 256 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.shared_memory_total_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.shared_scope_projects` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.shared_settings_body_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.skill_asset_files` | 256 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.stderr_bytes` | 65536 | `bytes` | `coalesce` | `diagnostics, sender` | — |
| `bots.steer_answer_ms` | 15000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.steer_settlement_ms` | 5000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `bots.steer_settlement_retries` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `bots.steer_settlements` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.survey_ms` | 50 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.tool_probe_bytes` | 4096 | `bytes` | `refuse` | `diagnostics` | — |
| `bots.tool_probe_ms` | 10000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.tower_floor_project_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.tower_floor_projects` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.tower_floors` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.tower_zone_shown` | 3 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `bots.turn_control_window_ms` | 600000 | `milliseconds` | `disconnect` | `diagnostics, sender` | — |
| `bots.unrecorded_start_retries` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.unscanned_census_gap_ms` | 10000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `bots.user_message_bytes` | 524288 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.work_continuations` | 3 | `rows` | `refuse` | `diagnostics, sender` | — |
| `bots.work_dispatcher_wait_seconds` | 86400 | `seconds` | `expire` | `diagnostics, sender` | — |
| `bots.work_message_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `bots.worker_idle_seconds` | 3600 | `seconds` | `expire` | `diagnostics, sender` | — |
| `browser.activity_picture_bytes` | 98304 | `bytes` | `refuse` | `diagnostics` | — |
| `browser.activity_picture_rows` | 40 | `rows` | `evict_oldest` | `diagnostics` | — |
| `browser.agent_tabs` | 5 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.audit_rows` | 2000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `browser.audit_text_characters` | 2000 | `characters` | `coalesce` | `diagnostics` | — |
| `browser.click_coordinate` | 16384 | `pixels` | `refuse` | `diagnostics, sender` | — |
| `browser.close_receipt_bytes` | 6291456 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.close_receipt_rows` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.command_arg_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.host_message_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.keyboard_pending_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.keyboard_pending_edits` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.open_tabs` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.pending_commands` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.profile_state_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.result_bytes` | 6291456 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.scoped_tabs` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.shot_retention_seconds` | 86400 | `seconds` | `expire` | `diagnostics` | — |
| `browser.stdin_text_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `browser.upload_preparations` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `browser.upload_retention_seconds` | 86400 | `seconds` | `expire` | `diagnostics` | — |
| `browser.viewport_height` | 2160 | `pixels` | `refuse` | `diagnostics, sender` | — |
| `browser.viewport_width` | 3840 | `pixels` | `refuse` | `diagnostics, sender` | — |
| `cache.assistant_quota` | 32 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `cache.background_agents` | 256 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `cache.claude_usage_refresh_seconds` | 900 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.claude_usage_reply_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `cache.claude_usage_request_seconds` | 10 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.git_not_repo` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `cache.git_not_repo_rows` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cache.image_thumbs` | 8388608 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `cache.model_catalog_models` | 64 | `rows` | `coalesce` | `diagnostics` | — |
| `cache.model_catalog_probe_seconds` | 90 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.model_catalog_refresh_seconds` | 600 | `seconds` | `expire` | `diagnostics` | — |
| `cache.model_catalog_retry_seconds` | 60 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.model_name_bytes` | 64 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cache.pinned_read` | 3 | `seconds` | `expire` | `diagnostics` | — |
| `cache.provider_quota` | 4 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cache.provider_quota_refresh_seconds` | 900 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.provider_quota_renew_seconds` | 30 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.provider_quota_request_seconds` | 10 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cache.provider_quota_response_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `cache.reclaim_summary` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `cache.session_activity` | 64 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `cache.session_execution_memo` | 4096 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cache.session_inventory` | 120 | `seconds` | `expire` | `diagnostics` | — |
| `cache.session_links` | 64 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `cache.session_project_keys` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cache.session_skills` | 64 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `cache.source_answer` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `cache.terminal_screens` | 64 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `cache.transcript_delta_bytes` | 8388608 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `cache.transcript_delta_pages` | 128 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cache.transcript_titles` | 256 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `callback.args` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `callback.command_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `callback.output_bytes` | 8388608 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `callback.per_machine` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `callback.per_root` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `callback.tail_bytes` | 8192 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `cloud.bot_follow_waiters` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.browser_invite_history` | 8 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.browser_invite_name_characters` | 64 | `characters` | `refuse` | `diagnostics` | — |
| `cloud.browser_invite_request_bytes` | 1024 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.browser_invites_live` | 3 | `rows` | `refuse` | `sender, diagnostics` | — |
| `cloud.content_key_epoch_record_bytes` | 4096 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.envelope_key_id` | 128 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.header_read_diagnostic_rows` | 24 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.header_read_diagnostic_seconds` | 3600 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.health_active_slots` | 128 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_capture_budget_seconds` | 2 | `seconds` | `refuse` | `diagnostics` | — |
| `cloud.health_capture_export_bytes` | 524288 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_capture_frames` | 64 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_capture_raw_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_captures_per_minute` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_investigation_bundle_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_investigation_read_seconds` | 5 | `seconds` | `disconnect` | `diagnostics` | — |
| `cloud.health_investigation_report_bytes` | 2048 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_investigation_report_refs` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_journal_bytes` | 4194304 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_journal_rows` | 4096 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_owner_incidents` | 32 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_pending_transitions` | 256 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_query_bytes` | 1048576 | `bytes` | `evict_oldest` | `diagnostics, sender` | — |
| `cloud.health_query_rows` | 200 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `cloud.health_record_bytes` | 1024 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_reserved_slots` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_attempt_seconds` | 10 | `seconds` | `disconnect` | `diagnostics` | — |
| `cloud.health_sealed_attempts` | 4 | `rows` | `expire` | `diagnostics` | — |
| `cloud.health_sealed_ciphertext_bytes` | 262144 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_life_seconds` | 604800 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.health_sealed_queued_jobs` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_request_bytes` | 409600 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_response_bytes` | 16384 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_revisions` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_snapshot_bytes` | 16384 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_snapshot_coverage` | 32 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_snapshot_field_chars` | 512 | `characters` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_snapshot_frames` | 24 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_snapshot_sources` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_store_attachments` | 16 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_sealed_store_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_store_bytes` | 104857600 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_store_dir_entries` | 4096 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_store_frame_bytes` | 4096 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_store_lost_ranges` | 64 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_store_queue_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_store_queue_rows` | 1024 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_store_readers` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.health_store_seconds` | 604800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_store_segment_bytes` | 8388608 | `bytes` | `rotate` | `diagnostics` | — |
| `cloud.health_store_segments` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_upload_attempt_seconds` | 10 | `seconds` | `disconnect` | `diagnostics` | — |
| `cloud.health_upload_attempts` | 6 | `rows` | `expire` | `diagnostics` | — |
| `cloud.health_upload_batch_bytes` | 32768 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_upload_batch_events` | 100 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_upload_hourly_bytes` | 983040 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_upload_hourly_requests` | 120 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.health_upload_receipts` | 16 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.health_upload_response_bytes` | 16384 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_upload_retry_after_seconds` | 3600 | `seconds` | `coalesce` | `diagnostics` | — |
| `cloud.health_upload_retry_seconds` | 3600 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.health_upload_state_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.health_upload_step_pages` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.identity_pairing_decision_bytes` | 1024 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.identity_pairing_poll_attempts` | 600 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.identity_pairing_run_seconds` | 660 | `seconds` | `disconnect` | `diagnostics` | — |
| `cloud.lane_refusals` | 16 | `rows` | `refuse` | `diagnostics, log` | — |
| `cloud.line_open_retry_first_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.line_open_retry_max_seconds` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.peer_body_bytes` | 524288 | `bytes` | `refuse` | `diagnostics, notice, sender` | — |
| `cloud.peer_discovery_reply` | 1 | `rows` | `refuse` | `sender, diagnostics` | — |
| `cloud.peer_frame_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, log, sender` | — |
| `cloud.peer_grants` | 512 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `cloud.peer_inbox` | 512 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `cloud.peer_inbox_page` | 1 | `rows` | `refuse` | `diagnostics, log` | — |
| `cloud.peer_ingress` | 16 | `rows` | `refuse` | `diagnostics, log, sender` | — |
| `cloud.peer_outbox` | 512 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `cloud.peer_pairs` | 128 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `cloud.peer_terminal_retention_seconds` | 1209600 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.peer_tombstone_rows` | 16384 | `rows` | `expire` | `diagnostics` | — |
| `cloud.persona_display_cache` | 1 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.read_plaintext_bytes` | 8388608 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.read_queue` | 64 | `rows` | `refuse` | `diagnostics, log, sender` | — |
| `cloud.rekey_body` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.rekey_interval` | 2 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `cloud.rekey_lifetime` | 120 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.rekey_pending` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.relay_queue` | 64 | `rows` | `refuse` | `diagnostics, notice, cloud_status, log, sender` | — |
| `cloud.relay_roster_refresh_seconds` | 30 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.reload_stop_seconds` | 15 | `seconds` | `refuse` | `diagnostics, sender, log` | — |
| `cloud.roster_short_read_attempts` | 2 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.service_monitor_active_requests` | 512 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_alert_attempts` | 6 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_alert_lease_seconds` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_alert_targets` | 32 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_batch_bytes` | 32768 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_batches_per_hour` | 240 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_delete_rows` | 500 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_deployment_rows` | 100 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_fresh_seconds` | 90 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_history_points` | 289 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_host_command_seconds` | 1 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_minute_buckets` | 3 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_minute_retention_seconds` | 86400 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_outbox_rows` | 256 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_query_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_query_points` | 288 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_query_seconds` | 2 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_readers` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_retention_seconds` | 604800 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_routes` | 32 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_runtime_memory_bytes` | 134217728 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_runtime_tasks` | 32 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_sample_seconds` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_source_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_store_bytes` | 100663296 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_upload_attempts` | 3 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.service_monitor_upload_deadline_ms` | 2500 | `milliseconds` | `expire` | `diagnostics` | — |
| `cloud.service_monitor_wal_bytes` | 16777216 | `bytes` | `refuse` | `diagnostics` | — |
| `cloud.session_row_asks` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.session_row_id_bytes` | 256 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.session_row_volatile_seconds` | 15 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.spool` | 2000 | `rows` | `refuse` | `diagnostics, notice, log` | — |
| `cloud.spool_bytes` | 16777216 | `bytes` | `refuse` | `diagnostics, notice, log` | — |
| `cloud.spool_channel_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics, notice, log` | — |
| `cloud.spool_receipts` | 4096 | `rows` | `expire` | `diagnostics, log` | — |
| `cloud.spool_refusals` | 64 | `rows` | `refuse` | `diagnostics, log` | — |
| `cloud.task_list_reread_seconds` | 240 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.terminal_connections` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_direct_ack_seconds` | 3 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_direct_candidates` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_direct_chunk_seconds` | 2 | `seconds` | `disconnect` | `diagnostics, sender` | — |
| `cloud.terminal_direct_gather_seconds` | 3 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_direct_ice_recovery_seconds` | 25 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_direct_message_bytes` | 9437184 | `bytes` | `disconnect` | `diagnostics, sender` | — |
| `cloud.terminal_direct_negotiate_seconds` | 5 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_direct_offers_per_minute` | 6 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_direct_peers` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_direct_probe_seconds` | 1 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_direct_probe_unsettled_seconds` | 2 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_direct_sdp_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_early_frames` | 1 | `rows` | `coalesce` | `diagnostics` | — |
| `cloud.terminal_frame_heartbeat_seconds` | 3 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_history_capture_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_history_line_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_history_receipt_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_ingress` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_key_seconds` | 600 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_list_ingress` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_list_retries` | 1 | `rows` | `refuse` | `diagnostics` | — |
| `cloud.terminal_observation_rows` | 128 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.terminal_receipt_busy_retries` | 3 | `rows` | `disconnect` | `diagnostics, sender` | — |
| `cloud.terminal_receipt_busy_retry_seconds` | 2 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_receipt_seconds` | 15 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.terminal_receipts` | 512 | `rows` | `evict_oldest` | `diagnostics, log` | limits §4.2 has an idempotency row refuse new requests rather than evict inside its window. Decided 2026-10-07: refusing here refused every key of a key held down past 12.8 s (40 a second against 512 in 15 s), while the bound exists only for memory and the viewer never resends a request id itself (cloud-terminal-wire.md); the oldest receipt, the least likely to be asked for again, goes instead, counted as Evicted and logged as stage receipt_evicted. |
| `cloud.terminal_refusals` | 16 | `rows` | `refuse` | `diagnostics, log` | — |
| `cloud.terminal_request_bytes` | 6295552 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.terminal_revocation_retire_seconds` | 3 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_roster_deadline_seconds` | 2 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_roster_refresh_seconds` | 15 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_roster_retry_seconds` | 1 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_sweep_seconds` | 1 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_unconfirmed_seconds` | 15 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_unverified_retire_seconds` | 10 | `seconds` | `expire` | `diagnostics, sender` | — |
| `cloud.terminal_viewer_connections` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `cloud.viewer_events_batch_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `cloud.viewer_events_line_bytes` | 1024 | `bytes` | `coalesce` | `diagnostics, log` | — |
| `cloud.viewer_events_logged_rows` | 128 | `rows` | `coalesce` | `diagnostics, log` | — |
| `cloud.viewer_events_seen_batches` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `cloud.viewer_rekey_cooldown` | 120 | `seconds` | `expire` | `diagnostics` | — |
| `cloud.viewer_rekey_pending` | 1 | `rows` | `refuse` | `diagnostics` | — |
| `computer.allowlist_apps` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `computer.approval_wait_seconds` | 120 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `computer.audit_page_rows` | 200 | `rows` | `coalesce` | `diagnostics` | — |
| `computer.audit_row_bytes` | 4096 | `bytes` | `coalesce` | `diagnostics` | — |
| `computer.audit_rows` | 2000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `computer.call_seconds` | 55 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `computer.command_arg_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.driver_download_bytes` | 67108864 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.driver_extract_bytes` | 134217728 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.driver_line_bytes` | 12582912 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.driver_stderr_bytes` | 65536 | `bytes` | `coalesce` | `diagnostics` | — |
| `computer.holder_lapse_seconds` | 20 | `seconds` | `expire` | `diagnostics, sender` | — |
| `computer.lock_wait_seconds` | 30 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `computer.lock_waiters` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `computer.person_lease_seconds` | 120 | `seconds` | `expire` | `diagnostics, sender` | — |
| `computer.person_poll_milliseconds` | 1000 | `milliseconds` | `coalesce` | `diagnostics` | — |
| `computer.result_bytes` | 786432 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.settings_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.snapshot_bytes` | 524288 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.snapshot_dimension` | 1280 | `pixels` | `refuse` | `diagnostics, sender` | — |
| `computer.snapshot_elements` | 2000 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `computer.stdin_text_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `computer.target_snapshots` | 64 | `rows` | `evict_oldest` | `diagnostics` | — |
| `computer.target_windows` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.assistant_facts_read_milliseconds` | 15000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `console.bot_chat_pushed_fallback_milliseconds` | 15000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `console.bot_project_catalog_retry_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.carrier_receive_bytes` | 33554432 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `console.carrier_receive_rows` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `console.chat_offline_notice_grace_milliseconds` | 6000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.closed_session_receipts` | 512 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.community_share_fetch_seconds` | 3 | `seconds` | `expire` | `diagnostics` | — |
| `console.community_share_response_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `console.community_share_text_characters` | 160 | `rows` | `refuse` | `diagnostics` | — |
| `console.copilot_fresh_recap_seconds` | 300 | `seconds` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_help_section_characters` | 2500 | `characters` | `coalesce` | `diagnostics` | — |
| `console.copilot_help_sections` | 3 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_idle_fallback_seconds` | 3600 | `seconds` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_kept_recap_seconds` | 1800 | `seconds` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_list_transcript_reads` | 6 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_live_append_tokens` | 400 | `tokens` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_live_close_wait_milliseconds` | 5000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_live_note_characters` | 400 | `characters` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_live_opening_wait_milliseconds` | 60000 | `milliseconds` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_live_update_characters` | 150 | `characters` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_orb_frames_per_second` | 30 | `rows` | `coalesce` | `diagnostics` | — |
| `console.copilot_orb_pixel_ratio` | 2 | `multipliers` | `coalesce` | `diagnostics` | — |
| `console.copilot_recap_pages` | 5 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_recent_idle_seconds` | 1800 | `seconds` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_recent_replies` | 5 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_reply_characters` | 8000 | `characters` | `coalesce` | `sender, diagnostics` | — |
| `console.copilot_screen_reads` | 8 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_session_report_batch` | 2 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_session_report_refs` | 24 | `rows` | `evict_oldest` | `sender, diagnostics` | — |
| `console.copilot_session_report_sessions` | 24 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_smart_rename_sessions` | 6 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.copilot_update_marks` | 100 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.copilot_update_pages` | 3 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.direct_history_hours` | 24 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.direct_history_machines` | 32 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.execution_recovery_attempts` | 1 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.fleet_retry_ceiling_milliseconds` | 30000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `console.fleet_retry_first_milliseconds` | 1000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `console.health_live_seconds` | 90 | `seconds` | `expire` | `diagnostics` | — |
| `console.health_ui_body_bytes` | 1572864 | `bytes` | `refuse` | `diagnostics` | — |
| `console.health_ui_budget_seconds` | 12 | `seconds` | `expire` | `diagnostics` | — |
| `console.health_ui_event_pages` | 5 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_export_bytes` | 524288 | `bytes` | `refuse` | `diagnostics` | — |
| `console.health_ui_id_characters` | 64 | `characters` | `refuse` | `diagnostics` | — |
| `console.health_ui_incident_export_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `console.health_ui_incident_pages` | 5 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_incident_rows` | 50 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_incident_window_seconds` | 604800 | `seconds` | `expire` | `diagnostics` | — |
| `console.health_ui_investigation_refs` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_investigations` | 5 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_page_rows` | 200 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_parallel_reads` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_probe_claims` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_probe_hosts` | 204 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_probe_targets` | 64 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_queued_reads` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_reads_per_load` | 3 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_refresh_seconds` | 15 | `seconds` | `expire` | `diagnostics` | — |
| `console.health_ui_request_seconds` | 6 | `seconds` | `expire` | `diagnostics` | — |
| `console.health_ui_retry_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.health_ui_trend_lanes` | 12 | `rows` | `refuse` | `diagnostics` | — |
| `console.health_ui_trend_signals` | 20 | `rows` | `refuse` | `diagnostics` | — |
| `console.held_read_lost_milliseconds` | 180000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.local_bot_read_timeout` | 15 | `seconds` | `expire` | `sender, diagnostics` | — |
| `console.local_fleet_stream_frames` | 2 | `rows` | `coalesce` | `diagnostics` | — |
| `console.local_fleet_stream_lease` | 1 | `rows` | `refuse` | `diagnostics` | — |
| `console.local_performance_body_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics` | — |
| `console.local_performance_inflight` | 512 | `rows` | `refuse` | `diagnostics` | — |
| `console.local_performance_points` | 168 | `rows` | `refuse` | `diagnostics` | — |
| `console.local_performance_refresh_ms` | 30000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.local_performance_routes` | 129 | `rows` | `refuse` | `diagnostics` | — |
| `console.local_performance_slow_rows` | 200 | `rows` | `refuse` | `diagnostics` | — |
| `console.local_performance_timeout_ms` | 6000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.machine_list_poll_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.native_pairing_save_seconds` | 15 | `seconds` | `expire` | `sender, diagnostics` | — |
| `console.next_messages` | 20 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.opened_row_quiet_seconds` | 8 | `seconds` | `expire` | `diagnostics` | — |
| `console.opened_row_restate_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.ops_resolving_poll_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.owner_retention_poll_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.owner_retention_request_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.persona_retry_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.pinned_list_read_timeout_seconds` | 10 | `seconds` | `expire` | `diagnostics` | — |
| `console.public_analytics_activems` | 1800000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.public_analytics_countries` | 250 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.public_analytics_days` | 90 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.public_analytics_hours` | 2160 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.public_analytics_page` | 10000 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.public_analytics_path` | 300 | `characters` | `refuse` | `sender, diagnostics` | — |
| `console.public_analytics_readms` | 10000 | `milliseconds` | `expire` | `sender, diagnostics` | — |
| `console.public_analytics_rows` | 20 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.quota_last_reading_age_seconds` | 86400 | `seconds` | `expire` | `diagnostics` | — |
| `console.quota_last_reading_machines` | 8 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.quota_read_wait_milliseconds` | 20000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.reads_out_per_target` | 1 | `rows` | `coalesce` | `diagnostics` | — |
| `console.relay_feature_wait_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.relay_transcript_expect_reask_seconds` | 4 | `seconds` | `expire` | `diagnostics` | — |
| `console.schedule_read_wait_milliseconds` | 20000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.schedule_retry_ceiling_milliseconds` | 60000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.schedule_retry_first_milliseconds` | 5000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.service_performance_alerts` | 30 | `rows` | `refuse` | `diagnostics` | — |
| `console.service_performance_body_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `console.service_performance_deployments` | 100 | `rows` | `refuse` | `diagnostics` | — |
| `console.service_performance_points` | 1440 | `rows` | `refuse` | `diagnostics` | — |
| `console.service_performance_refresh_ms` | 30000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.service_performance_routes` | 32 | `rows` | `refuse` | `diagnostics` | — |
| `console.service_performance_timeout_ms` | 6000 | `milliseconds` | `expire` | `diagnostics` | — |
| `console.session_notes_safety_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.started_session_follow_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.started_session_reads` | 12 | `rows` | `refuse` | `diagnostics` | — |
| `console.started_session_retry_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.status_gap_retry_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.status_marker_recovery_wait_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.status_marker_retry_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.support_image_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `console.support_image_count` | 5 | `rows` | `refuse` | `diagnostics` | — |
| `console.support_image_edge` | 2048 | `rows` | `refuse` | `diagnostics` | — |
| `console.support_image_source_bytes` | 10485760 | `bytes` | `refuse` | `diagnostics` | — |
| `console.support_image_upload_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.support_refresh_seconds` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `console.support_request_seconds` | 15 | `seconds` | `expire` | `diagnostics` | — |
| `console.support_title_characters` | 160 | `rows` | `refuse` | `diagnostics` | — |
| `console.thread_progress_recent_steps` | 3 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `console.thread_progress_stuck_seconds` | 300 | `seconds` | `expire` | `diagnostics, sender` | — |
| `console.transcript_backoff_seconds` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `console.transcript_fill_pages` | 32 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.transcript_fling_gap_milliseconds` | 120 | `milliseconds` | `refuse` | `diagnostics` | — |
| `console.transcript_fling_hold_milliseconds` | 3000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `console.transcript_follow_fast_seconds` | 10 | `seconds` | `expire` | `diagnostics` | — |
| `console.transcript_follow_later_seconds` | 4 | `seconds` | `expire` | `diagnostics` | — |
| `console.transcript_follow_seconds` | 90 | `seconds` | `expire` | `diagnostics` | — |
| `console.transcript_merged_rows` | 1000 | `rows` | `expire` | `diagnostics` | — |
| `console.transcript_quiet_failures` | 3 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.transcript_quiet_milliseconds` | 12000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.transcript_revision_restarts` | 1 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.transcript_safety_seconds` | 30 | `seconds` | `expire` | `diagnostics` | — |
| `console.transcript_slow_milliseconds` | 4000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.video_preview_bytes` | 4194304 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.video_preview_frames` | 4 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.video_preview_milliseconds` | 30000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.video_preview_reads` | 1 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.video_preview_side` | 640 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_archive_bytes` | 33554432 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_catalog_bytes` | 1048576 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_catalog_entries` | 256 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_cover_side` | 256 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_expanded_bytes` | 33554432 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_files` | 2 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_kaiju_news_rows` | 3 | `rows` | `coalesce` | `sender, diagnostics` | — |
| `console.view_plugin_manifest_bytes` | 8192 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_message_bytes` | 1048576 | `bytes` | `disconnect` | `sender, diagnostics` | — |
| `console.view_plugin_packages` | 8 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_pending` | 16 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_request_milliseconds` | 10000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_requests_per_second` | 32 | `rows` | `disconnect` | `sender, diagnostics` | — |
| `console.view_plugin_sessions` | 256 | `rows` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_text_characters` | 256 | `characters` | `refuse` | `sender, diagnostics` | — |
| `console.view_plugin_update_milliseconds` | 60000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.viewer_health_attempts` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `console.viewer_health_backoff_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.viewer_health_batch_rows` | 50 | `rows` | `refuse` | `diagnostics` | — |
| `console.viewer_health_body_bytes` | 16384 | `bytes` | `refuse` | `diagnostics` | — |
| `console.viewer_health_buffer_rows` | 200 | `rows` | `evict_oldest` | `diagnostics` | — |
| `console.viewer_health_coalesce_seconds` | 5 | `seconds` | `expire` | `diagnostics` | — |
| `console.viewer_health_count_rows` | 1000000 | `rows` | `coalesce` | `diagnostics` | — |
| `console.viewer_health_elapsed_seconds` | 3600 | `seconds` | `coalesce` | `diagnostics` | — |
| `console.viewer_health_hourly_bytes` | 262144 | `bytes` | `refuse` | `diagnostics` | — |
| `console.viewer_health_hourly_requests` | 60 | `rows` | `refuse` | `diagnostics` | — |
| `console.viewer_health_request_seconds` | 10 | `seconds` | `expire` | `diagnostics` | — |
| `console.viewer_health_retry_after_seconds` | 3600 | `seconds` | `expire` | `diagnostics` | — |
| `console.viewer_health_send_every_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `console.voice_prepare_milliseconds` | 15000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.voice_read_milliseconds` | 120000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.voice_recording_bytes` | 16777216 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.voice_stop_milliseconds` | 5000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.whisper_preview_body_bytes` | 129024 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `console.whisper_preview_milliseconds` | 5000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `console.whisper_preview_pcm_bytes` | 96000 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `coordinator.aliases` | 32 | `rows` | `evict_oldest` | `diagnostics` | — |
| `coordinator.bind_attempts` | 6 | `rows` | `refuse` | `diagnostics, sender` | — |
| `decisions.open` | 256 | `rows` | `refuse` | `diagnostics, sender` | — |
| `deploy.health_seconds` | 30 | `seconds` | `refuse` | `diagnostics` | — |
| `devices.list` | 512 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `diagnostics.api_active` | 512 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.api_catchup` | 2 | `seconds` | `refuse` | `diagnostics` | — |
| `diagnostics.api_hours` | 169 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.api_minutes` | 61 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.api_query_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.api_query_seconds` | 2 | `seconds` | `refuse` | `diagnostics` | — |
| `diagnostics.api_queue` | 1024 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.api_readers` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.api_retention` | 608400 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.api_route_bytes` | 256 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.api_routes` | 128 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.api_slow_detail_bytes` | 160 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.api_slow_rows` | 200 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.api_snapshot` | 33554432 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.api_store` | 67108864 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.bot_shell_cache_rows` | 1 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.bot_shell_cache_seconds` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `diagnostics.bot_shell_fish_config_entries` | 128 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.bot_shell_probe_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.bot_shell_probe_milliseconds` | 2000 | `milliseconds` | `expire` | `diagnostics` | — |
| `diagnostics.doctor_checks` | 1 | `rows` | `refuse` | `diagnostics, sender` | — |
| `diagnostics.doctor_description_characters` | 500 | `rows` | `refuse` | `diagnostics, sender` | — |
| `diagnostics.doctor_history_bytes` | 32768 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `diagnostics.doctor_history_rows` | 24 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `diagnostics.doctor_history_seconds` | 259200 | `seconds` | `evict_oldest` | `diagnostics, sender` | — |
| `diagnostics.doctor_report_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `diagnostics.doctor_version_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `diagnostics.doctor_version_seconds` | 3 | `seconds` | `expire` | `diagnostics, sender` | — |
| `diagnostics.refusal_bucket_rows` | 50000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.refusal_field_bytes` | 128 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_hours` | 721 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.refusal_query_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_query_rows` | 200 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_query_seconds` | 2 | `seconds` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_queue` | 1024 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_readers` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_recent_rows` | 2000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.refusal_retention` | 2595600 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.refusal_store` | 33554432 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.refusal_target_bytes` | 256 | `bytes` | `refuse` | `diagnostics` | — |
| `diagnostics.report_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `diagnostics.reports_total_bytes` | 268435456 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.route_latency_samples` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `diagnostics.route_stat_keys` | 512 | `rows` | `coalesce` | `diagnostics` | — |
| `dispatch.also_work_ids` | 7 | `rows` | `refuse` | `diagnostics, sender` | — |
| `dispatch.brief_enter_presses` | 3 | `rows` | `refuse` | `diagnostics, notice` | — |
| `dispatch.brief_held_grace_seconds` | 60 | `seconds` | `evict_oldest` | `diagnostics, notice` | — |
| `epic.child_items` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `handoff.pack_bytes` | 33554432 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `handoff.package_retention_seconds` | 86400 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `handoff.package_sweep_rows` | 64 | `rows` | `coalesce` | `diagnostics` | — |
| `handoff.patch_bytes` | 8388608 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `handoff.worktrees` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `icons.request_bytes` | 98304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `icons.saved` | 512 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `icons.side` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `intent.cloud_wait_seconds` | 130 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `intent.planner_queue` | 2 | `rows` | `refuse` | `diagnostics, sender` | — |
| `intent.planner_seconds` | 30 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `intent.request_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `intent.stderr_bytes` | 4096 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `iterm.osascript_kinds` | 32 | `rows` | `coalesce` | `diagnostics, log` | — |
| `iterm.stall_cooldown_seconds` | 1800 | `seconds` | `refuse` | `diagnostics, log` | — |
| `iterm.stall_diagnoses` | 20 | `rows` | `rotate` | `diagnostics, log` | — |
| `iterm.stall_failures` | 32 | `rows` | `evict_oldest` | `diagnostics, log` | — |
| `iterm.stall_said_bytes` | 512 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `iterm.stall_section_bytes` | 524288 | `bytes` | `refuse` | `diagnostics` | — |
| `iterm.stall_step_seconds` | 30 | `seconds` | `refuse` | `diagnostics` | — |
| `iterm.viewer_concurrent` | 1 | `rows` | `refuse` | `diagnostics, log` | — |
| `iterm.viewer_open_seconds` | 20 | `seconds` | `refuse` | `diagnostics, log` | — |
| `leases.queue` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `log.daemon` | 10485760 | `bytes` | `rotate` | `diagnostics, notice` | — |
| `log.service_bytes` | 10485760 | `bytes` | `rotate` | `diagnostics` | — |
| `memory.archive_entries` | 512 | `rows` | `refuse` | `diagnostics, health` | — |
| `memory.classification_bytes` | 256 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `memory.description_bytes` | 512 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `memory.dream_runs` | 30 | `rows` | `evict_oldest` | `diagnostics` | — |
| `memory.dream_state_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `memory.dream_suggestions` | 64 | `rows` | `refuse` | `diagnostics, health` | — |
| `memory.entries` | 1152 | `rows` | `refuse` | `diagnostics, sender, health, notice` | — |
| `memory.entry_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `memory.group_description_bytes` | 256 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `memory.groups` | 16 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `memory.name_bytes` | 64 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `naming.context_bytes` | 12288 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `naming.tail_entries` | 400 | `rows` | `evict_oldest` | `diagnostics` | — |
| `notification.rule_label_characters` | 80 | `characters` | `refuse` | `diagnostics, sender` | — |
| `notification.rule_wait_seconds` | 7200 | `seconds` | `evict_oldest` | `diagnostics, sender` | — |
| `notification.rules_rows` | 16 | `rows` | `refuse` | `diagnostics, health, sender` | — |
| `orchestrator.bot_decision_push_runes` | 120 | `characters` | `refuse` | `diagnostics, sender` | — |
| `orchestrator.bot_viewing_chats` | 256 | `rows` | `refuse` | `diagnostics` | — |
| `orchestrator.bot_viewing_hold_seconds` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `orchestrator.bot_viewing_seconds` | 45 | `seconds` | `expire` | `diagnostics` | — |
| `orchestrator.deferred_effect_retry_seconds` | 10 | `seconds` | `expire` | `diagnostics` | — |
| `orchestrator.delivery_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `orchestrator.delivery_commits` | 4096 | `rows` | `refuse` | `diagnostics, sender` | — |
| `orchestrator.opening_stuck_seconds` | 1800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `orchestrator.result_carries` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `personas.catalog` | 64 | `rows` | `refuse` | `diagnostics` | — |
| `personas.suggestion_context_bytes` | 16384 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `personas.text_bytes` | 8192 | `bytes` | `refuse` | `diagnostics` | — |
| `places.antigravity_history_bytes` | 67108864 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `places.antigravity_history_entries` | 512 | `rows` | `refuse` | `diagnostics, sender` | — |
| `places.antigravity_history_milliseconds` | 250 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `places.antigravity_history_title_characters` | 80 | `characters` | `refuse` | `diagnostics, sender` | — |
| `places.antigravity_probe_output_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `places.antigravity_probe_seconds` | 3 | `seconds` | `refuse` | `diagnostics` | — |
| `places.git_config_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `places.registered` | 512 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `places.repo_lookups` | 40 | `rows` | `evict_oldest` | `diagnostics` | — |
| `places.repo_readers` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `places.repo_wait_seconds` | 1 | `seconds` | `refuse` | `diagnostics` | — |
| `places.setup_age_seconds` | 60 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `places.setup_lookups` | 40 | `rows` | `evict_oldest` | `diagnostics` | — |
| `places.setup_readers` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `places.setup_wait_seconds` | 1 | `seconds` | `refuse` | `diagnostics` | — |
| `places.sign_in_check_age_seconds` | 300 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `planreview.blocking_listed` | 8 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `projectfiles.file_bytes` | 131072 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projectfiles.list` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projectfiles.scan_entries` | 1024 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projectfiles.skill_summary_runes` | 240 | `characters` | `evict_oldest` | `diagnostics, sender` | — |
| `projectfiles.tree_depth` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projectfiles.tree_path_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projectfiles.write_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.antigravity_consent_body_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.antigravity_consent_request_ms` | 15000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_body_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_jobs` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_log_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_poll_ms` | 1000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_raw_bytes` | 134217728 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_seconds` | 600 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_build_workers` | 1 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_links` | 900 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_nodes` | 300 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_query_body_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_query_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_query_seconds` | 15 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_reconcile_seconds` | 60 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_reply_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_request_ms` | 15000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_runtime_bytes` | 536870912 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_service_idle_seconds` | 600 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_service_roots` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_store_bytes` | 2147483648 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_text` | 120 | `characters` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_view_poll_ms` | 5000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `projects.codegraph_zoom` | 4 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.folder_query_runes` | 64 | `characters` | `refuse` | `diagnostics, sender` | — |
| `projects.folder_rows` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.folder_search_reads` | 200 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.folder_search_rows` | 50 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_collection_name_bytes` | 100 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_collections` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_entries` | 500 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_github_cache` | 64 | `rows` | `evict_oldest` | `diagnostics` | — |
| `projects.ops_github_probe_ms` | 3000 | `milliseconds` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_markdown_name_bytes` | 255 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_note_bytes` | 1000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_read_ids` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_title_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.ops_url_bytes` | 2048 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projects.workspace_metadata_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projectsync.clones` | 2 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projectsync.entry_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projectsync.file_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projectsync.manifest_projects` | 256 | `rows` | `refuse` | `diagnostics, sender` | — |
| `projectsync.mirrored` | 512 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `projectsync.path_bytes` | 512 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `projectsync.project_files` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `proposals.open` | 500 | `rows` | `refuse` | `diagnostics, sender` | — |
| `push.subscriptions` | 128 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `release.app_relist_seconds` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `release.app_swap_poll_seconds` | 2 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `release.apply_follow_seconds` | 1500 | `seconds` | `refuse` | `diagnostics` | — |
| `release.archive_entries` | 20000 | `rows` | `refuse` | `diagnostics` | — |
| `release.artifact_bytes` | 536870912 | `bytes` | `refuse` | `diagnostics` | — |
| `release.auto_apply_retry_seconds` | 300 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `release.backups_kept` | 2 | `rows` | `evict_oldest` | `diagnostics` | — |
| `release.boot_attempts` | 3 | `rows` | `refuse` | `diagnostics` | — |
| `release.bot_restart_wait_seconds` | 15 | `seconds` | `refuse` | `diagnostics` | — |
| `release.check_interval_seconds` | 21600 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `release.check_jitter_seconds` | 1800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `release.download_timeout_seconds` | 900 | `seconds` | `refuse` | `diagnostics` | — |
| `release.failed_versions` | 16 | `rows` | `evict_oldest` | `diagnostics` | — |
| `release.fetch_timeout_seconds` | 30 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `release.health_wait_seconds` | 60 | `seconds` | `refuse` | `diagnostics` | — |
| `release.list_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `release.lock_stale_seconds` | 1800 | `seconds` | `expire` | `diagnostics` | — |
| `release.manifest_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `release.metadata_concurrency` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `release.pending_deadline_seconds` | 600 | `seconds` | `refuse` | `diagnostics` | — |
| `release.previous_releases_kept` | 2 | `rows` | `evict_oldest` | `diagnostics` | — |
| `release.signature_bytes` | 16384 | `bytes` | `refuse` | `diagnostics` | — |
| `release.smoke_timeout_seconds` | 15 | `seconds` | `refuse` | `diagnostics` | — |
| `release.state_file_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `release.supervisor_runs` | 5 | `rows` | `refuse` | `diagnostics` | — |
| `release.unpacked_bytes` | 2147483648 | `bytes` | `refuse` | `diagnostics` | — |
| `resources.admission_measurement_attempts` | 2 | `rows` | `refuse` | `diagnostics, sender` | — |
| `resources.artifact_seconds` | 2592000 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `resources.cache_bytes` | 4294967296 | `bytes` | `evict_oldest` | `diagnostics, sender` | — |
| `resources.cache_total_bytes` | 17179869184 | `bytes` | `evict_oldest` | `diagnostics, notice` | — |
| `resources.cleanup_backoff_seconds` | 60 | `seconds` | `coalesce` | `diagnostics` | — |
| `resources.cleanup_batch_rows` | 8 | `rows` | `coalesce` | `diagnostics` | — |
| `resources.cleanup_item_seconds` | 120 | `seconds` | `refuse` | `diagnostics` | — |
| `resources.cleanup_plan_attempts` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `resources.disk_low_free_bytes` | 21474836480 | `bytes` | `coalesce` | `diagnostics, notice` | — |
| `resources.disk_reserve_bytes` | 2147483648 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `resources.disk_source_scan_files` | 2000000 | `rows` | `refuse` | `diagnostics` | — |
| `resources.legacy_other_sweep_rows` | 192 | `rows` | `coalesce` | `diagnostics` | — |
| `resources.legacy_scratch_sweep_rows` | 64 | `rows` | `coalesce` | `diagnostics` | — |
| `resources.legacy_sweep_interval_seconds` | 3600 | `seconds` | `coalesce` | `diagnostics` | — |
| `resources.log_seconds` | 604800 | `seconds` | `rotate` | `diagnostics, sender` | — |
| `resources.measurement_retry_seconds` | 5 | `seconds` | `coalesce` | `diagnostics, sender` | — |
| `resources.merged_branch_retention_seconds` | 604800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `resources.ownership_manifest_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics` | — |
| `resources.page_rows` | 64 | `rows` | `refuse` | `diagnostics, sender` | — |
| `resources.process_table_reads` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `resources.process_table_seconds` | 10 | `seconds` | `refuse` | `diagnostics` | — |
| `resources.ready_seconds` | 60 | `seconds` | `expire` | `diagnostics, sender` | — |
| `resources.review_scratch_seconds` | 7200 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `resources.root_cache_seconds` | 604800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `resources.root_worktree_retention_seconds` | 604800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `resources.scan_files` | 262144 | `rows` | `refuse` | `diagnostics, sender` | — |
| `resources.scratch_seconds` | 86400 | `seconds` | `evict_oldest` | `diagnostics, sender` | — |
| `resources.scratch_total_bytes` | 17179869184 | `bytes` | `evict_oldest` | `diagnostics, notice` | — |
| `resources.shared_go_build_protect_seconds` | 7200 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `resources.shared_go_build_scan_files` | 2000000 | `rows` | `coalesce` | `diagnostics` | — |
| `resources.storage_breakdown_category_seconds` | 5 | `seconds` | `coalesce` | `diagnostics` | — |
| `resources.storage_breakdown_debounce_seconds` | 10 | `seconds` | `coalesce` | `diagnostics` | — |
| `resources.storage_breakdown_refresh_seconds` | 1800 | `seconds` | `coalesce` | `diagnostics` | — |
| `run.claimed_items` | 5 | `rows` | `refuse` | `diagnostics, sender` | — |
| `run.created_items` | 5 | `rows` | `refuse` | `diagnostics, sender` | — |
| `run.decision_answer_age` | 86400 | `seconds` | `expire` | `diagnostics, sender` | — |
| `schedule.history_page_rows` | 10 | `rows` | `evict_oldest` | `diagnostics` | — |
| `schedule.run_transcript_head` | 65536 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `schedule.run_transcripts_probed` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `screens.capture_slots` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `session.close_scheduled` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `session.close_scheduled_per_terminal` | 1 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `session.close_scheduled_seconds` | 900 | `seconds` | `expire` | `diagnostics, log` | — |
| `session.codex_past_page` | 20 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `session.delivery_request_body_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.direct_todo_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `session.direct_todos` | 500 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `session.executions` | 4096 | `rows` | `refuse` | `diagnostics, health, sender, log` | — |
| `session.human_intervention_detail_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.human_intervention_document_bytes` | 2048 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.human_intervention_draft_bytes` | 2048 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.human_intervention_text_bytes` | 500 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.human_intervention_title_bytes` | 120 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.human_interventions_open` | 8 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `session.human_interventions_recent` | 5 | `rows` | `evict_oldest` | `diagnostics` | — |
| `session.human_interventions_total` | 2000 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `session.inline_tool_bytes` | 1200 | `bytes` | `evict_oldest` | `diagnostics, sender` | — |
| `session.message_board_archive_seconds` | 2592000 | `seconds` | `expire` | `diagnostics, sender` | — |
| `session.message_board_boards` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `session.message_board_key_bytes` | 128 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.message_board_members` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `session.message_board_name_bytes` | 120 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.message_board_page` | 24 | `rows` | `coalesce` | `diagnostics, sender` | — |
| `session.message_board_posts` | 512 | `rows` | `evict_oldest` | `diagnostics` | — |
| `session.message_board_text_bytes` | 4000 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.no_movement_seconds` | 1800 | `seconds` | `expire` | `diagnostics, sender` | — |
| `session.patch_detail_lines` | 18 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `session.prompt_suggestion_age_seconds` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `session.prompt_suggestion_context_bytes` | 4096 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `session.prompt_suggestion_run_seconds` | 12 | `seconds` | `refuse` | `diagnostics` | — |
| `session.prompt_suggestion_runs` | 2 | `rows` | `refuse` | `diagnostics` | — |
| `session.prompt_suggestion_text_runes` | 160 | `characters` | `refuse` | `diagnostics` | — |
| `session.prompt_suggestion_turns` | 64 | `rows` | `refuse` | `diagnostics` | — |
| `session.recap_characters` | 400 | `characters` | `coalesce` | `diagnostics` | — |
| `session.recap_detail_characters` | 1200 | `characters` | `coalesce` | `diagnostics` | — |
| `session.recap_fork_milliseconds` | 120000 | `milliseconds` | `refuse` | `diagnostics` | — |
| `session.recap_on_demand_forks` | 3 | `rows` | `refuse` | `sender, diagnostics` | — |
| `session.recap_rows` | 200 | `rows` | `evict_oldest` | `diagnostics` | — |
| `session.recap_wait_milliseconds` | 45000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `session.report_file_bytes` | 65536 | `bytes` | `refuse` | `diagnostics` | — |
| `session.report_file_name_bytes` | 128 | `bytes` | `refuse` | `diagnostics` | — |
| `session.report_files_per_report` | 8 | `rows` | `refuse` | `diagnostics` | — |
| `session.report_files_total_bytes` | 262144 | `bytes` | `refuse` | `diagnostics` | — |
| `session.report_open_todo_characters` | 120 | `characters` | `refuse` | `diagnostics, sender` | — |
| `session.report_open_todo_rows` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `session.root_reminder_stuck_seconds` | 900 | `seconds` | `expire` | `diagnostics` | — |
| `session.root_reminder_tail_bytes` | 1024 | `bytes` | `coalesce` | `diagnostics` | — |
| `session.rotation_bytes` | 52428800 | `bytes` | `none` | `diagnostics, sender` | Reminder only; the person chooses a milestone handoff and provider files remain untouched. |
| `session.rotation_idle_seconds` | 86400 | `seconds` | `none` | `diagnostics, sender` | Reminder only after delivery and known inactivity; no automatic launch or close. |
| `session.secret_handoff_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.secret_handoff_delivery_seconds` | 5 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `session.secret_handoff_pending` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `session.secret_handoff_seconds` | 900 | `seconds` | `expire` | `diagnostics, sender` | — |
| `session.title_age` | 7776000 | `seconds` | `evict_oldest` | `diagnostics, notice` | — |
| `session.title_characters` | 200 | `characters` | `refuse` | `diagnostics, sender` | — |
| `session.title_request_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `session.title_rows` | 200 | `rows` | `evict_oldest` | `diagnostics, notice` | — |
| `session.todo_batch_rows` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `session.tool_preview_bytes` | 1024 | `bytes` | `evict_oldest` | `diagnostics, sender` | — |
| `session.tool_preview_runes` | 240 | `characters` | `evict_oldest` | `diagnostics, sender` | — |
| `session.transcript_delta_rows` | 1000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `session.waiting_for` | 8 | `rows` | `evict_oldest` | `diagnostics` | — |
| `session.work_auto_close_attempts` | 1 | `rows` | `coalesce` | `diagnostics, log` | — |
| `session.work_auto_close_idle_seconds` | 120 | `seconds` | `expire` | `diagnostics` | — |
| `session.work_auto_close_sweep_seconds` | 60 | `seconds` | `expire` | `diagnostics, log` | — |
| `session.work_auto_close_view_lease_seconds` | 120 | `seconds` | `expire` | `diagnostics` | — |
| `session.work_auto_close_viewers` | 256 | `rows` | `refuse` | `diagnostics, log` | — |
| `session.worker_early_idle_seconds` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `sessions.activity_reads` | 64 | `rows` | `refuse` | `diagnostics` | — |
| `sessions.agent_rows` | 6 | `rows` | `evict_oldest` | `diagnostics` | — |
| `sessions.archive_restore_batch` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `sessions.archive_rows` | 500 | `rows` | `evict_oldest` | `diagnostics` | — |
| `sessions.claude_remote_request_seconds` | 10 | `seconds` | `evict_oldest` | `diagnostics, sender` | — |
| `sessions.claude_remote_response_bytes` | 8388608 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `sessions.launch_hold_rows` | 64 | `rows` | `evict_oldest` | `diagnostics` | — |
| `sessions.launch_hold_seconds` | 20 | `seconds` | `evict_oldest` | `diagnostics, sender` | — |
| `sessions.live_context_read_bytes` | 524288 | `bytes` | `refuse` | `diagnostics` | — |
| `sessions.live_context_refresh_seconds` | 15 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `sessions.live_context_rows` | 256 | `rows` | `evict_oldest` | `diagnostics` | — |
| `sessions.rc_close_poll_ms` | 100 | `milliseconds` | `evict_oldest` | `diagnostics` | — |
| `sessions.rc_permission_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `sessions.restore_batch` | 20 | `rows` | `refuse` | `diagnostics, sender` | — |
| `sessions.restore_boots` | 2 | `rows` | `evict_oldest` | `diagnostics` | — |
| `sessions.restore_grace` | 180 | `seconds` | `expire` | `diagnostics` | — |
| `sessions.restore_heartbeat` | 60 | `seconds` | `expire` | `diagnostics` | — |
| `sessions.restore_rows` | 200 | `rows` | `evict_oldest` | `diagnostics` | — |
| `sessions.restore_seen_age` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `sessions.shell_output_bytes` | 1048576 | `bytes` | `evict_oldest` | `diagnostics` | — |
| `settings.request_body_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `snippets.scope` | 50 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `snippets.total` | 100 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `squad.body_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squad.builtin_role_skills` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `squad.console_active_skill_bytes` | 524288 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squad.entities` | 1024 | `rows` | `refuse` | `diagnostics, health, sender` | — |
| `squad.event_body_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squad.event_conversations` | 50 | `rows` | `refuse` | `diagnostics, sender` | — |
| `squad.event_conversations_bytes` | 6449 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squad.event_id_bytes` | 128 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squad.event_page_rows` | 100 | `rows` | `refuse` | `diagnostics, sender` | — |
| `squad.launch_skill_when_runes` | 240 | `characters` | `evict_oldest` | `diagnostics, sender` | — |
| `squad.place_lookup` | 1024 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `squad.receipts` | 10000 | `rows` | `refuse` | `diagnostics, sender` | — |
| `squad.recovery_page_rows` | 256 | `rows` | `refuse` | `diagnostics` | — |
| `squad.request_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squad.settings_rows` | 10000 | `rows` | `refuse` | `diagnostics, health, sender` | — |
| `squad.skill_source_summary_runes` | 240 | `characters` | `evict_oldest` | `diagnostics, sender` | — |
| `squad.snapshot_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `squad.snapshot_conversations` | 50 | `rows` | `refuse` | `diagnostics, sender` | — |
| `squad.snapshot_conversations_bytes` | 6449 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.archive_bytes` | 524288 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.entries` | 128 | `rows` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.expanded_bytes` | 4194304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.expansion_ratio` | 64 | `multipliers` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.file_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.manifest_bytes` | 131072 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.preview_age` | 900 | `seconds` | `expire` | `diagnostics, sender` | — |
| `squadpackage.preview_rows` | 1024 | `rows` | `refuse` | `diagnostics, sender` | — |
| `squadpackage.request_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `sse.screen_pending` | 64 | `rows` | `disconnect` | `diagnostics, notice` | — |
| `store.antigravity_consent_identity_bytes` | 128 | `bytes` | `refuse` | `diagnostics` | — |
| `store.antigravity_consent_root_bytes` | 4096 | `bytes` | `refuse` | `diagnostics` | — |
| `store.antigravity_project_consents` | 1024 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `store.bot_process_open_seconds` | 15 | `seconds` | `coalesce` | `diagnostics` | — |
| `store.bot_process_prune_batch` | 5000 | `rows` | `coalesce` | `diagnostics` | — |
| `store.bot_process_vacuum_free_bytes` | 67108864 | `bytes` | `coalesce` | `diagnostics` | — |
| `store.broker_notice_acked_seconds` | 2592000 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `store.db` | 1073741824 | `bytes` | `none` | `diagnostics, notice, health` | limits §7.1: C1 only measures this row. Its class refuses new writes at the limit (limits §4.4 step 5, 507 storage_exhausted); nothing refuses yet, and ok:false on /v1/health is the only effect of full. |
| `store.done_effect_retention_seconds` | 604800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `store.events` | 150000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `store.read_connections` | 4 | `rows` | `refuse` | `diagnostics` | — |
| `store.receipt_tombstone_retention_seconds` | 604800 | `seconds` | `expire` | `diagnostics` | — |
| `store.receipts` | 4096 | `rows` | `refuse` | `diagnostics, notice` | — |
| `store.retention_prune_batch_rows` | 500 | `rows` | `evict_oldest` | `diagnostics` | — |
| `store.usage_transcript_compact_seconds` | 2592000 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `store.workflow_failed_seconds` | 5184000 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `terminal.body_bytes` | 6295552 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `terminal.count` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `terminal.history_lines` | 2000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `terminal.input_bytes` | 4096 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `terminal.lane` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `terminal.launch_line_bytes` | 512 | `bytes` | `refuse` | `diagnostics` | — |
| `terminal.launch_scripts` | 64 | `rows` | `evict_oldest` | `diagnostics` | — |
| `terminal.lease_seconds` | 30 | `seconds` | `expire` | `diagnostics, sender` | — |
| `terminal.paste_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `terminal.streams` | 16 | `rows` | `refuse` | `diagnostics, sender` | — |
| `terminal.viewers` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `terminal.warm_shell_seconds` | 1800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `terminal.warm_shells` | 3 | `rows` | `evict_oldest` | `diagnostics` | — |
| `tools.project_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `tools.projects` | 100 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `tools.request_bytes` | 131072 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `tools.request_key_bytes` | 200 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `update.apply_body_bytes` | 4096 | `bytes` | `refuse` | `diagnostics` | — |
| `update.build_body_bytes` | 4096 | `bytes` | `refuse` | `diagnostics` | — |
| `update.fetch_timeout_seconds` | 10 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `update.refresh_seconds` | 1800 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `usage.daily_days` | 57 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `usage.daily_rows` | 50000 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `usage.overview_tasks` | 10000 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `usage.work_cursor_queue` | 1024 | `rows` | `refuse` | `diagnostics, log` | — |
| `usage.work_cursor_rows` | 50000 | `rows` | `evict_oldest` | `diagnostics` | — |
| `usage.work_units_per_answer` | 500 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `voice.copilot_briefing_characters` | 2500 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_briefing_input_characters` | 60000 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_briefing_reply_characters` | 1500 | `characters` | `coalesce` | `diagnostics` | — |
| `voice.copilot_briefing_timeout_milliseconds` | 90000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_decision_body_bytes` | 65536 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_decision_said_characters` | 1000 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_decision_sessions` | 200 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_decision_timeout_milliseconds` | 8000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_extra_instructions_characters` | 2000 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_journal_body_bytes` | 65536 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_journal_entries` | 200 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_journal_seconds` | 1209600 | `seconds` | `evict_oldest` | `diagnostics` | — |
| `voice.copilot_journal_text_characters` | 4000 | `characters` | `coalesce` | `diagnostics` | — |
| `voice.copilot_key_bytes` | 400 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_live_body_bytes` | 61440 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_live_instructions_bytes` | 24576 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_live_offer_bytes` | 32768 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_recap_body_bytes` | 4096 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_recap_characters` | 2500 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.copilot_recap_input_characters` | 60000 | `characters` | `coalesce` | `sender, diagnostics` | — |
| `voice.copilot_recap_line_characters` | 1200 | `characters` | `coalesce` | `diagnostics` | — |
| `voice.copilot_recap_pages` | 40 | `rows` | `coalesce` | `sender, diagnostics` | — |
| `voice.copilot_recap_timeout_milliseconds` | 25000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `voice.github_change_characters` | 240 | `characters` | `coalesce` | `sender, diagnostics` | — |
| `voice.github_change_rows` | 50 | `rows` | `coalesce` | `sender, diagnostics` | — |
| `voice.github_read_seconds` | 12 | `seconds` | `refuse` | `sender, diagnostics` | — |
| `voice.github_response_bytes` | 4194304 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.model_download_bytes` | 574041195 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `voice.polish_characters` | 4000 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.polish_terms` | 240 | `rows` | `refuse` | `diagnostics` | — |
| `voice.polish_timeout_milliseconds` | 15000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `voice.question_concurrent` | 2 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.question_context_seconds` | 300 | `seconds` | `evict_oldest` | `sender, diagnostics` | — |
| `voice.question_contexts` | 16 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.question_input_characters` | 40000 | `characters` | `coalesce` | `sender, diagnostics` | — |
| `voice.question_output_tokens` | 1400 | `tokens` | `refuse` | `sender, diagnostics` | — |
| `voice.question_pages` | 5 | `rows` | `coalesce` | `sender, diagnostics` | — |
| `voice.question_replies` | 5 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.vocabulary_project_terms` | 40 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.vocabulary_term_characters` | 64 | `characters` | `refuse` | `sender, diagnostics` | — |
| `voice.vocabulary_terms` | 200 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.work_auto_continue` | 8 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.work_execution_milliseconds` | 120000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `voice.work_heartbeat_milliseconds` | 30000 | `milliseconds` | `coalesce` | `diagnostics` | — |
| `voice.work_lease_seconds` | 90 | `seconds` | `refuse` | `sender, diagnostics` | — |
| `voice.work_parallel_reads` | 2 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.work_plan_inputs` | 8 | `rows` | `coalesce` | `sender, diagnostics` | — |
| `voice.work_plan_rounds` | 4 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.work_poll_milliseconds` | 1000 | `milliseconds` | `coalesce` | `diagnostics` | — |
| `voice.work_progress` | 8 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.work_records` | 256 | `rows` | `refuse` | `sender, diagnostics` | — |
| `voice.work_request_bytes` | 65536 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.work_request_milliseconds` | 10000 | `milliseconds` | `refuse` | `sender, diagnostics` | — |
| `voice.work_state_bytes` | 2097152 | `bytes` | `refuse` | `sender, diagnostics` | — |
| `voice.work_text_characters` | 4000 | `characters` | `refuse` | `sender, diagnostics` | — |
| `waits.open` | 256 | `rows` | `refuse` | `diagnostics, sender` | — |
| `work.assignments` | 4000 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `work.card_description_runes` | 200 | `characters` | `evict_oldest` | `diagnostics, sender` | — |
| `work.completion_reason_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.digests` | 800 | `rows` | `evict_oldest` | `diagnostics` | — |
| `work.documents_per_item` | 32 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `work.image_bytes` | 5242880 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.image_bytes_per_item` | 15728640 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.image_bytes_total` | 536870912 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.image_request_body_bytes` | 18874368 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work.images_per_item` | 6 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `work.implementing_stale_seconds` | 259200 | `seconds` | `evict_oldest` | `diagnostics, notice` | — |
| `work.issue_sync_device_flow_seconds` | 900 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `work.issue_sync_jira_credential_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work.issue_sync_jira_projects` | 100 | `rows` | `evict_oldest` | `diagnostics, sender` | — |
| `work.issue_sync_jira_response_bytes` | 262144 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work.issue_sync_links_per_pass` | 20 | `rows` | `evict_oldest` | `diagnostics` | — |
| `work.issue_sync_response_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work.issue_sync_retry_seconds` | 3600 | `seconds` | `refuse` | `diagnostics, sender` | — |
| `work.issue_sync_scan_rows` | 30 | `rows` | `evict_oldest` | `diagnostics` | — |
| `work.issue_sync_token_file_bytes` | 16384 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work.item_description_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.item_title_bytes` | 240 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.item_user_action_bytes` | 8192 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
| `work.list_page_rows` | 24 | `rows` | `evict_oldest` | `diagnostics` | — |
| `work.open` | 2000 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `work.planning` | 1000 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `work.request_body_bytes` | 98304 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work.root_landings_per_item` | 64 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `work.steps_per_item` | 128 | `rows` | `refuse` | `diagnostics, sender, health` | — |
| `work_gate_claims_per_round` | 32 | `rows` | `refuse` | `diagnostics, sender` | — |
| `work_gate_due_rows_per_pass` | 20 | `rows` | `evict_oldest` | `diagnostics` | — |
| `work_gate_evidence_artifact_bytes` | 2097152 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work_gate_evidence_artifacts_per_task` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `work_gate_evidence_string_bytes` | 500 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work_gate_evidence_strings_per_claim` | 8 | `rows` | `refuse` | `diagnostics, sender` | — |
| `work_gate_evidence_total_bytes_per_task` | 8388608 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work_gate_owner_offline_grace_seconds` | 900 | `seconds` | `evict_oldest` | `diagnostics, notice` | — |
| `work_gate_recent_rounds_per_item_read` | 10 | `rows` | `evict_oldest` | `diagnostics` | — |
| `work_gate_result_bytes` | 65536 | `bytes` | `refuse` | `diagnostics, sender` | — |
| `work_gate_retry_backoff_seconds` | 300 | `seconds` | `expire` | `diagnostics` | — |
| `work_gate_round_details_per_item` | 64 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `work_gate_round_details_per_store` | 10000 | `rows` | `refuse` | `diagnostics, notice, health` | — |
| `work_gate_tasks_per_round` | 2 | `rows` | `refuse` | `diagnostics, sender` | — |
| `workflow.snapshot_bytes` | 1048576 | `bytes` | `refuse` | `diagnostics, sender, health` | — |
