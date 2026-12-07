// Package daemon is the composition root that wires concrete platform adapters
// into the HTTP transport Server without internal/transport/http importing them.
package daemon

import (
	"context"
	"os"

	"github.com/sainteye/clawdline/internal/adapters/apiperfstore"
	"github.com/sainteye/clawdline/internal/adapters/bootid"
	"github.com/sainteye/clawdline/internal/adapters/clauderemote"
	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/adapters/subagents"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/adapters/workmetrics"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	browserhttp "github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	computerhttp "github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/observability"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/daemon/projectassistants"
	"github.com/sainteye/clawdline/internal/daemon/projectsops"
	scheduleshttp "github.com/sainteye/clawdline/internal/daemon/schedules"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/daemon/sessionlifecycle"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/daemon/squadhttp"
	"github.com/sainteye/clawdline/internal/daemon/voicecopilot"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// New constructs a fully wired daemon HTTP Server for production use.
// Callers may append extra httptransport.Option values to override individual ports in tests.
func New(cfg config.Config, opts ...httptransport.Option) (*httptransport.Server, error) {
	srv, _, err := NewWithCloud(cfg, opts...)
	return srv, err
}

// NewWithCloud also returns the module used by the process's Cloud ingress.
func NewWithCloud(cfg config.Config, opts ...httptransport.Option) (*httptransport.Server, *cloudhttp.Service, error) {
	home, _ := os.UserHomeDir()
	quotas := NewQuotaReader(home)
	comp := computerhttp.New(computerhttp.Options{StateDir: cfg.Dir})
	sched := scheduleshttp.New(scheduleshttp.Options{StateDir: cfg.Dir})
	reports := NewTurnReportAdapter()
	sess := sessions.New(sessions.Options{StateDir: cfg.Dir, TurnReports: reports})
	squads := squadhttp.New(squadhttp.Options{})
	voice := voicecopilot.New(voicecopilot.Options{StateDir: cfg.Dir})
	sessFeat := sessionfeatures.New(sessionfeatures.Options{StateDir: cfg.Dir, RecapMode: voice.SessionRecapMode})
	browser := browserhttp.New(cfg)
	ag := antigravity.New(cfg, httptransport.SettingsFile(cfg.Dir))
	jira := NewJiraAdapter(cfg.Dir)
	projects, err := projectsops.New(projectsops.Options{
		StateDir:    cfg.Dir,
		Jira:        jira,
		CodeGraph:   NewCodeGraphFactory(cfg.Dir),
		OpsDocs:     NewOpsDocsFactory(),
		Links:       newProjectLinksAdapter(),
		ProjectSync: newProjectSyncFactory(),
	})
	if err != nil {
		return nil, nil, err
	}
	observe := observability.New(cfg.Dir,
		observability.WithMachineUsage(NewMachineUsageAdapter()),
		observability.WithBotWorkMetrics(workmetrics.NewReader),
		observability.WithDoctor(NewDoctorAdapter(cfg.Dir)),
		observability.WithQuotaReader(quotas),
	)
	configs := configops.New(configops.Options{
		StateDir: cfg.Dir, SkillMenu: NewSkillMenuAdapter(), SkillInstaller: NewSkillInstallAdapter(cfg.Dir),
	})
	orch := orchestratorhttp.New(orchestratorhttp.Runtime{})
	cloud := cloudhttp.New(cloudhttp.Options{StateDir: cfg.Dir})
	bots := projectassistants.New(cfg)
	work := workv2.New(cfg.Dir)
	lifecycle := sessionlifecycle.New()
	base := []httptransport.Option{
		httptransport.WithRouteModule(bots),
		httptransport.WithProjectAssistantRuntime(bots),
		httptransport.WithCapacityArea("projectassistant", bots.CapacityMeasures),
		httptransport.WithBackgroundHook(bots.MaintainRuntime),
		httptransport.WithCloseHook(bots.Close),
		httptransport.WithRouteModule(work),
		httptransport.WithWorkV2Hooks(work.TransportHooks()),
		httptransport.WithCapacityArea("board", work.BoardCapacityMeasures),
		httptransport.WithCapacityArea("work", work.WorkCapacityMeasures),
		httptransport.WithCapacityArea("work_gate", work.WorkGateCapacityMeasures),
		httptransport.WithRouteModule(sess),
		httptransport.WithRouteModule(lifecycle),
		httptransport.WithSessionLifecycleService(lifecycle),
		httptransport.WithSessionService(sess),
		httptransport.WithCapacityArea("session", func() map[string]func() capacity.Reading {
			out := sess.SessionCapacityMeasures()
			if read := sessFeat.Hooks().CapacityMeasures; read != nil {
				for name, m := range read() {
					out[name] = m
				}
			}
			return out
		}),
		httptransport.WithCapacityArea("sessions", sess.SessionsCapacityMeasures),
		httptransport.WithBackgroundHook(sess.ReportOsascript),
		httptransport.WithCapacityArea("iterm", sess.ITermCapacityMeasures),
		httptransport.WithCapacityArea("terminal", sess.TerminalCapacityMeasures),
		httptransport.WithCloseHook(sess.Close),
		httptransport.WithRouteModule(sched),
		httptransport.WithScheduleService(sched),
		httptransport.WithBackgroundHook(sched.RunScheduler),
		httptransport.WithDiagnosticsHook(sched.PopulateDiagnostics),
		httptransport.WithRouteModule(comp),
		httptransport.WithComputerService(comp),
		httptransport.WithCapacityArea("computer", comp.CapacityMeasures),
		httptransport.WithCloseHook(comp.Close),
		httptransport.WithRouteModule(squads),
		httptransport.WithCapacityArea("squad", squads.CapacityMeasures),
		httptransport.WithCapacityArea("squadpackage", squads.PackageCapacityMeasures),
		httptransport.WithRouteModule(voice),
		httptransport.WithRouteModule(sessFeat),
		httptransport.WithSessionFeaturesHooks(sessFeat.Hooks()),
		httptransport.WithCapacityArea("intent", sessFeat.IntentCapacityMeasures),
		httptransport.WithBackgroundHook(sessFeat.MaintainSessionBoardActivity),
		httptransport.WithVoiceWorkStart(voice.StartVoiceWork),
		httptransport.WithCapacityArea("artifacts", func() map[string]func() capacity.Reading {
			out := sess.ArtifactsCapacityMeasures()
			for name, measure := range voice.CapacityMeasures() {
				out[name] = measure
			}
			return out
		}),
		httptransport.WithAntigravityService(ag),
		httptransport.WithCapacityArea("antigravity", ag.CapacityMeasures),
		httptransport.WithCloseHook(ag.Close),
		httptransport.WithRouteModule(browser),
		httptransport.WithBrowserService(browser),
		httptransport.WithCapacityArea("browser", browser.CapacityMeasures),
		httptransport.WithBackgroundHook(browser.StartBrowserUpkeep),
		httptransport.WithRouteModule(observe),
		httptransport.WithObservabilityService(observe),
		httptransport.WithBackgroundHook(observe.RunUpdateCheck),
		httptransport.WithRouteModule(orch),
		httptransport.WithOrchestratorHooks(orch.TransportHooks()),
		httptransport.WithHealthHook(orch.PopulateHealth),
		httptransport.WithCapacityArea("broker", orch.BrokerCapacityMeasures),
		httptransport.WithCapacityArea("resources", orch.ResourcesCapacityMeasures),
		httptransport.WithRouteModule(cloud),
		httptransport.WithCapacityArea("cloud", func() map[string]func() capacity.Reading {
			out := cloud.CapacityMeasures()
			for name, m := range observe.ConnectionHealthCapacityMeasures() {
				out[name] = m
			}
			return out
		}),
		httptransport.WithBackgroundHook(cloud.MaintainPeerStore),
		httptransport.WithCloseHook(cloud.Close),
		httptransport.WithClaudeRemote(clauderemote.New()),
		httptransport.WithBootID(bootid.Read),
		httptransport.WithDesktopCapabilities(func(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
			return desktop.New(pasteboardAvailable).Capabilities(ctx)
		}),
		httptransport.WithSubagents(subagents.New(home)),
		httptransport.WithRouteModule(projects),
		httptransport.WithProjectsOpsService(projects),
		httptransport.WithCapacityArea("cache", projects.CacheCapacityMeasures),
		httptransport.WithCapacityArea("memory", projects.MemoryCapacityMeasures),
		httptransport.WithCapacityArea("places", projects.PlacesCapacityMeasures),
		httptransport.WithCapacityArea("projectfiles", projects.ProjectFilesCapacityMeasures),
		httptransport.WithCapacityArea("projectsync", projects.ProjectSyncCapacityMeasures),
		httptransport.WithBackgroundHook(projects.MaintainProjectMemory),
		httptransport.WithRouteModule(configs),
		httptransport.WithCapacityArea("toollibrary", configs.ToolLibraryCapacityMeasures),
		httptransport.WithConfigOps(configs.Hooks()),
		httptransport.WithAPIPerformanceStore(apiperfstore.Open),
		httptransport.WithRefusalMetricsStore(refusalmetricsstore.Open),
		httptransport.WithUpdateChecker(func(webRoot string) httptransport.UpdateCheckerPort {
			return updatecheck.New(webRoot)
		}),
	}
	base = append(base, opts...)
	srv, err := httptransport.New(cfg, base...)
	if err != nil {
		return nil, nil, err
	}
	squadCore := &squadhttp.Core{Store: srv.Store(), PlaceList: srv.ListedPlaces}
	srv.BindSquadRuntime(squadCore)
	broker := orch.NewBroker(srv.Store(), cfg.Dir, cfg.Port, srv.BindOrchestratorPorts)
	srv.SetOrchestratorBroker(broker)
	lifecycle.BindRuntime(srv.SessionLifecycleRuntime())
	orch.BindRuntime(orchestratorhttp.Runtime{
		OrchestratorHostPorts: srv.OrchestratorHostPorts(),
		Broker:                broker, Store: srv.Store(), StateDir: cfg.Dir,
		StartedAt: httptransport.OrchestratorStartedAt(), Runs: srv.OrchestratorRuns(),
		Reading: srv.Reading, FreshReading: srv.OrchestratorFreshReading,
		SessionSubroute: srv.ServeOrchestratorSessionSubroute, NameHandoff: srv.NameOrchestratorHandoff,
		OpenMachineSession: srv.OpenMachineSession, TreeBytes: gocache.TreeBytes,
	})
	sessFeat.BindRuntime(httptransport.SessionFeaturesRuntimeFor(srv))
	srv.ObserveSessionRecaps(sessFeat.Recaps().Observe)
	bindAntigravityRuntime(ag, srv)
	projects.BindRuntime(srv.ProjectsOpsRuntime())
	sess.BindRuntime(httptransport.SessionRuntimeFor(srv))
	bots.BindRuntime(projectassistants.Runtime{
		Store: srv.Store(), Broker: srv.BrowserBroker(), Icons: projects.Icons(), Thumbs: sess.ArtifactThumbnails(),
		Memory: srv.ProjectMemory(), Quotas: srv.QuotaReader(), Browser: srv.BrowserRuntime(), Computer: srv.ComputerRuntime(), TurnReports: reports,
		FreshReading: srv.FreshReading, RecentPlaces: srv.RecentProjectPlaces, ProjectRegistry: srv.ProjectRegistry, SquadCatalog: squadCore.Catalog,
		OwnedAgent: srv.OwnedAgent, ModelOffered: srv.ModelOffered, ReleaseStatus: srv.ReleaseStatus,
		CountCloudHook: srv.CountCloudRoutineHook,
	})
	configs.BindRuntime(configops.Runtime{
		Store:                   srv.Store(),
		FindSession:             srv.FindSession,
		FindSessionForRead:      srv.FindSessionForRead,
		LiveRootSession:         srv.LiveRootSession,
		AdmitPinnedTarget:       srv.AdmitPinnedTarget,
		SessionGeneration:       srv.SessionGenerationForPush,
		ExecutionMachine:        srv.ExecutionMachine,
		BotPushMachine:          srv.BotPushMachine,
		CloudPushClient:         srv.CloudPushClient,
		Audit:                   srv.Audit,
		DiscoverModels:          srv.DiscoverModels,
		SquadCatalog:            squadCore.Catalog,
		CheckPlatformSettings:   srv.CheckPlatformSettings,
		SetMachineSettings:      srv.SetMachineSettings,
		ReloadPromptSuggestions: srv.ReloadPromptSuggestions,
		UpdateTailscale:         srv.UpdateTailscale,
		ClearWarmShells:         srv.ClearWarmShells,
	})
	sched.BindRuntime(srv.ScheduleRuntime())
	workRT := srv.WorkRuntime()
	workRT.Thumbnails = sess.ArtifactThumbnails()
	workRT.WorkflowSettingsChanged = configs.ApplyWorkflowSettings
	work.BindRuntime(workRT)
	comp.BindRuntime(srv.LiveSession, bots.CloudAccountID, bots.ComputerBotPolicy)
	squads.BindRuntime(squadhttp.Options{
		Core:      squadCore,
		Reading:   srv.Reading,
		Receipted: srv.Receipted,
		RunIntent: sessFeat.RunIntent,
		DraftRole: sessFeat.RoleDrafter(),
	})
	voice.BindRuntime(voicecopilot.Runtime{
		Store:              srv.Store(),
		Sessions:           srv.ServeSessions,
		Transcript:         sess.ServeTranscript,
		FindSession:        srv.FindSession,
		FindSessionForRead: srv.FindSessionForRead,
		TaskRecord:         srv.ReadTaskRecord,
		TodoConversation:   work.FindTodoConversation,
		WorkSystem:         work.WorkSystem,
		Recaps:             sessFeat.Recaps(),
		ProjectPaths:       srv.ProjectPaths,
		GitHubConnection:   projects.GitHubConnection,
	})
	browser.BindRuntime(browserhttp.Runtime{
		Broker:    srv.BrowserBroker(),
		BotTarget: bots.ResolveBrowserBotTarget,
		OwnerBot:  bots.BrowserOwnerBot,
	})
	observe.BindRuntime(observability.Runtime{
		Performance:   srv.APIPerformanceRuntime,
		Refusals:      srv.RefusalMetricsRuntime,
		Version:       srv.Version,
		Reading:       srv.Reading,
		ListedPlaces:  srv.ListedPlaces,
		OpenRoot:      srv.OpenRootAssignment,
		UpdateChecker: srv.UpdateCheckerFactory(),
		Store:         srv.Store,
		Broker:        srv.OrchestratorBroker,
		DiskSummary:   srv.MachineDiskSummary,
		BotShell:      srv.BotShellState,
		GeminiQuota:   srv.AntigravityAccountQuota,
	})
	cloud.BindRuntime(cloudhttp.Runtime{
		Store:              srv.Store(),
		Broker:             srv.CloudBroker(),
		AssistantInstalled: srv.CloudAssistantInstalled,
		Version:            srv.CloudVersion,
		ProjectDir:         sess.ProjectDir,
		AdmitExecution:     srv.AdmitExecutionTarget,
		FreshReading:       srv.CloudFreshReading,
		ObserveExecutions:  srv.CloudObserveExecutions,
		Inventory:          srv.CloudInventory,
	})
	return srv, cloud, nil
}

func bindAntigravityRuntime(ag *antigravity.Service, srv *httptransport.Server) {
	title, quota, memory := srv.OwnedSessionCallbacks()
	ag.BindRuntime(antigravity.Runtime{
		Store: srv.Store(), RegisteredProject: srv.RegisteredProjectPath, Language: srv.OrchestratorBroker().SessionLanguage,
		Title: title, GeminiQuota: quota, Memory: memory,
	})
}
