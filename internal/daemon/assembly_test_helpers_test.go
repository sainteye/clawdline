package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

func (s *Server) sessionService() daemonports.SessionService         { return s.sessions.service() }
func (s *Server) reading(ctx context.Context) session.Inventory      { return s.Reading(ctx) }
func (s *Server) freshReading(ctx context.Context) session.Inventory { return s.FreshReading(ctx) }

func Store(s *Server) *store.Store                      { return s.store }
func OrchestratorBroker(s *Server) *orchestrator.Broker { return s.broker }
func SetOrchestratorBroker(s *Server, b *orchestrator.Broker) {
	s.broker = b
}
func BindSquadRuntime(s *Server, runtime daemonports.SquadRuntime) {
	s.ext.squad = runtime
}
func sessionFeaturesHooks(s *Server) *daemonports.SessionFeaturesHooks {
	if s.ext == nil {
		return &daemonports.SessionFeaturesHooks{}
	}
	return &s.ext.sessionFeatures
}
func antigravityService(s *Server) daemonports.AntigravityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.antigravity
}
func observabilityService(s *Server) daemonports.ObservabilityService {
	if s.ext == nil {
		return nil
	}
	return s.ext.observability
}
func projectsOps(s *Server) daemonports.ProjectsOpsService {
	if s.ext == nil {
		return nil
	}
	return s.ext.projectsOps
}
func settingsFile(s *Server) *nextconfig.File { return daemonports.SettingsFile(s.cfg.Dir) }

func ownedHost(s *Server, assistant session.Assistant) *antigravitysession.Host {
	return s.integrations.ownedHost(assistant)
}
func openOwnedAssistant(s *Server, ctx context.Context, st app.Starter, place projects.Place, persona, model string, addDirs []string, assistant string) (session.Session, error) {
	return s.integrations.openOwnedAssistant(ctx, st, place, persona, model, addDirs, assistant)
}
func ListedPlaces(s *Server, ctx context.Context) []projects.Place {
	return s.integrations.squadListedPlaces(ctx)
}
func BotShellState(s *Server) ports.BotShellState { return s.integrations.botShellState() }

func platformDiagnostics(s *Server, ctx context.Context) contract.PlatformDiagnostics {
	return s.configCloud.platformDiagnostics(ctx)
}
func noteTaskListChanged(s *Server) { s.configCloud.noteTaskListChanged() }
func CloudObserveExecutions(s *Server, ctx context.Context, inventory session.Inventory, items []session.Session) map[string]string {
	return s.configCloud.cloudObserveExecutions(ctx, inventory, items)
}
func audit(s *Server, event string, fields map[string]string) { s.configCloud.audit(event, fields) }
func Audit(s *Server, event string, fields map[string]string) { s.configCloud.audit(event, fields) }
func BotPushMachine(s *Server) string                         { return s.configCloud.botPushMachine() }
func ExecutionMachine(s *Server) string                       { return s.sessionLifecycle.executionMachine() }
func ReloadPromptSuggestions(s *Server)                       { s.sessionLifecycle.reloadPromptSuggestions() }
func PushSend(s *Server, ctx context.Context, title, body, sessionID, tag, ic string) (adapterpush.Delivery, error) {
	return s.configCloud.pushSend(ctx, title, body, sessionID, tag, ic)
}
func productLanguage(s *Server) string { return s.configCloud.productLanguage() }

func ProjectIcons(s *Server) *icon.Registry                       { return s.projects.icons() }
func ProjectRegistry(s *Server) *projects.PlaceRegistry           { return s.projects.registry() }
func ProjectsOpsRuntime(s *Server) daemonports.ProjectsOpsRuntime { return s.projects.runtime() }
func listProjectPlaces(s *Server, live []string, limit int) []projects.Place {
	return s.projects.listProjectPlaces(live, limit)
}
func liveDirectories(s *Server, ctx context.Context) []string {
	return s.projects.liveDirectories(ctx)
}
func availableAssistants(s *Server) []contract.StartAssistant {
	return s.projects.availableAssistants()
}
func cachedProjectKey(s *Server, cwd string) (string, bool) { return s.projects.cachedProjectKey(cwd) }
func workV2Project(s *Server, ctx context.Context, id string) (workv2.ProjectWire, bool) {
	return s.projects.workV2Project(ctx, id)
}
func workV2Projects(s *Server, ctx context.Context) map[string]workv2.ProjectWire {
	return s.projects.workV2Projects(ctx)
}

func screen(s *Server, ctx context.Context) []ownrecords.OnScreen { return s.orchestrator.screen(ctx) }
func OrchestratorHostPorts(s *Server) daemonports.OrchestratorHostPorts {
	return s.orchestrator.hostPorts()
}
func ownOverlay(s *Server, ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
	return s.orchestrator.ownOverlay(ctx, lives)
}
func ownOverlayOf(s *Server, ctx context.Context, lives []ownrecords.Live, tasks []brokerstate.Record, unreadable []outboxsvc.Unreadable, readErr error) (ownrecords.Own, error) {
	return s.orchestrator.ownOverlayOf(ctx, lives, tasks, unreadable, readErr)
}
func runs(s *Server) *app.Runs             { return s.orchestrator.runs() }
func OrchestratorRuns(s *Server) *app.Runs { return s.orchestrator.runsOrNil() }
func owed(s *Server, ctx context.Context, rows []session.Session) ([]task.Obligation, error) {
	return s.orchestrator.owed(ctx, rows)
}
func machineCoordinator(s *Server) *app.Coordinator { return s.orchestrator.machineCoordinator() }
func prepareWorkflow(s *Server, ctx context.Context, root, resume, parent string) (workflowlaunch.Prepared, error) {
	return s.orchestrator.prepareWorkflow(ctx, root, resume, parent)
}
func ServeOrchestratorSessionSubroute(s *Server, w http.ResponseWriter, r *http.Request, id, action string) {
	s.orchestrator.serveSessionSubroute(w, r, id, action)
}
func itemLandings(s *Server, w http.ResponseWriter, r *http.Request, id string) {
	s.orchestrator.itemLandings(w, r, id)
}

func recordAuditedRootClosure(s *Server, ctx context.Context, audit daemonports.WorkCloseAudit, closed session.Session, method string) error {
	return s.sessions.recordAuditedRootClosure(ctx, audit, closed, method)
}
func releaseAwaitingDeploy(s *Server, ctx context.Context, conversation, actor string) error {
	return s.sessions.releaseAwaitingDeploy(ctx, conversation, actor)
}
func releaseUnstarted(s *Server, ctx context.Context, conversation, actor string) error {
	return s.sessions.releaseUnstarted(ctx, conversation, actor)
}
func actions(s *Server) app.Actions                          { return s.sessions.actions() }
func SessionRuntimeFor(s *Server) daemonports.SessionRuntime { return s.sessions.runtime() }
func recordPath(s *Server, item session.Session) string      { return s.sessions.recordPath(item) }
func lists(s *Server) listProducer                           { return s.sessions.lists() }
func serveSessionList(s *Server, w http.ResponseWriter, r *http.Request) {
	s.sessions.serveList(w, r)
}
func sessionsPayload(s *Server, ctx context.Context) daemonports.SessionsSnapshot {
	return s.sessions.payload(ctx)
}
func sessionsPayloadFrom(s *Server, ctx context.Context, inv session.Inventory) daemonports.SessionsSnapshot {
	return s.sessions.payloadFrom(ctx, inv)
}
func starter(s *Server, reading startReading) app.Starter { return s.sessions.starter(reading) }
func warmShells(s *Server) *terminal.WarmShells           { return s.sessions.warmShells() }

func sessionDisplayLabel(s *Server, ctx context.Context, item session.Session) string {
	return s.sessionLifecycle.displayLabel(ctx, item)
}
func SessionRecapsOn(s *Server) bool { return s.sessionLifecycle.recapsOn() }
func SessionFeaturesRuntimeFor(s *Server) daemonports.SessionFeaturesRuntime {
	return s.sessionLifecycle.featuresRuntime()
}
func SessionLifecycleRuntime(s *Server) daemonports.SessionLifecycleRuntime {
	return s.sessionLifecycle.runtime()
}
func closeBotChild(s *Server, ctx context.Context, r brokerstate.Record) error {
	return s.sessionLifecycle.closeBotChild(ctx, r)
}
func executionMemoReading(s *Server) (int, int64) { return s.sessionLifecycle.executionMemoReading() }
func observeExecutions(s *Server, ctx context.Context, inv session.Inventory, items []session.Session, lives []ownrecords.Live) map[string]string {
	return s.sessionLifecycle.observeExecutions(ctx, inv, items, lives)
}

func WorkRuntime(s *Server) daemonports.WorkRuntime { return s.work.runtime() }
func heardFrom(s *Server, sess session.Session)     { s.work.heardFrom(sess) }
func workV2(s *Server) *app.WorkSystemV2            { return s.work.workV2() }
func viewWorkSession(s *Server, id string, at time.Time) {
	s.work.viewSession(id, at)
}
func workAutoCloseViewer(s *Server, ctx context.Context, row session.Session) string {
	return s.work.autoCloseViewer(ctx, row)
}
func settleAwaitedAssignments(s *Server, ctx context.Context) {
	s.work.settleAwaitedAssignments(ctx)
}
