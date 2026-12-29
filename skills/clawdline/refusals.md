# Statically declared refusal codes in this build

Generated from typed refusal calls in the current Go source. It lists directly declared codes and their source files; dynamically computed codes are not included, so absence is not proof that a code cannot occur. Branch on the `error` field, never on prose. Run `clawdline guide refused <code>` for handling. If this build's guide has no rule for a code, or state or receipt evidence is unknown, stop the dependent write and report it; do not retry by guesswork.

| Code | Declared in |
| --- | --- |
| `acceptance_required` | `internal/domain/work/v2.go` |
| `actor_not_manager` | `internal/daemon/squadhttp/squad.go` |
| `actor_unverified` | `internal/daemon/squadhttp/squad.go` |
| `antigravity_consent_body_too_large` | `internal/daemon/antigravity/antigravity_project_consent.go` |
| `antigravity_project_unavailable` | `internal/daemon/antigravity/antigravity_project_consent.go`, `internal/daemon/assembly_antigravity_service.go` |
| `archive_batch_too_large` | `internal/daemon/sessions/session_archive.go` |
| `artifact_expired` | `internal/daemon/sessions/images.go` |
| `artifact_not_found` | `internal/daemon/sessions/images.go` |
| `artifact_storage_failed` | `internal/daemon/sessions/images.go` |
| `bad_assistant` | `internal/daemon/cloudhttp/cloud_agent.go` |
| `bad_machine` | `internal/daemon/cloudhttp/cloud_agent.go` |
| `bad_offer` | `internal/daemon/cloudhttp/cloud_agent.go` |
| `bad_path` | `internal/transport/http/page.go` |
| `bad_query` | `internal/daemon/sessions/images.go`, `internal/daemon/workv2/work_v2_reference_images.go` |
| `bad_request` | `internal/daemon/antigravity/antigravity_project_consent.go`, `internal/daemon/assembly_antigravity_service.go`, `internal/daemon/browser/browser.go`, `internal/daemon/cloudhttp/cloud.go`, `internal/daemon/cloudhttp/cloud_agent.go`, `internal/daemon/cloudhttp/cloud_browser_invite.go`, `internal/daemon/cloudhttp/cloud_identity_pairing.go`, `internal/daemon/cloudhttp/cloud_onboarding.go`, `internal/daemon/cloudhttp/cloud_peer.go`, `internal/daemon/cloudhttp/cloud_remote_discovery.go`, `internal/daemon/cloudhttp/cloud_remote_routes.go`, `internal/daemon/cloudhttp/cloud_viewer.go`, `internal/daemon/cloudhttp/machine_login.go`, `internal/daemon/configops/default_models_settings.go`, `internal/daemon/configops/dispatch_policy_settings.go`, `internal/daemon/configops/integration_settings.go`, `internal/daemon/configops/model_catalog.go`, `internal/daemon/configops/notification_rules.go`, `internal/daemon/configops/notification_settings.go`, `internal/daemon/configops/push.go`, `internal/daemon/configops/settings.go`, `internal/daemon/configops/skill_install.go`, `internal/daemon/configops/tool_library.go`, `internal/daemon/daemonports/session_action_ports.go`, `internal/daemon/observability/connection_health.go`, `internal/daemon/observability/diagnostics.go`, `internal/daemon/observability/diagnostics_report.go`, `internal/daemon/observability/machine_storage_breakdown.go`, `internal/daemon/observability/machine_usage.go`, `internal/daemon/observability/update.go`, `internal/daemon/observability/usage.go`, `internal/daemon/observability/usage_overview.go`, `internal/daemon/observability/usage_work_units.go`, `internal/daemon/orchestratorhttp/callbacks.go`, `internal/daemon/orchestratorhttp/orchestrator.go`, `internal/daemon/orchestratorhttp/orchestrator_landings.go`, `internal/daemon/orchestratorhttp/tracks.go`, `internal/daemon/orchestratorhttp/waits.go`, `internal/daemon/orchestratorhttp/workflow.go`, `internal/daemon/projectassistants/decision_trace.go`, `internal/daemon/projectsops/codegraph.go`, `internal/daemon/projectsops/codegraph_guidance.go`, `internal/daemon/projectsops/git.go`, `internal/daemon/projectsops/jira_integration.go`, `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/projectsops/project_devstack.go`, `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_folders.go`, `internal/daemon/projectsops/project_memory.go`, `internal/daemon/projectsops/project_memory_dream.go`, `internal/daemon/projectsops/project_sync.go`, `internal/daemon/projectsops/project_tree.go`, `internal/daemon/projectsops/project_unify.go`, `internal/daemon/projectsops/projects.go`, `internal/daemon/schedules/service.go`, `internal/daemon/schedules/webhook_create.go`, `internal/daemon/sessionfeatures/intent.go`, `internal/daemon/sessionfeatures/title_routes.go`, `internal/daemon/sessionlifecycle/session_delivery.go`, `internal/daemon/sessions/actions.go`, `internal/daemon/sessions/documents.go`, `internal/daemon/sessions/images.go`, `internal/daemon/sessions/keys.go`, `internal/daemon/sessions/native_terminal.go`, `internal/daemon/sessions/send.go`, `internal/daemon/sessions/session_archive.go`, `internal/daemon/sessions/session_restore.go`, `internal/daemon/sessions/snippets.go`, `internal/daemon/sessions/start.go`, `internal/daemon/sessions/transcript.go`, `internal/daemon/squadhttp/squad.go`, `internal/daemon/squadhttp/squad_events.go`, `internal/daemon/squadhttp/squad_packages.go`, `internal/daemon/squadhttp/squad_role_draft.go`, `internal/daemon/squadhttp/squad_skill_sources.go`, `internal/daemon/voicecopilot/copilot.go`, `internal/daemon/voicecopilot/copilot_live.go`, `internal/daemon/voicecopilot/voice.go`, `internal/daemon/voicecopilot/voice_settings.go`, `internal/daemon/workv2/board.go`, `internal/daemon/workv2/proposals.go`, `internal/daemon/workv2/todos.go`, `internal/daemon/workv2/work.go`, `internal/daemon/workv2/work_settings.go`, `internal/daemon/workv2/work_v2.go`, `internal/daemon/workv2/work_v2_person_writes.go`, `internal/transport/http/auth.go`, `internal/transport/http/body.go`, `internal/transport/http/catalog.go`, `internal/transport/http/gate.go`, `internal/transport/http/pwa.go` |
| `bad_task_id` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `bad_tree_path` | `internal/daemon/projectsops/project_tree.go` |
| `bad_work_metrics_window` | `internal/daemon/observability/usage_bot_work.go`, `internal/daemon/projectassistants/usage_bot_work.go` |
| `board_command_too_large` | `internal/daemon/workv2/board.go` |
| `board_response_too_large` | `internal/daemon/workv2/board.go` |
| `board_selector_not_implemented` | `internal/daemon/workv2/board.go` |
| `board_store_unreadable` | `internal/daemon/workv2/board_settings.go` |
| `board_unavailable` | `internal/daemon/workv2/board.go` |
| `body_too_large` | `internal/daemon/configops/tool_library.go`, `internal/daemon/projectassistants/decision_trace.go`, `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_memory.go`, `internal/daemon/projectsops/project_sync.go`, `internal/daemon/projectsops/projects.go`, `internal/daemon/sessions/session_restore.go`, `internal/daemon/sessions/snippets.go`, `internal/daemon/squadhttp/squad.go`, `internal/daemon/squadhttp/squad_packages.go`, `internal/daemon/squadhttp/squad_role_draft.go`, `internal/daemon/workv2/work.go`, `internal/daemon/workv2/work_v2_session_name.go`, `internal/transport/http/body.go`, `internal/transport/http/workv2/router.go` |
| `bot_output_refused` | `internal/daemon/sessions/images.go` |
| `broker_unavailable` | `internal/daemon/cloudhttp/cloud_agent.go` |
| `browser_bad_request` | `internal/daemon/browser/browser.go`, `internal/daemon/browser/browser_launch.go`, `internal/daemon/daemonports/settings.go` |
| `browser_chromium_missing` | `internal/daemon/browser/browser_launch.go` |
| `browser_connect_failed` | `internal/daemon/browser/browser_launch.go` |
| `browser_launch_failed` | `internal/daemon/browser/browser_launch.go` |
| `browser_open_tab_limit` | `internal/daemon/browser/browser.go` |
| `browser_page_error` | `internal/daemon/browser/browser.go` |
| `browser_prepare_failed` | `internal/daemon/browser/browser_launch.go` |
| `browser_resume_person_only` | `internal/daemon/browser/browser.go` |
| `browser_setting_unavailable` | `internal/daemon/configops/settings.go` |
| `builtin_read_only` | `internal/daemon/squadhttp/squad.go` |
| `busy` | `internal/daemon/daemonports/configops_dependencies.go`, `internal/daemon/sessionfeatures/intent.go`, `internal/daemon/sessionfeatures/session_smart_title.go`, `internal/daemon/sessions/snippets.go`, `internal/daemon/squadhttp/squad_role_draft.go`, `internal/daemon/voicecopilot/voice.go`, `internal/daemon/voicecopilot/voice_preview.go`, `internal/daemon/workv2/work_v2_persona_suggestion.go` |
| `capability_unavailable` | `internal/daemon/configops/settings.go` |
| `capacity_full` | `internal/daemon/configops/tool_library.go`, `internal/daemon/daemonports/configops_dependencies.go` |
| `catalog_unreadable` | `internal/transport/http/catalog.go` |
| `child_kind_not_allowed` | `internal/domain/work/v2.go` |
| `claude_remote_read_failed` | `internal/daemon/sessions/transcript.go` |
| `clone_busy` | `internal/daemon/projectsops/project_sync.go` |
| `clone_root_unavailable` | `internal/daemon/projectsops/project_sync.go` |
| `clone_target_exists` | `internal/daemon/projectsops/project_sync.go` |
| `close_inventory_unavailable` | `internal/daemon/assembly_session_action_ports.go`, `internal/daemon/sessions/close_evidence.go` |
| `close_not_proven` | `internal/daemon/sessionlifecycle/agent_session_close.go`, `internal/daemon/sessions/close_evidence.go` |
| `close_schedule_full` | `internal/daemon/sessionlifecycle/agent_session_close.go` |
| `closeability_unknown` | `internal/daemon/sessions/close_evidence.go` |
| `cloud_not_signed_in` | `internal/daemon/cloudhttp/cloud.go`, `internal/daemon/cloudhttp/cloud_browser_invite.go`, `internal/daemon/cloudhttp/cloud_identity_pairing.go`, `internal/daemon/cloudhttp/cloud_onboarding.go`, `internal/daemon/cloudhttp/pairing_errors.go` |
| `cloud_off` | `internal/daemon/cloudhttp/cloud.go`, `internal/daemon/cloudhttp/cloud_browser_invite.go`, `internal/daemon/cloudhttp/cloud_identity_pairing.go` |
| `cloud_runtime_unavailable` | `internal/daemon/cloudhttp/cloud.go`, `internal/daemon/cloudhttp/cloud_onboarding.go`, `internal/daemon/cloudhttp/pairing_errors.go` |
| `cloud_unavailable` | `internal/daemon/schedules/webhook_create.go` |
| `codegraph_directory_missing` | `internal/daemon/projectsops/codegraph.go` |
| `codegraph_disabled` | `internal/daemon/projectsops/codegraph.go`, `internal/daemon/projectsops/codegraph_guidance.go` |
| `codegraph_guidance_changed` | `internal/daemon/projectsops/codegraph_guidance.go` |
| `codegraph_unavailable` | `internal/daemon/projectsops/codegraph.go` |
| `confirmation_mismatch` | `internal/daemon/workv2/work_v2_person_writes.go` |
| `conflicting_workflow_settings` | `internal/daemon/configops/integration_settings.go` |
| `conversation_empty` | `internal/daemon/sessionfeatures/session_smart_title.go` |
| `conversation_id_malformed` | `internal/daemon/workv2/human_interventions.go`, `internal/daemon/workv2/work_v2_session_todos.go` |
| `conversation_id_required` | `internal/daemon/orchestratorhttp/orchestrator.go` |
| `conversation_moved` | `internal/daemon/projectsops/codegraph_guidance.go` |
| `conversation_unknown` | `internal/daemon/workv2/todos.go` |
| `conversation_unreadable` | `internal/daemon/sessionfeatures/session_smart_title.go` |
| `copilot_bad_instructions` | `internal/daemon/voicecopilot/copilot.go` |
| `copilot_bad_key` | `internal/daemon/voicecopilot/copilot.go` |
| `copilot_briefing_failed` | `internal/daemon/voicecopilot/copilot_briefing.go` |
| `copilot_briefing_off` | `internal/daemon/voicecopilot/copilot_briefing.go` |
| `copilot_github_access_required` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_github_invalid_dates` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_github_remote_missing` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_github_remote_unreadable` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_github_session_changed` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_github_session_required` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_github_unavailable` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `copilot_key_missing` | `internal/daemon/voicecopilot/copilot.go`, `internal/daemon/voicecopilot/copilot_decide.go`, `internal/daemon/voicecopilot/copilot_live.go`, `internal/daemon/voicecopilot/copilot_question.go`, `internal/daemon/voicecopilot/copilot_recap.go`, `internal/daemon/voicecopilot/voice_live.go` |
| `copilot_key_rejected` | `internal/daemon/voicecopilot/copilot_question.go`, `internal/daemon/voicecopilot/voice_live.go` |
| `copilot_live_bad_instructions` | `internal/daemon/voicecopilot/copilot_live.go` |
| `copilot_live_bad_offer` | `internal/daemon/voicecopilot/copilot_live.go` |
| `copilot_question_busy` | `internal/daemon/voicecopilot/copilot_question.go` |
| `copilot_question_failed` | `internal/daemon/voicecopilot/copilot_question.go` |
| `copilot_question_identity_changed` | `internal/daemon/voicecopilot/copilot_question.go` |
| `copilot_question_invalid` | `internal/daemon/voicecopilot/copilot_question.go` |
| `copilot_question_unusable` | `internal/daemon/voicecopilot/copilot_question.go` |
| `copilot_recap_unusable` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `copilot_settings_unreadable` | `internal/daemon/voicecopilot/copilot.go`, `internal/daemon/voicecopilot/copilot_briefing.go`, `internal/daemon/voicecopilot/copilot_decide.go`, `internal/daemon/voicecopilot/copilot_live.go`, `internal/daemon/voicecopilot/copilot_recap.go`, `internal/daemon/voicecopilot/voice_live.go` |
| `copilot_settings_unwritable` | `internal/daemon/voicecopilot/copilot.go` |
| `decision_is_for_sessions` | `internal/daemon/workv2/proposals.go` |
| `definition_version_conflict` | `internal/daemon/daemonports/configops_dependencies.go` |
| `delivery_evidence_invalid` | `internal/daemon/sessionlifecycle/session_delivery.go` |
| `description_required` | `internal/domain/work/v2.go` |
| `device_flow_disabled` | `internal/daemon/projectsops/github_integration.go` |
| `device_list_full` | `internal/transport/http/auth.go` |
| `digest_mismatch` | `internal/daemon/squadhttp/squad.go` |
| `doctor_busy` | `internal/daemon/observability/doctor.go` |
| `doctor_report_too_large` | `internal/daemon/observability/doctor.go` |
| `document_role_not_applicable` | `internal/domain/work/v2.go` |
| `empty_report` | `internal/daemon/observability/diagnostics_report.go` |
| `empty_text` | `internal/daemon/sessions/send.go` |
| `encoding_failed` | `internal/daemon/sessions/images.go` |
| `epic_children_open` | `internal/domain/work/v2.go` |
| `epic_not_planned` | `internal/domain/work/v2.go` |
| `event_conflict` | `internal/daemon/squadhttp/squad_events.go` |
| `execution_check_unavailable` | `internal/daemon/assembly_session_lifecycle_dispatch.go`, `internal/daemon/sessions/service.go`, `internal/daemon/sessions/sessions.go` |
| `execution_generation_changed` | `internal/daemon/cloudhttp/cloud_peer.go` |
| `execution_source_unknown` | `internal/daemon/sessions/transcript_details.go`, `internal/daemon/sessions/transcript_tools.go` |
| `execution_target_required` | `internal/daemon/sessions/images.go` |
| `expired` | `internal/transport/http/auth.go` |
| `file_permission` | `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_memory.go`, `internal/daemon/projectsops/project_unify.go` |
| `forbidden` | `internal/daemon/assembly_antigravity_service.go`, `internal/daemon/browser/browser.go`, `internal/daemon/browser/browser_launch.go`, `internal/daemon/cloudhttp/cloud.go`, `internal/daemon/cloudhttp/cloud_onboarding.go`, `internal/daemon/cloudhttp/cloud_peer.go`, `internal/daemon/computer/auth.go`, `internal/daemon/configops/dispatch_policy_settings.go`, `internal/daemon/configops/skill_install.go`, `internal/daemon/configops/tool_library.go`, `internal/daemon/daemonports/work_http_helpers.go`, `internal/daemon/observability/update.go`, `internal/daemon/observability/update_dev_release.go`, `internal/daemon/orchestratorhttp/callbacks.go`, `internal/daemon/orchestratorhttp/coordinator.go`, `internal/daemon/orchestratorhttp/handoffs.go`, `internal/daemon/orchestratorhttp/leases.go`, `internal/daemon/orchestratorhttp/orchestrator.go`, `internal/daemon/orchestratorhttp/orchestrator_landings.go`, `internal/daemon/orchestratorhttp/runs.go`, `internal/daemon/orchestratorhttp/waits.go`, `internal/daemon/orchestratorhttp/workflow.go`, `internal/daemon/projectassistants/session_bot_messages.go`, `internal/daemon/projectsops/codegraph.go`, `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_folders.go`, `internal/daemon/projectsops/project_memory.go`, `internal/daemon/projectsops/project_memory_dream.go`, `internal/daemon/projectsops/project_sync.go`, `internal/daemon/projectsops/project_unify.go`, `internal/daemon/schedules/service.go`, `internal/daemon/schedules/webhook_create.go`, `internal/daemon/sessionfeatures/intent.go`, `internal/daemon/sessionfeatures/session_pauses.go`, `internal/daemon/sessionfeatures/title_routes.go`, `internal/daemon/sessionlifecycle/session_delivery.go`, `internal/daemon/sessions/actions.go`, `internal/daemon/sessions/focus.go`, `internal/daemon/sessions/images.go`, `internal/daemon/sessions/session_outputs.go`, `internal/daemon/sessions/session_restore.go`, `internal/daemon/sessions/snippets.go`, `internal/daemon/sessions/start.go`, `internal/daemon/squadhttp/squad.go`, `internal/daemon/squadhttp/squad_packages.go`, `internal/daemon/squadhttp/squad_skill_sources.go`, `internal/daemon/voicecopilot/copilot_work.go`, `internal/daemon/voicecopilot/voice.go`, `internal/daemon/voicecopilot/voice_preview.go`, `internal/daemon/workv2/board.go`, `internal/daemon/workv2/human_interventions.go`, `internal/daemon/workv2/todos.go`, `internal/daemon/workv2/work.go`, `internal/transport/http/auth.go`, `internal/transport/http/gate.go` |
| `force_refused` | `internal/daemon/sessionlifecycle/agent_session_close.go` |
| `gate_snapshot_required` | `internal/domain/work/v2.go` |
| `git_failed` | `internal/daemon/projectsops/git.go` |
| `git_file_not_changed` | `internal/daemon/projectsops/git.go` |
| `git_no_directory` | `internal/daemon/projectsops/git.go` |
| `git_permission_denied` | `internal/daemon/projectsops/git.go` |
| `git_timeout` | `internal/daemon/projectsops/git.go` |
| `git_too_large` | `internal/daemon/projectsops/git.go` |
| `git_unavailable` | `internal/daemon/projectsops/git.go` |
| `github_rate_limited` | `internal/daemon/voicecopilot/copilot_github_changes.go` |
| `github_token_unwritable` | `internal/daemon/projectsops/github_integration.go` |
| `github_unreachable` | `internal/daemon/projectsops/github_integration.go` |
| `home_unavailable` | `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_folders.go` |
| `icon_store_unavailable` | `internal/daemon/projectsops/projects.go`, `internal/daemon/sessions/sessions.go` |
| `idempotency_conflict` | `internal/daemon/daemonports/configops_dependencies.go` |
| `idempotency_key_required` | `internal/daemon/configops/tool_library.go`, `internal/daemon/daemonports/work_http_helpers.go`, `internal/daemon/projectsops/codegraph_guidance.go`, `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/projectsops/project_folders.go`, `internal/daemon/sessionlifecycle/session_delivery.go`, `internal/daemon/sessions/snippets.go`, `internal/daemon/squadhttp/squad.go`, `internal/daemon/voicecopilot/copilot_work.go` |
| `idempotency_key_reused` | `internal/daemon/daemonports/receipts.go` |
| `image_not_found` | `internal/daemon/workv2/work_v2_reference_images.go` |
| `internal` | `internal/daemon/browser/browser.go`, `internal/daemon/configops/push.go`, `internal/daemon/daemonports/orchestrator_module.go`, `internal/daemon/daemonports/session_action_ports.go`, `internal/daemon/orchestratorhttp/tracks.go`, `internal/daemon/sessions/terminals.go`, `internal/daemon/workv2/board.go`, `internal/transport/http/auth.go` |
| `invalid_audience_selector` | `internal/daemon/workv2/board.go` |
| `invalid_body` | `internal/daemon/voicecopilot/copilot_decide.go`, `internal/daemon/voicecopilot/copilot_journal.go`, `internal/daemon/voicecopilot/copilot_live.go`, `internal/daemon/voicecopilot/copilot_question.go`, `internal/daemon/voicecopilot/copilot_recap.go`, `internal/daemon/workv2/proposals.go` |
| `invalid_browser_open_tab_limit` | `internal/daemon/browser/browser.go` |
| `invalid_command` | `internal/daemon/workv2/board.go`, `internal/daemon/workv2/work.go` |
| `invalid_cursor` | `internal/daemon/orchestratorhttp/tracks.go`, `internal/daemon/sessionlifecycle/agents.go`, `internal/daemon/sessions/transcript.go`, `internal/daemon/squadhttp/squad_events.go` |
| `invalid_deployment_policy` | `internal/domain/work/v2.go` |
| `invalid_event` | `internal/daemon/squadhttp/squad_events.go` |
| `invalid_folder_name` | `internal/daemon/projectsops/project_folders.go` |
| `invalid_gate_result` | `internal/daemon/orchestratorhttp/orchestrator.go` |
| `invalid_initial_phase` | `internal/domain/work/v2.go` |
| `invalid_kind` | `internal/daemon/workv2/proposals.go`, `internal/domain/work/v2.go` |
| `invalid_landing_evidence` | `internal/domain/work/v2.go` |
| `invalid_notification_rule` | `internal/daemon/configops/notification_rules.go` |
| `invalid_page_size` | `internal/daemon/squadhttp/squad_events.go` |
| `invalid_persona_view` | `internal/daemon/configops/personas.go` |
| `invalid_phase` | `internal/daemon/workv2/work_v2.go` |
| `invalid_project` | `internal/daemon/configops/tool_library.go`, `internal/daemon/projectsops/project_sync.go` |
| `invalid_project_path` | `internal/daemon/projectsops/project_folders.go` |
| `invalid_project_paths` | `internal/daemon/projectsops/projects.go` |
| `invalid_request` | `internal/daemon/workv2/work_v2_session_name.go`, `internal/transport/http/workv2/router.go` |
| `invalid_source` | `internal/daemon/squadhttp/squad_skill_sources.go` |
| `invalid_state` | `internal/daemon/workv2/proposals.go` |
| `invalid_summary` | `internal/daemon/workv2/work_v2_session_todos.go` |
| `invalid_title` | `internal/daemon/workv2/work_v2_session_name.go` |
| `invalid_tool_result` | `internal/daemon/sessions/transcript_details.go`, `internal/daemon/sessions/transcript_tools.go` |
| `invalid_track` | `internal/daemon/orchestratorhttp/tracks.go` |
| `invalid_transcript_view` | `internal/daemon/sessions/transcript.go` |
| `invalid_transition` | `internal/domain/work/v2.go` |
| `invalid_user_authorization` | `internal/daemon/schedules/webhook_create.go` |
| `invalid_viewer_scope` | `internal/daemon/cloudhttp/cloud.go`, `internal/daemon/cloudhttp/cloud_agent.go` |
| `invalid_work_id` | `internal/daemon/assembly_orchestrator_module.go` |
| `invalid_workflow_profile` | `internal/daemon/configops/integration_settings.go` |
| `invite_expiry` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `invite_failed` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `invite_gone` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `invite_limit` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `invite_not_waiting` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `issue_sync_authorization_required` | `internal/daemon/projectsops/issue_sync.go`, `internal/daemon/projectsops/jira_integration.go`, `internal/domain/work/issuesync.go` |
| `issue_sync_not_linked` | `internal/daemon/projectsops/issue_sync.go` |
| `issue_sync_target_invalid` | `internal/daemon/projectsops/issue_sync.go`, `internal/domain/work/issuesync.go` |
| `item_terminal` | `internal/domain/work/v2.go` |
| `item_unassigned` | `internal/domain/work/v2.go` |
| `jira_connection_invalid` | `internal/daemon/projectsops/jira_integration.go` |
| `jira_credential_unwritable` | `internal/daemon/projectsops/jira_integration.go` |
| `jira_rate_limited` | `internal/daemon/projectsops/jira_integration.go` |
| `jira_site_not_found` | `internal/daemon/projectsops/jira_integration.go` |
| `jira_unauthorized` | `internal/daemon/projectsops/jira_integration.go` |
| `jira_unreachable` | `internal/daemon/projectsops/jira_integration.go` |
| `journal_bad_kind` | `internal/daemon/voicecopilot/copilot_journal.go` |
| `journal_too_large` | `internal/daemon/voicecopilot/copilot_journal.go` |
| `journal_too_many` | `internal/daemon/voicecopilot/copilot_journal.go` |
| `journal_unwritable` | `internal/daemon/voicecopilot/copilot_journal.go` |
| `landing_owed` | `internal/domain/work/v2.go` |
| `landing_project_not_found` | `internal/daemon/workv2/work_v2_agent_actions.go`, `internal/daemon/workv2/work_v2_landing.go` |
| `landing_recorded` | `internal/domain/work/v2.go` |
| `login_bad_response` | `internal/daemon/cloudhttp/machine_login.go` |
| `machine_required` | `internal/daemon/projectsops/projects.go`, `internal/daemon/workv2/human_interventions.go`, `internal/daemon/workv2/work_v2_agent.go`, `internal/daemon/workv2/work_v2_person_writes.go` |
| `machine_usage_unreadable` | `internal/daemon/observability/machine_usage.go` |
| `machine_usage_unsupported` | `internal/daemon/observability/machine_usage.go` |
| `memory_entry_exists` | `internal/daemon/projectsops/project_memory.go` |
| `memory_entry_invalid` | `internal/daemon/projectsops/project_memory.go` |
| `memory_entry_not_found` | `internal/daemon/projectsops/project_memory.go` |
| `memory_full` | `internal/daemon/projectsops/project_memory.go` |
| `memory_group_not_found` | `internal/daemon/projectsops/project_memory.go` |
| `memory_review_stale` | `internal/daemon/projectsops/project_memory_dream.go` |
| `memory_unreadable` | `internal/daemon/projectsops/project_memory.go` |
| `method_not_allowed` | `internal/daemon/assembly_antigravity_service.go`, `internal/daemon/browser/browser.go`, `internal/daemon/browser/browser_launch.go`, `internal/daemon/browser/browser_reminder.go`, `internal/daemon/cloudhttp/cloud_remote_discovery.go`, `internal/daemon/cloudhttp/cloud_remote_routes.go`, `internal/daemon/computer/service.go`, `internal/daemon/configops/default_models_settings.go`, `internal/daemon/configops/dispatch_policy_settings.go`, `internal/daemon/configops/integration_settings.go`, `internal/daemon/configops/model_catalog.go`, `internal/daemon/configops/notification_rules.go`, `internal/daemon/configops/notification_settings.go`, `internal/daemon/configops/personas.go`, `internal/daemon/configops/settings.go`, `internal/daemon/observability/doctor.go`, `internal/daemon/observability/provider_quotas.go`, `internal/daemon/observability/update.go`, `internal/daemon/observability/update_dev_release.go`, `internal/daemon/observability/usage.go`, `internal/daemon/orchestratorhttp/callbacks.go`, `internal/daemon/orchestratorhttp/handoffs.go`, `internal/daemon/orchestratorhttp/leases.go`, `internal/daemon/orchestratorhttp/orchestrator.go`, `internal/daemon/orchestratorhttp/orchestrator_landings.go`, `internal/daemon/orchestratorhttp/runs.go`, `internal/daemon/orchestratorhttp/tracks.go`, `internal/daemon/orchestratorhttp/waits.go`, `internal/daemon/orchestratorhttp/workflow.go`, `internal/daemon/projectassistants/session_bot_messages.go`, `internal/daemon/projectsops/codegraph.go`, `internal/daemon/projectsops/devstacks.go`, `internal/daemon/projectsops/github_integration.go`, `internal/daemon/projectsops/issue_sync.go`, `internal/daemon/projectsops/jira_integration.go`, `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/projectsops/project_devstack.go`, `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_folders.go`, `internal/daemon/projectsops/project_memory.go`, `internal/daemon/projectsops/project_memory_dream.go`, `internal/daemon/projectsops/project_sync.go`, `internal/daemon/projectsops/project_tree.go`, `internal/daemon/projectsops/project_unify.go`, `internal/daemon/projectsops/projects.go`, `internal/daemon/sessionfeatures/intent.go`, `internal/daemon/sessionfeatures/session_boards.go`, `internal/daemon/sessionlifecycle/agents.go`, `internal/daemon/sessions/actions.go`, `internal/daemon/sessions/images.go`, `internal/daemon/sessions/reports.go`, `internal/daemon/sessions/session_archive.go`, `internal/daemon/sessions/session_outputs.go`, `internal/daemon/sessions/session_restore.go`, `internal/daemon/sessions/shells.go`, `internal/daemon/sessions/terminals.go`, `internal/daemon/squadhttp/squad.go`, `internal/daemon/squadhttp/squad_events.go`, `internal/daemon/squadhttp/squad_packages.go`, `internal/daemon/squadhttp/squad_role_draft.go`, `internal/daemon/squadhttp/squad_skill_sources.go`, `internal/daemon/voicecopilot/copilot.go`, `internal/daemon/voicecopilot/copilot_briefing.go`, `internal/daemon/voicecopilot/copilot_decide.go`, `internal/daemon/voicecopilot/copilot_github_changes.go`, `internal/daemon/voicecopilot/copilot_journal.go`, `internal/daemon/voicecopilot/copilot_live.go`, `internal/daemon/voicecopilot/copilot_question.go`, `internal/daemon/voicecopilot/copilot_recap.go`, `internal/daemon/voicecopilot/copilot_work.go`, `internal/daemon/voicecopilot/voice.go`, `internal/daemon/voicecopilot/voice_live.go`, `internal/daemon/voicecopilot/voice_preview.go`, `internal/daemon/voicecopilot/voice_settings.go`, `internal/daemon/voicecopilot/voice_setup.go`, `internal/daemon/workv2/proposals.go`, `internal/daemon/workv2/work.go`, `internal/daemon/workv2/work_settings.go`, `internal/daemon/workv2/work_v2.go`, `internal/daemon/workv2/work_v2_person_writes.go`, `internal/daemon/workv2/work_v2_persona_suggestion.go`, `internal/daemon/workv2/work_v2_reference_images.go`, `internal/daemon/workv2/work_v2_session_todos.go`, `internal/transport/http/workv2/router.go` |
| `mirror_capacity` | `internal/daemon/projectsops/project_sync.go` |
| `mirror_source_mismatch` | `internal/daemon/projectsops/project_sync.go` |
| `mirror_store_unavailable` | `internal/daemon/projectsops/project_sync.go` |
| `model_not_offered` | `internal/daemon/configops/default_models_settings.go` |
| `namer_out_of_quota` | `internal/daemon/sessionfeatures/session_smart_title.go` |
| `naming_failed` | `internal/daemon/sessionfeatures/session_smart_title.go` |
| `no_document` | `internal/transport/http/page.go` |
| `no_flush` | `internal/transport/http/stream.go` |
| `no_folder` | `internal/daemon/cloudhttp/cloud_agent.go` |
| `no_namer` | `internal/daemon/sessionfeatures/session_smart_title.go` |
| `no_persona_suggester` | `internal/daemon/workv2/work_v2_persona_suggestion.go` |
| `no_planner` | `internal/daemon/sessionfeatures/intent.go` |
| `no_role_drafter` | `internal/daemon/squadhttp/squad_role_draft.go` |
| `no_root` | `internal/daemon/workv2/proposals.go` |
| `no_run` | `internal/daemon/orchestratorhttp/runs.go` |
| `no_web_root` | `internal/transport/http/page.go` |
| `not_a_repo` | `internal/daemon/projectsops/git.go` |
| `not_an_agent_session` | `internal/daemon/sessionlifecycle/agent_session_only.go` |
| `not_epic_owner` | `internal/domain/work/v2.go` |
| `not_found` | `internal/daemon/cloudhttp/cloud_agent.go`, `internal/daemon/cloudhttp/cloud_browser_invite.go`, `internal/daemon/configops/skills.go`, `internal/daemon/orchestratorhttp/orchestrator.go`, `internal/daemon/orchestratorhttp/runs.go`, `internal/daemon/projectsops/git.go`, `internal/daemon/projectsops/issue_sync.go`, `internal/daemon/projectsops/links.go`, `internal/daemon/projectsops/project_sync.go`, `internal/daemon/schedules/service.go`, `internal/daemon/sessionlifecycle/agents.go`, `internal/daemon/sessionlifecycle/session_callbacks.go`, `internal/daemon/sessions/shells.go`, `internal/daemon/sessions/snippets.go`, `internal/daemon/workv2/proposals.go`, `internal/transport/http/auth.go`, `internal/transport/http/page.go`, `internal/transport/http/pwa.go` |
| `not_implemented` | `internal/transport/http/write.go` |
| `not_subscribed` | `internal/daemon/configops/push.go` |
| `notification_rule_conflict` | `internal/daemon/configops/notification_rules.go` |
| `notification_rules_invalid` | `internal/daemon/configops/notification_rules.go` |
| `notification_situation_unsupported` | `internal/daemon/configops/notification_rules.go` |
| `ops_exclude_failed` | `internal/daemon/projectsops/ops_documents.go` |
| `ops_not_git` | `internal/daemon/projectsops/ops_documents.go` |
| `ops_resolve_agent_only` | `internal/daemon/projectsops/ops_documents.go` |
| `ops_session_other_project` | `internal/daemon/projectsops/ops_documents.go` |
| `output_identity_unavailable` | `internal/daemon/sessions/session_outputs.go` |
| `output_path_invalid` | `internal/daemon/sessions/session_outputs.go` |
| `pairing_expired` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `pairing_failed` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `pairing_not_waiting` | `internal/daemon/cloudhttp/cloud_identity_pairing.go` |
| `pairing_pending` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `pairing_refused` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `parent_not_epic` | `internal/domain/work/v2.go` |
| `peer_control_refused` | `internal/daemon/cloudhttp/cloud_peer.go` |
| `peer_cursor_not_found` | `internal/daemon/cloudhttp/cloud_peer.go` |
| `peer_receipt_unavailable` | `internal/daemon/cloudhttp/cloud_peer.go` |
| `peer_request_missing` | `internal/daemon/cloudhttp/cloud_peer.go`, `internal/daemon/cloudhttp/cloud_remote_discovery.go` |
| `peer_unavailable` | `internal/daemon/cloudhttp/cloud_peer.go` |
| `persona_catalog_unavailable` | `internal/daemon/workv2/work_v2_persona_suggestion.go` |
| `persona_suggester_out_of_quota` | `internal/daemon/workv2/work_v2_persona_suggestion.go` |
| `persona_suggestion_failed` | `internal/daemon/workv2/work_v2_persona_suggestion.go` |
| `phase_not_editable` | `internal/daemon/workv2/work_v2_person_writes.go` |
| `pinned_unreadable` | `internal/daemon/cloudhttp/cloud_browser_invite.go` |
| `plan_failed` | `internal/daemon/sessionfeatures/intent.go` |
| `policy_changed` | `internal/daemon/configops/dispatch_policy_settings.go` |
| `policy_unreadable` | `internal/daemon/configops/dispatch_policy_settings.go` |
| `policy_write_failed` | `internal/daemon/configops/dispatch_policy_settings.go` |
| `project_folder_create_failed` | `internal/daemon/projectsops/project_folders.go` |
| `project_folder_exists` | `internal/daemon/projectsops/project_folders.go` |
| `project_folder_unavailable` | `internal/daemon/projectsops/project_folders.go` |
| `project_folder_unreadable` | `internal/daemon/projectsops/project_folders.go` |
| `project_folder_unwritable` | `internal/daemon/projectsops/project_folders.go` |
| `project_not_found` | `internal/daemon/assembly_antigravity_service.go`, `internal/daemon/orchestratorhttp/tracks.go`, `internal/daemon/projectsops/codegraph.go`, `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/projectsops/project_devstack.go`, `internal/daemon/projectsops/project_files.go`, `internal/daemon/projectsops/project_memory.go`, `internal/daemon/projectsops/project_memory_dream.go`, `internal/daemon/projectsops/project_tree.go`, `internal/daemon/projectsops/project_unify.go`, `internal/daemon/workv2/work_v2_agent_actions.go`, `internal/daemon/workv2/work_v2_person_writes.go` |
| `project_not_offered` | `internal/daemon/projectsops/project_sync.go` |
| `project_registry_failed` | `internal/daemon/projectsops/projects.go` |
| `project_required` | `internal/daemon/squadhttp/squad_skill_sources.go`, `internal/domain/work/v2.go` |
| `project_sync_unavailable` | `internal/daemon/projectsops/project_sync.go` |
| `project_too_large` | `internal/daemon/configops/tool_library.go` |
| `project_unreadable` | `internal/daemon/projectsops/project_sync.go` |
| `proposal_is_for_sessions` | `internal/daemon/workv2/proposals.go` |
| `rate_limited` | `internal/daemon/sessions/snippets.go`, `internal/transport/http/auth.go` |
| `receipt_expired` | `internal/daemon/daemonports/receipts.go` |
| `receipt_unavailable` | `internal/daemon/configops/secret_handoff.go` |
| `receipt_update_failed` | `internal/daemon/workv2/work_v2_agent.go` |
| `receipts_full` | `internal/daemon/daemonports/receipts.go` |
| `remote_ack_refused` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_discovery_unavailable` | `internal/daemon/cloudhttp/cloud_remote_discovery.go` |
| `remote_dispatch_refused` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_event_refused` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_finish_missing` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_finish_refused` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_inventory_invalid` | `internal/daemon/cloudhttp/cloud_remote_discovery.go` |
| `remote_observation_unavailable` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_source_unverified` | `internal/daemon/cloudhttp/cloud_remote_discovery.go`, `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_store_unavailable` | `internal/daemon/cloudhttp/cloud_remote_discovery.go`, `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_task_missing` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_task_state_changed` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `remote_unavailable` | `internal/daemon/cloudhttp/cloud_remote_routes.go` |
| `report_local_only` | `internal/daemon/sessions/reports.go` |
| `report_not_found` | `internal/daemon/sessions/reports.go` |
| `report_not_json` | `internal/daemon/observability/diagnostics_report.go` |
| `report_not_over_cloud` | `internal/daemon/sessions/reports.go` |
| `report_too_large` | `internal/daemon/observability/diagnostics_report.go` |
| `report_write_failed` | `internal/daemon/observability/diagnostics_report.go` |
| `request_in_progress` | `internal/daemon/daemonports/receipts.go` |
| `request_outcome_unknown` | `internal/daemon/daemonports/receipts.go` |
| `request_too_large` | `internal/daemon/sessionlifecycle/session_delivery.go` |
| `reset_failed` | `internal/daemon/workv2/work_v2_person_writes.go` |
| `resource_contract_unknown` | `internal/daemon/orchestratorhttp/task_resources.go` |
| `resource_page_size_invalid` | `internal/daemon/orchestratorhttp/task_resources.go` |
| `resource_protection_invalid` | `internal/daemon/orchestratorhttp/task_resources.go` |
| `resource_service_unavailable` | `internal/daemon/orchestratorhttp/task_resources.go` |
| `restore_batch_too_large` | `internal/daemon/sessions/session_restore.go` |
| `review_required_not_applicable` | `internal/domain/work/v2.go` |
| `role_draft_failed` | `internal/daemon/squadhttp/squad_role_draft.go` |
| `role_drafter_out_of_quota` | `internal/daemon/squadhttp/squad_role_draft.go` |
| `said_missing` | `internal/daemon/voicecopilot/copilot_decide.go` |
| `said_too_long` | `internal/daemon/voicecopilot/copilot_decide.go` |
| `scope_mismatch` | `internal/daemon/squadhttp/squad_scope.go` |
| `secret_empty` | `internal/daemon/configops/secret_handoff.go` |
| `secret_handoff_callback_invalid` | `internal/daemon/configops/secret_handoff.go` |
| `secret_handoff_delivery_failed` | `internal/daemon/configops/secret_handoff.go` |
| `secret_handoff_target_changed` | `internal/daemon/configops/secret_handoff.go` |
| `secret_handoff_unavailable` | `internal/daemon/configops/secret_handoff.go` |
| `secret_handoffs_full` | `internal/daemon/configops/secret_handoff.go` |
| `secret_too_large` | `internal/daemon/configops/secret_handoff.go` |
| `send_required` | `internal/daemon/projectsops/projects.go` |
| `session_actor_required` | `internal/daemon/squadhttp/core_squad.go`, `internal/daemon/squadhttp/squad_events.go` |
| `session_board_unavailable` | `internal/daemon/sessionfeatures/session_boards.go` |
| `session_cannot_create_item` | `internal/daemon/daemonports/work_http_helpers.go` |
| `session_cannot_decide` | `internal/daemon/workv2/work.go` |
| `session_has_no_record` | `internal/daemon/sessions/images.go` |
| `session_missing` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_not_found` | `internal/daemon/projectsops/ops_documents.go`, `internal/daemon/sessions/close_evidence.go`, `internal/daemon/sessions/images.go` |
| `session_recap_failed` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_recap_quota` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_recap_slow` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_recap_unavailable` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_recaps_busy` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_recaps_off` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `session_required` | `internal/daemon/workv2/proposals.go`, `internal/daemon/workv2/work_v2_session_name.go` |
| `session_unavailable` | `internal/daemon/projectsops/ops_documents.go` |
| `session_unresolved` | `internal/daemon/browser/browser.go`, `internal/daemon/browser/browser_reminder.go`, `internal/daemon/workv2/human_interventions.go`, `internal/daemon/workv2/work_v2_agent.go` |
| `sessions_too_many` | `internal/daemon/voicecopilot/copilot_decide.go` |
| `sessions_unreadable` | `internal/daemon/voicecopilot/copilot_decide.go` |
| `settings_dir_refused` | `internal/daemon/daemonports/settings.go` |
| `settings_file_invalid` | `internal/daemon/daemonports/settings.go` |
| `settings_unavailable` | `internal/daemon/daemonports/settings.go` |
| `settings_unwritable` | `internal/daemon/configops/default_models_settings.go` |
| `skill_folder_export_unsupported` | `internal/daemon/squadhttp/squad_packages.go` |
| `skill_source_changed` | `internal/daemon/squadhttp/squad_skill_sources.go` |
| `skill_source_missing` | `internal/daemon/squadhttp/squad_skill_sources.go` |
| `skill_unreadable` | `internal/daemon/configops/skill_install.go` |
| `snapshot_not_found` | `internal/daemon/squadhttp/squad.go` |
| `source_not_found` | `internal/daemon/projectassistants/session_bot_messages.go` |
| `squad_auto_dispatch_disabled` | `internal/daemon/squadhttp/squad.go` |
| `stale_session` | `internal/daemon/configops/tool_library.go` |
| `store_busy` | `internal/daemon/daemonports/receipts.go`, `internal/daemon/sessionfeatures/session_boards.go` |
| `store_unavailable` | `internal/daemon/assembly_module.go`, `internal/daemon/assembly_session_core_runtime.go`, `internal/daemon/configops/push.go`, `internal/daemon/configops/tool_library.go`, `internal/daemon/daemonports/receipts.go`, `internal/daemon/observability/usage.go`, `internal/daemon/orchestratorhttp/coordinator.go`, `internal/daemon/orchestratorhttp/runs.go`, `internal/daemon/orchestratorhttp/service.go`, `internal/daemon/projectsops/codegraph_guidance.go`, `internal/daemon/projectsops/issue_sync.go`, `internal/daemon/sessions/images.go`, `internal/daemon/sessions/session_archive.go`, `internal/daemon/sessions/session_restore.go`, `internal/daemon/squadhttp/core_squad.go`, `internal/daemon/squadhttp/service.go`, `internal/daemon/squadhttp/squad.go`, `internal/daemon/squadhttp/squad_events.go`, `internal/daemon/workv2/work.go`, `internal/daemon/workv2/work_v2_person_writes.go`, `internal/daemon/workv2/work_v2_reference_images.go`, `internal/transport/http/auth.go`, `internal/transport/http/gate.go`, `internal/transport/http/workv2/router.go` |
| `store_unreadable` | `internal/daemon/configops/tool_library.go`, `internal/daemon/daemonports/configops_dependencies.go`, `internal/daemon/orchestratorhttp/obligations.go`, `internal/daemon/orchestratorhttp/tasks.go`, `internal/daemon/schedules/service.go`, `internal/daemon/sessions/snippets.go` |
| `store_unwritable` | `internal/daemon/configops/tool_library.go` |
| `subscriptions_full` | `internal/daemon/configops/push.go` |
| `target_session_ambiguous` | `internal/daemon/workv2/human_interventions.go` |
| `target_session_unavailable` | `internal/daemon/workv2/human_interventions.go` |
| `title_not_saved` | `internal/daemon/sessionfeatures/session_smart_title.go`, `internal/daemon/sessionfeatures/title_routes.go` |
| `title_required` | `internal/domain/work/v2.go` |
| `todo_auto_take_off` | `internal/daemon/workv2/work_v2_agent.go` |
| `too_large` | `internal/daemon/daemonports/session_action_ports.go`, `internal/daemon/voicecopilot/voice.go` |
| `tool_image_unavailable` | `internal/daemon/sessions/transcript_tools.go` |
| `tool_result_stale` | `internal/daemon/sessions/transcript_details.go`, `internal/daemon/sessions/transcript_tools.go` |
| `transcript_cursor_stale` | `internal/daemon/sessions/transcript.go` |
| `transcript_unreadable` | `internal/daemon/voicecopilot/copilot_recap.go` |
| `unauthorized` | `internal/daemon/configops/push.go`, `internal/daemon/projectassistants/decision_trace.go`, `internal/daemon/sessions/terminals.go`, `internal/daemon/workv2/proposals.go`, `internal/transport/http/auth.go`, `internal/transport/http/gate.go` |
| `unavailable` | `internal/daemon/configops/skills.go` |
| `unknown_agent` | `internal/daemon/configops/model_catalog.go` |
| `unknown_definition` | `internal/daemon/squadhttp/squad.go` |
| `unknown_invite` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `unknown_item` | `internal/daemon/observability/usage.go` |
| `unknown_pairing` | `internal/daemon/cloudhttp/cloud_identity_pairing.go`, `internal/daemon/cloudhttp/pairing_errors.go` |
| `unknown_project` | `internal/daemon/configops/tool_library.go`, `internal/daemon/observability/usage_overview.go`, `internal/daemon/squadhttp/squad_packages.go`, `internal/daemon/squadhttp/squad_scope.go`, `internal/daemon/squadhttp/squad_skill_sources.go` |
| `unknown_reference` | `internal/daemon/squadhttp/squad.go` |
| `unknown_session` | `internal/daemon/observability/usage.go` |
| `unknown_task` | `internal/daemon/observability/usage.go` |
| `unsupported_image` | `internal/daemon/workv2/work_v2_reference_images.go`, `internal/daemon/workv2/work_v2_session_todos.go` |
| `unsupported_media_type` | `internal/daemon/browser/browser.go`, `internal/daemon/configops/default_models_settings.go`, `internal/daemon/configops/dispatch_policy_settings.go`, `internal/daemon/configops/integration_settings.go`, `internal/daemon/configops/notification_rules.go`, `internal/daemon/configops/notification_settings.go`, `internal/daemon/configops/settings.go`, `internal/daemon/projectsops/jira_integration.go`, `internal/daemon/voicecopilot/copilot.go`, `internal/daemon/voicecopilot/copilot_live.go`, `internal/daemon/voicecopilot/voice_settings.go`, `internal/daemon/workv2/work_settings.go`, `internal/transport/http/gate.go` |
| `update_failed` | `internal/daemon/observability/update.go` |
| `update_unavailable` | `internal/daemon/observability/update.go`, `internal/daemon/observability/update_dev_release.go` |
| `verification_gate_on` | `internal/domain/work/v2.go` |
| `version_conflict` | `internal/daemon/configops/tool_library.go`, `internal/daemon/workv2/work_v2_persona_suggestion.go` |
| `via_is_for_sessions` | `internal/daemon/workv2/work.go` |
| `video_range_invalid` | `internal/daemon/sessions/videos.go` |
| `viewer_not_pinned` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `viewer_scope_applied_cleanup_failed` | `internal/daemon/cloudhttp/pairing_errors.go` |
| `voice_model_abandoned` | `internal/daemon/voicecopilot/voice_setup.go` |
| `voice_model_busy` | `internal/daemon/voicecopilot/voice_setup.go` |
| `voice_model_install_failed` | `internal/daemon/voicecopilot/voice_setup.go` |
| `voice_realtime_disabled` | `internal/daemon/voicecopilot/voice_live.go` |
| `voice_realtime_failed` | `internal/daemon/voicecopilot/voice_live.go` |
| `work_close_invalid` | `internal/daemon/sessionlifecycle/session_delivery.go` |
| `work_metrics_local_only` | `internal/daemon/observability/usage_bot_work.go`, `internal/daemon/projectassistants/usage_bot_work.go` |
| `work_metrics_unavailable` | `internal/daemon/observability/usage_bot_work.go`, `internal/daemon/projectassistants/usage_bot_work.go` |
| `work_report_round` | `internal/daemon/orchestratorhttp/orchestrator.go` |
| `worktree_lifecycle_busy` | `internal/daemon/projectsops/projects.go` |
| `worktree_lifecycle_failed` | `internal/daemon/projectsops/projects.go` |
| `worktree_remove_failed` | `internal/daemon/projectsops/projects.go` |
| `write_failed` | `internal/daemon/daemonports/configops_dependencies.go`, `internal/daemon/sessions/snippets.go` |

## Bot background commands (callback)

A Bot can start a callback on any active turn in any existing local directory.

| Code | What to do |
| --- | --- |
| bot_turn_ended | The turn's identity expired. Start the callback from the Bot's current turn. |
| bad_task | Check the command arguments and confirm the working directory exists on this machine. |
| callback_conflict, intent_conflict, task_exists | Replay the same request with its original ID and arguments. Use a new ID for a new command. |
| callback_capacity | Wait for an existing callback to finish before retrying. |

## Bot messaging (message_bot)

Same-machine Bot request and correlated reply turns can contact eligible Bots from list_bots. Existing Project, machine, identity and exchange pairing rules still apply. Use the tool result's code and field to choose what to do.

| Code | Field | What to do |
| --- | --- | --- |
| pa_scope_denied | bot_request_tools | A request from another machine cannot start a local Bot exchange. Put the result in the final reply to the original request. |
| pa_scope_denied | routine_delegation_direct | Omit create_routine and pause_routines, or wait for explicit instructions in a direct user turn. A forwarded request carries no user authorization. |
| pa_capacity_full | bot_hops | The chain reached its hop limit. Return the current result or ask the user to start a direct turn. |
| pa_capacity_full | bot_outstanding, bot_sender_outstanding | Wait for current exchanges to finish before sending again. |
