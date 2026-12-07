package http

import (
	"net/http"
	"sort"
)

// APILevel says which set of routes this build answers. It is the
// `api_level` of api/v1/routes.json, reported on GET /v1/health and in the
// Cloud machine descriptor, and it rises every time a route is added or
// removed: `go run ./tools/contract-gen` refuses to write a changed route set
// at the level the file already records, and `-check` fails while the table
// and the file disagree.
//
// It exists because app.clawdline.com deploys every commit and the daemons
// it reads do not. On 2026-10-04 a newer console said 「讀取失敗」 beside
// features an older daemon simply lacked (docs/updates.md). A console that
// knows the level can say "this machine needs an update" before it asks.
// Explicit Bot input uploads and authenticated readback arrive at level 70.
// Live Bot roster streams are available from level 71.
// Human Bot routine management is available from level 73.
// A person's browser status, activity, audit, screenshot, control, person,
// open and mute requests accept a Bot target (bot_id with its conversation)
// from level 74; an older daemon ignores an unknown GET field, so a console
// must not name a Bot to a source below 74.
// Group rooms and the person's team management approvals arrive at level 76.
// Question-focused voice analysis arrives at level 77.
// Human artifact title changes arrive at level 78.
// Layered Bot memory and native configuration discovery arrive at level 79.
// Managed task-resource inspection, planning and guarded execution arrive at level 80.
// Per-Bot network settings management arrives at level 84.
// Main-chat reactions arrive at API 85 with Bot schema 11.
// Local Bot consent synchronization arrives at API 86 without a schema change.
// Project Session message boards arrive at level 87.
// Exact group quotes, room activity and optional list previews arrive at API 88.
// Named topic memory and on-demand native memory detail arrive at API 89.
// Source-owned room message reactions arrive at API 90.
// Session message board reply inboxes arrive at API 91.
// Source-owned Bot server tools and exact local rules arrive at API 92.
// Editable source-owned Bot handoffs and versioned input adoption arrive at API 93.
// Machine-authenticated callback Project Go-cache attachment arrives at API 94.
// Source-owned Bot sidebar actions arrive at API 95.
// Source-side Bot routine schedule previews arrive at API 96.
// Bots tower floor placements arrive at API 97.
// On-demand Project memory pages in Bots arrive at API 98.
// Project memory management and explicit review arrive at API 99.
// Grok Build as a Bot agent arrives at API 100.
// Group descriptions (what a group works on) arrive at API 101.
// Gemini as a Bot agent arrives at API 102.
// The lead Bot manages its team by role from API 103.
// Editing queued Bot messages arrives at API 104.
// Personal Bot workspaces can share a source-owned group from API 105.
// OpenAI Realtime dictation arrives at API 106.
// Paged Session message board threads arrive at API 107.
// Whisper message dictation previews arrive at API 108.
// Local Bot first-run readiness arrives at API 109.
// Team approval cards in Bot chat history arrive at API 110.
// Session GitHub change reports arrive at API 111.
// Deferring the Bot chat trace count arrives at API 113.
// Machine-wide Bots dispatch rules and shared memory arrive at API 114.
// Explicit provider quota refresh arrives at API 115.
// Machine-named Bots shared settings, carried over Cloud, arrive at API 116.
// Bot settings saves that name their base, and field conflicts, arrive at API 117.
// Inline Bot progress history arrives at API 118.
// Bot request card reads, the person's card actions and the Bot card tools arrive at API 119.
// The daemon's one model catalog, GET /v1/model-catalog and its Cloud word, arrives at API 120.
// Team charters for every Project's Bots, and their Cloud words, arrive at API 122.
// Removing a Project's team charter, and its Cloud word, arrives at API 123.
// The Bots' charter conflict reports, their resolve route and Cloud words arrive at API 124.
// Bot chat pages that carry exchange excerpts instead of full exchange text arrive at API 125.
// The console's "Send to Mac" diagnostic report route arrives at API 126.
// Team charter playbooks the daemon delivers to their Bots, their routes and Cloud words arrive at API 127.
// Team charter workflows, their proposals, the change-request target, PUT …/workflow and its Cloud word arrive at API 128.
// Bot rows that tell a counted unread from other new activity (has_activity), and notify_person, arrive at API 129.
// Bot request cards, their person actions and the daemon's stalled light carried over Cloud arrive at API 130.
// Bot charter Playbook proposals and conflict history arrive at API 131.
// The change-driven Bot event read and its Cloud word arrive at API 132.
// Local Sessions can discover and message their Project's Bots at API 133.
// Local Sessions can manage Bot profiles at API 134.
// A Bot's Library space, deleting its files older than N days, and their Cloud words arrive at API 135.
// A Bot's background commands, their output and their Cloud words arrive at API 136.
// Known directories in the shared Bot and Session Project catalog arrive at API 137.
// Owner-local permission-denial and error-code statistics arrive at API 138.
// Computer control routes under /v1/computer/ arrive at API 139.
// The person's pre-run computer approval and the latest agent view preview arrive at API 140.
// The batch Session role snapshot route is reachable from API 141.
// The standalone verification records and their routes are removed at API 142.
// The Bot discovery inbox and its Cloud reads and judgments arrive at API 144.
const APILevel = 146

// Route is one pattern this daemon registers. Method is "*" for a handler
// that judges the method itself, which today is every one of them: Go's mux
// matches prefixes, so most handlers also hold every sub-route under their
// pattern, and an unknown one answers 501 `not_implemented`
// (writeNoSuchRoute). A sub-route added under an existing prefix is therefore
// not a change to this table — say so by raising APILevel by hand when a
// console has to know about it.
type Route struct {
	Method  string `json:"method"`
	Pattern string `json:"pattern"`
}

// SetVersion names this build for GET /v1/health. The version is the
// command's (`main.version`, stamped by the release build), so the command
// hands it over rather than this package guessing it.
func (s *Server) SetVersion(v string) { s.version = v }

type route struct {
	Route
	handle http.HandlerFunc
	policy routePolicy
}

// Routes is the route table without its handlers, sorted by pattern: what
// contract-gen writes into api/v1/routes.json.
func Routes() []Route {
	table := (&Server{}).routeTable()
	out := make([]Route, 0, len(table))
	for _, rt := range table {
		out = append(out, rt.Route)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pattern != out[j].Pattern {
			return out[i].Pattern < out[j].Pattern
		}
		return out[i].Method < out[j].Method
	})
	return out
}

// routeTable is every pattern this daemon registers for its API, paired with
// its handler and gate policy so what a request can reach and what credentials
// it needs are declared in one list (TestRouteTableMatchesRoutesJSON).
func (s *Server) routeTable() []route {
	table := []route{
		{Route{"*", "/v1/auth/"}, s.authRoute, policyOpenReadOnlyWrite},
		{Route{"*", "/v1/health"}, s.health, policyOpen},
		{Route{"*", "/v1/diagnostics"}, s.diagnostics, policyDeviceDefault},
		// "Send to Mac" in the console's layout-diagnostics panel: any paired
		// device, at read level, into two fixed files (diagnostics_report.go).
		{Route{"POST", diagnosticReportRoute}, s.diagnosticsReport, policyReadOnlyWrite},
		{Route{"*", "/v1/api-performance"}, s.apiPerformanceRoute, policyNoStore},
		{Route{"*", "/v1/refusal-stats"}, s.refusalStatsRoute, policyNoStore},
		{Route{"*", "/v1/capacity"}, s.capacityRoute, policyDeviceDefault},
		// What the connection-health watchdog sees now and its journal
		// (connection_health.go). This machine's own token, never via Cloud.
		{Route{"*", "/v1/connection-health/"}, s.connectionHealthRoute, policyDeviceDefault},
		// The dashboard behind the session counts: this machine's CPU and memory and
		// each session's share (machine_usage.go). Any paired device, as /v1/capacity.
		{Route{"*", "/v1/machine/usage"}, s.machineUsageRoute, policyDeviceDefault},
		{Route{"*", "/v1/machine/storage/breakdown"}, s.machineStorageBreakdownRoute, policyDeviceDefault},
		// Whether this machine trails the cloud's latest build (update.go). Any
		// paired device, as /v1/capacity.
		{Route{"*", "/v1/update"}, s.updateRoute, policyMachine},
		{Route{"*", "/v1/update/fresh"}, s.updateFreshRoute, policyMachine},
		// Whether this machine's assistants have the clawdline skill, and the
		// press that installs it (skill_install.go). This machine's token only.
		{Route{"*", "/v1/skill"}, s.skillRoute, policyDeviceDefault},
		{Route{"*", "/v1/skill/install"}, s.skillInstallRoute, policyDeviceDefault},
		// Installing a newer release on a release install (update.go). This
		// machine's token, or a device that may send.
		{Route{"*", "/v1/update/apply"}, s.updateApplyRoute, policyMachineOrSend},
		// A machine running a dev build opens a Root to release that commit
		// (update_dev_release.go). This machine's token, or a device that may send.
		{Route{"*", "/v1/update/dev-release"}, s.updateDevReleaseRoute, policyDeviceDefault},
		// What the line to app.clawdline.com is doing (cloud.go). This machine's
		// own token only.
		{Route{"*", "/v1/cloud/status"}, s.cloudStatusRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/peer/send"}, s.cloudPeerSendRoute, policySendPeer},
		{Route{"*", "/v1/cloud/peer/control"}, s.cloudPeerControlRoute, policySendPeer},
		{Route{"*", "/v1/cloud/peer/inbox"}, s.cloudPeerInboxRoute, policySendPeer},
		{Route{"*", "/v1/cloud/peer/outbox/"}, s.cloudPeerOutboxRoute, policySendPeer},
		{Route{"*", "/v1/remote/machines"}, s.remoteMachinesRoute, policyDeviceDefault},
		{Route{"*", "/v1/remote/inspect"}, s.remoteInspectRoute, policyDeviceDefault},
		{Route{"*", "/v1/remote/inbox/"}, s.remoteInboxRoute, policyDeviceDefault},
		{Route{"*", "/v1/remote/tasks"}, s.remoteTasksRoute, policyDeviceDefault},
		{Route{"*", "/v1/remote/tasks/"}, s.remoteTaskRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/viewer/machines"}, s.cloudViewerRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/viewer/sessions"}, s.cloudViewerRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/viewer/detail"}, s.cloudViewerRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/viewer/actions"}, s.cloudViewerRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/viewer/receipts"}, s.cloudViewerRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/login"}, s.cloudLoginRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/enabled"}, s.cloudEnabledRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/commands"}, s.cloudCommandsRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/direct"}, s.cloudDirectRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/direct/local-network"}, s.cloudDirectLocalNetworkRoute, policyDeviceDefault},
		// Pairing a browser with this Mac, and throwing one out again. Same rule:
		// this machine's own token, because the first of them answers a link that
		// hands over the account key.
		{Route{"*", "/v1/cloud/pairing"}, s.cloudPairingRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/pairing/offer"}, s.cloudPairingOfferRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/pairing/identity"}, s.cloudIdentityPairingRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/pairing/identity/decision"}, s.cloudIdentityPairingDecisionRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/pairing/agent"}, s.cloudPairingAgentRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/pairing/agent/"}, s.cloudPairingAgentTaskRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/browser-invites"}, s.cloudBrowserInvitesRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/browser-invites/"}, s.cloudBrowserInviteRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/devices/revoke"}, s.cloudDeviceRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/devices/grant"}, s.cloudViewerScopeRoute, policyDeviceDefault},
		{Route{"*", "/v1/cloud/keys/rotate"}, s.cloudRotateRoute, policyDeviceDefault},
		{Route{"*", "/v1/sessions"}, s.sessions, policyDeviceDefault},
		{Route{"*", "/v1/sessions/"}, s.sessionSubroute, policySessions},
		// What this feature has done to the machine, published (screen.go).
		{Route{"*", "/v1/terminals"}, s.terminalsRoute, policyReadOnlyWrite},
		{Route{"*", "/v1/terminals/"}, s.terminalRoute, policyReadOnlyWrite},
		{Route{"*", "/v1/events"}, s.events, policyDeviceDefault},
		// Two `/v1/next/` names are still the only spelling of what they serve,
		// and the Dashboard reads both: what is owed (obligations.go, now the
		// broker's own records, D01) and the machine coordinator.
		{Route{"*", "/v1/next/obligations"}, s.obligations, policyDeviceDefault},
		{Route{"*", "/v1/next/coordinator"}, s.coordinatorRoute, policyMachineOnly("Moving the machine coordinator needs the orchestrator token.")},
		{Route{"*", "/v1/board"}, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				s.boardWrite(w, r)
				return
			}
			s.boardRead(w, r)
		}, policyMachineBoard},
		{Route{"*", "/v1/board/tracks"}, s.boardTracks, policyDeviceDefault},
		// The v2 work board; participation routes under the same prefix are
		// registered separately.
		{Route{"*", "/v1/work/"}, s.workRoute, policyMachineBoard},
	}
	table = append(table, s.participationRoutes()...)
	table = append(table, s.browserRoutes()...)
	if s.ext != nil {
		for _, m := range s.ext.modules {
			for _, sp := range m.Routes() {
				table = append(table, route{Route: sp.Route, handle: sp.Handle, policy: sp.Policy})
			}
		}
		table = append(table, s.ext.extraRoutes...)
	}
	table = append(table, []route{
		{Route{"*", "/v1/orchestrator/schedules"}, s.schedules, policyMachineOrSend},
		{Route{"*", "/v1/orchestrator/schedules/"}, s.scheduleRoute, policyMachineOrSend},
		{Route{"*", "/v1/orchestrator/schedule-webhooks/bind"}, s.scheduleWebhookBindRoute, policyMachineOrSend},
		{Route{"*", "/v1/orchestrator/schedule-webhooks/create"}, s.scheduleWebhookCreateRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/schedule-exports"}, s.scheduleExportRoute, policyOrchestrator},
		// The text somebody wrote once and presses instead of typing it again
		// (snippets.go). This daemon's own store, never the Swift app's directory.
		{Route{"*", "/v1/snippets"}, s.snippetsRoute, policyMachine},
		{Route{"*", "/v1/snippets/"}, s.snippetRoute, policyMachine},
		{Route{"*", "/v1/orchestrator/tasks"}, s.tasksRoute, policyMachineHandler},
		// The broker (orchestrator.go): everything under a task id, plus the five
		// routes beside it. A child's own routes are let through the gate by
		// `taskSecretRoute` and are authenticated by these handlers.
		{Route{"*", "/v1/orchestrator/tasks/"}, s.orchestratorTaskRoute, policyOrchestratorTasks},
		{Route{"*", "/v1/orchestrator/inventory"}, s.brokerInventory, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/inflight"}, s.brokerInflight, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/messages"}, s.brokerMessages, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/session-boards"}, s.sessionBoardsRoute, policyMachineOrSendMsg("This device may read, and not change Session message boards.")},
		{Route{"*", "/v1/orchestrator/session-boards/inbox"}, s.sessionBoardInbox, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/whoami"}, s.brokerWhoAmI, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/codegraph/query"}, s.codegraphQueryRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/sessions"}, s.brokerAddressBook, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/sessions/"}, s.brokerSessionRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/assistants"}, s.brokerAssistants, policyOrchestrator},
		{Route{"*", "/v1/provider-quotas"}, s.providerQuotas, policyDeviceDefault},
		{Route{"*", "/v1/provider-quotas/refresh"}, s.providerQuotasRefresh, policyDeviceDefault},
		{Route{"*", "/v1/doctor"}, s.doctorReport, policyMachine},
		{Route{"*", "/v1/orchestrator/landings"}, s.brokerLandings, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/notify"}, s.brokerMachineNotify, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/coordinator"}, s.orchestratorCoordinatorRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/coordinator/"}, s.orchestratorCoordinatorRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/waits"}, s.waitsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/waits/"}, s.waitsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/leases"}, s.leasesRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/leases/"}, s.leasesRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/pauses"}, s.sessionPausesRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/pauses/"}, s.sessionPausesRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/completions"}, s.completionsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/completions/"}, s.completionsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/detached-tasks"}, s.brokerDetached, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/callbacks"}, s.brokerCallback, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/handoffs"}, s.handoffsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/handoffs/"}, s.handoffsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/root-assignments"}, s.rootAssignmentsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/root-assignments/"}, s.rootAssignmentsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/graphs"}, s.graphsRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/reclaim"}, s.reclaimRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/resources"}, s.taskResourcesRoute, policyOrchestrator},
		{Route{"*", "/v1/orchestrator/resources/"}, s.taskResourcesRoute, policyOrchestrator},
		{Route{"*", "/v1/strings"}, s.strings, policyOpen},
		{Route{"*", "/v1/settings"}, s.settingsRoute, policyLocalOnly("Only this machine's own token may change its settings.")},
		{Route{"*", "/v1/settings/browser"}, s.settingsRoute, policyLocalOrSend("This device may read, and not change machine settings.")},
		{Route{"*", "/v1/settings/dispatch-policy"}, s.dispatchPolicySettings, policyDispatchPolicy},
		{Route{"*", "/v1/notification-rules"}, s.notificationRulesRoute, policyLocalOrSend("This device may read, and not change notification rules.")},
		{Route{"*", "/v1/settings/notifications"}, s.notificationSettingsRoute, policyLocalOrSend("This device may read, and not change notification preferences.")},
		{Route{"*", "/v1/settings/default-models"}, s.defaultModelsRoute, policyLocalOrSend("This device may read, and not change default models.")},
		{Route{"*", "/v1/model-catalog"}, s.modelCatalogRoute, policyDeviceDefault},
		{Route{"*", "/v1/settings/voice"}, s.voiceSettingsRoute, policyLocalOrSend("This device may read, and not change voice settings.")},
		{Route{"*", "/v1/settings/copilot"}, s.copilotSettingsRoute, policyLocalOrSend("This device may read, and not change the voice copilot settings.")},
		{Route{"*", "/v1/settings/work-gates"}, s.workGateSettingsRoute, policyLocalOrSend("This device may read, and not change work gates.")},
		{Route{"*", "/v1/settings/workflow"}, s.workflowSettingsRoute, policyLocalOrSend("This device may read, and not change work gates.")},
		{Route{"*", "/v1/settings/integrations"}, s.integrationSettingsRoute, policyLocalOrSend("This device may read, and not change work gates.")},
		{Route{"*", "/v1/integrations/github"}, s.githubIntegrationRoute, policyLocalOrSend("This device may read, and not change the issue tracker connections.")},
		{Route{"*", "/v1/integrations/github/device"}, s.githubDeviceRoute, policyLocalOrSend("This device may read, and not change the issue tracker connections.")},
		{Route{"*", "/v1/integrations/jira"}, s.jiraIntegrationRoute, policyLocalOrSend("This device may read, and not change the issue tracker connections.")},
		{Route{"*", "/v1/integrations/jira/projects"}, s.jiraProjectsRoute, policyDeviceDefault},
		{Route{"*", "/v1/issue-sync/"}, s.issueSyncRoute, policyLocalOrSend("This device may read, and not change the issue tracker connections.")},
		{Route{"*", "/v1/places"}, s.placesRoute, policyMachine},
		{Route{"*", "/v1/project-folders"}, s.projectFoldersRoute, policyDeviceDefault},
		{Route{"*", "/v1/devstacks"}, s.devStacksRoute, policyMachine},
		{Route{"*", "/v1/places/"}, s.placeRoute, policyDeviceDefault},
		{Route{"*", "/v1/personas"}, s.personasRoute, policyDeviceDefault},
		{Route{"*", "/v1/tool-library"}, s.toolLibraryRoute, policyToolLibrary},
		{Route{"*", "/v1/tool-library/"}, s.toolLibraryRoute, policyToolLibrary},
		{Route{"*", "/v1/squad/events/head"}, s.squadEventHead, policySquad},
		{Route{"*", "/v1/squad/events"}, s.squadEvents, policySquad},
		{Route{"*", "/v1/squad/session-bindings"}, s.squadSessionBindings, policySquad},
		{Route{"*", "/v1/squad/session-snapshots"}, s.squadRoute, policySquad},
		{Route{"*", "/v1/squad/session-snapshots/"}, s.squadRoute, policySquad},
		{Route{"*", "/v1/squad/session-events"}, s.squadSessionEvents, policySquad},
		{Route{"*", "/v1/squad/"}, s.squadRoute, policySquad},
		{Route{"*", "/v1/squad-packages/"}, s.squadPackagesRoute, policySquadPackages},
		{Route{"*", "/v1/projects"}, s.projectCatalogRoute, policyDeviceDefault},
		{Route{"*", "/v1/projects/"}, s.projectsRoute, policyProjects},
		{Route{"*", "/v1/ops"}, s.opsAgentRoute, policyMachine},
		{Route{"*", "/v1/ops/"}, s.opsAgentRoute, policyMachine},
		{Route{"*", "/v1/project-sync/"}, s.projectSyncRoute, policyDeviceDefault},
		{Route{"*", "/v1/transcript"}, s.transcriptRoute, policyDeviceDefault},
		{Route{"*", "/v1/usage/"}, s.usageRoute, policyMachine},
		{Route{"*", "/v1/artifacts/images"}, s.imagesRoute, policyMachine},
		{Route{"*", "/v1/artifacts/images/"}, s.imageRoute, policyDeviceDefault},
		{Route{"*", "/reports/"}, s.reportRoute, policyDeviceDefault},
		{Route{"*", "/v1/voice"}, s.voiceRoute, policyDeviceDefault},
		{Route{"*", "/v1/voice/copilot-session"}, s.copilotSessionRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/copilot-live"}, s.copilotLiveRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/copilot-briefing"}, s.copilotBriefingRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/copilot-decide"}, s.copilotDecideRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/copilot-recap"}, s.copilotRecapRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/copilot-question"}, s.copilotQuestionRequestRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", copilotGitHubChangesPath}, s.copilotGitHubChangesRoute, policyDeviceDefault},
		{Route{"*", "/v1/voice/copilot-journal"}, s.copilotJournalRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/copilot-work"}, s.copilotWorkRoute, policyLocalOrSend("This device may not start a voice copilot call.")},
		{Route{"*", "/v1/voice/language"}, s.voiceLanguageRoute, policyDeviceDefault},
		{Route{"*", "/v1/voice/live-transcription"}, s.voiceLiveTranscriptionRoute, policyLocalOrSend("This device may not start OpenAI voice transcription.")},
		{Route{"*", "/v1/voice/preview"}, s.voicePreviewRoute, policyLocalOrSend("This device may not preview voice transcription.")},
		{Route{"*", "/v1/voice/source"}, s.voiceSourceRoute, policyDeviceDefault},
		{Route{"*", "/v1/voice/setup"}, s.voiceSetupRoute, policyLocalOnly("Only this machine's own token may install its voice model.")},
		{Route{"*", "/v1/intents"}, s.intentRoute, policyDeviceDefault},
		{Route{"*", "/v1/push/"}, s.pushRoute, policyPush},
	}...)
	return append(table, s.projectAssistantRoutes()...)
}

func (s *Server) sessionSubroute(w http.ResponseWriter, r *http.Request) {
	// A new Cloud caller may pin every per-session read and write to
	// the exact execution it selected. The gate has authenticated it
	// before this handler; legacy callers carry no pin.
	if !s.admitPinnedSessionRequest(w, r) {
		return
	}
	// The sessions a reboot took away: three fixed paths, asked before
	// anything reads the next segment as a session id.
	if s.restorableRoute(w, r) {
		return
	}
	// The archived Sessions: two fixed paths, asked for the same reason.
	if s.archivedRoute(w, r) {
		return
	}
	// Everything below names a session by id, and only an assistant is
	// one (agent_session_only.go).
	if s.refuseOrdinaryShell(w, r) {
		return
	}
	if sessionID, agentID, ok := agentPath(r); ok {
		s.sessionAgentRoute(w, r, sessionID, agentID)
		return
	}
	if sessionID, shellID, ok := shellPath(r); ok {
		s.sessionShellRoute(w, r, sessionID, shellID)
		return
	}
	if id, file, ok := outputPath(r); ok {
		s.sessionOutputs(w, r, id, file)
		return
	}
	if id, ok := sessionSubresourcePath(r, "codegraph"); ok {
		s.sessionCodeGraphRoute(w, r, id)
		return
	}
	if id, ok := infoPath(r); ok {
		s.sessionInfoRoute(w, r, id)
		return
	}
	// Watching a screen is a read and brings its own route (screen.go);
	// sessionAction below refuses anything that is not a POST, so this has
	// to be asked before it.
	if id, ok := sessionVerbIs(r, "native-terminal", http.MethodGet); ok {
		s.nativeTerminalScreen(w, r, id)
		return
	}
	if id, ok := screenPath(r); ok {
		s.sessionScreenRoute(w, r, id)
		return
	}
	// A file patch is the nested Git read and must be recognised before the
	// repository summary beside it.
	if id, ok := gitDiffPath(r); ok {
		s.sessionGitDiffRoute(w, r, id)
		return
	}
	// A read as well (git.go): what the session's repository has changed,
	// asked for when its panel opens.
	if id, ok := gitPath(r); ok {
		s.sessionGitRoute(w, r, id)
		return
	}
	if id, ok := focusPath(r); ok {
		s.sessionFocusRoute(w, r, id)
		return
	}
	// A read (todos.go): the session detail's to-do panel.
	if id, ok := todosPath(r); ok {
		s.sessionTodosRead(w, r, id)
		return
	}
	// A read (skills.go): the slash menu, asked for when `/` opens it.
	if id, ok := skillsPath(r); ok {
		s.sessionSkillsRoute(w, r, id)
		return
	}
	// A read (links.go): everything this project has an address for,
	// asked for when the Links sheet opens.
	if id, ok := linksPath(r); ok {
		s.sessionLinksRoute(w, r, id)
		return
	}
	s.sessionAction(w, r)
}
