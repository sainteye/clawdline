// Package daemon wires feature modules and platform adapters to the HTTP transport.
package daemon

import (
	"context"
	"os"

	"github.com/sainteye/clawdline/internal/adapters/apiperfstore"
	"github.com/sainteye/clawdline/internal/adapters/bootid"
	"github.com/sainteye/clawdline/internal/adapters/clauderemote"
	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/adapters/subagents"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/adapters/workmetrics"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	browserhttp "github.com/sainteye/clawdline/internal/daemon/browser"
	"github.com/sainteye/clawdline/internal/daemon/cloudhttp"
	computerhttp "github.com/sainteye/clawdline/internal/daemon/computer"
	"github.com/sainteye/clawdline/internal/daemon/configops"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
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
// Callers may append extra Option values to override individual ports in tests.
func New(cfg config.Config, opts ...Option) (*Server, error) {
	srv, _, err := NewWithCloud(cfg, opts...)
	return srv, err
}

// NewWithCloud also returns the module used by the process's Cloud ingress.
func NewWithCloud(cfg config.Config, opts ...Option) (*Server, *cloudhttp.Service, error) {
	if err := cloudops.VerifyCatalog(); err != nil {
		return nil, nil, err
	}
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
	ag := antigravity.New(cfg, daemonports.SettingsFile(cfg.Dir))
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
	wireCapacityAreas(observe, bots, work, sess, sessFeat, voice, ag, comp, squads, browser, orch, cloud, projects, configs)
	srv, err := newAssembly(cfg, &featureBindings{
		projectAssistants: bots, work: work.TransportHooks(), sessions: sess,
		schedules: sched, computer: comp, sessionFeatures: sessFeat.Hooks(),
		startVoiceWork: voice.StartVoiceWork, antigravity: ag, browser: browser,
		observability: observe, orchestrator: orch.TransportHooks(), projectsOps: projects, configOps: configs.Hooks(),
		updateCheckerFactory: func(webRoot string) daemonports.UpdateCheckerPort { return updatecheck.New(webRoot) },
	})
	if err != nil {
		return nil, nil, err
	}
	srv.lifecycle = lifecycle
	srv.bootID = bootid.Read
	srv.agents = subagents.New(home)
	srv.desktopCapabilities = func(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
		return desktop.New(pasteboardAvailable).Capabilities(ctx)
	}
	srv.SessionProviders.SetRemoteControl(clauderemote.New())
	srv.Server = daemonports.NewHTTPServer(cfg,
		httptransport.WithRouteModule(bots),
		httptransport.WithBackgroundHook(bots.MaintainRuntime),
		httptransport.WithCloseHook("project assistants", bots.Close),
		httptransport.WithRouteModule(work),
		httptransport.WithRouteModule(sess),
		httptransport.WithBackgroundHook(sess.ReportOsascript),
		httptransport.WithCloseHook("sessions", sess.Close),
		httptransport.WithRouteModule(sched),
		httptransport.WithBackgroundHook(sched.RunScheduler),
		httptransport.WithDiagnosticsHook(sched.PopulateDiagnostics),
		httptransport.WithRouteModule(comp),
		httptransport.WithCloseHook("computer", comp.Close),
		httptransport.WithRouteModule(squads),
		httptransport.WithRouteModule(voice),
		httptransport.WithRouteModule(sessFeat),
		httptransport.WithBackgroundHook(sessFeat.MaintainSessionBoardActivity),
		httptransport.WithCloseHook("antigravity", ag.Close),
		httptransport.WithRouteModule(browser),
		httptransport.WithBackgroundHook(browser.StartBrowserUpkeep),
		httptransport.WithRouteModule(observe),
		httptransport.WithBackgroundHook(observe.RunUpdateCheck),
		httptransport.WithRouteModule(orch),
		httptransport.WithHealthHook(srv.CapacityHealth),
		httptransport.WithHealthHook(orch.PopulateHealth),
		httptransport.WithRouteModule(cloud),
		httptransport.WithBackgroundHook(cloud.MaintainPeerStore),
		httptransport.WithCloseHook("cloud", cloud.Close),
		httptransport.WithRouteModule(projects),
		httptransport.WithBackgroundHook(projects.MaintainProjectMemory),
		httptransport.WithRouteModule(configs),
		httptransport.WithAPIPerformanceStore(apiperfstore.Open),
		httptransport.WithRefusalMetricsStore(refusalmetricsstore.Open),
		httptransport.WithEventSources(httptransport.EventSources{
			Sessions: srv.sessionEventSource,
			Progress: func() httptransport.ProgressSource {
				if srv.broker == nil {
					return nil
				}
				return brokerProgress{broker: srv.broker}
			},
		}),
	)
	for _, opt := range opts {
		if opt != nil {
			opt(srv)
		}
	}
	srv.configureInventory()
	observe.Capacity().BindRuntime(srv.observabilityCapacityRuntime())
	squadCore := &squadhttp.Core{Store: srv.Store(), PlaceList: srv.ListedPlaces}
	srv.BindSquadRuntime(squadCore)
	broker := orch.NewBroker(srv.Store(), cfg.Dir, cfg.Port, srv.BindOrchestratorPorts)
	srv.SetOrchestratorBroker(broker)
	lifecycle.BindRuntime(srv.SessionLifecycleRuntime())
	orch.BindRuntime(orchestratorhttp.Runtime{
		OrchestratorHostPorts: srv.OrchestratorHostPorts(),
		Broker:                broker, Store: srv.Store(), StateDir: cfg.Dir,
		StartedAt: daemonports.OrchestratorStartedAt(), Runs: srv.OrchestratorRuns(),
		Reading: srv.Reading, FreshReading: srv.OrchestratorFreshReading,
		SessionSubroute: srv.ServeOrchestratorSessionSubroute, NameHandoff: srv.NameOrchestratorHandoff,
		OpenMachineSession: srv.OpenMachineSession, TreeBytes: gocache.TreeBytes,
	})
	sessFeat.BindRuntime(SessionFeaturesRuntimeFor(srv))
	srv.ObserveSessionRecaps(sessFeat.Recaps().Observe)
	bindAntigravityRuntime(ag, srv)
	projects.BindRuntime(srv.ProjectsOpsRuntime())
	sess.BindRuntime(SessionRuntimeFor(srv))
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
		UpdateTailscale:         func(values nextconfig.Values) { daemonports.UpdateTailscale(srv.Server, values) },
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
		Receipted: daemonports.ReceiptedOver(srv.Store().Tasks.Receipts),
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
		Store:     srv.Store(),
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

func wireCapacityAreas(
	observe *observability.Service, bots *projectassistants.Service, work *workv2.Service,
	sess *sessions.Service, sessFeat *sessionfeatures.Service, voice *voicecopilot.Service,
	ag *antigravity.Service, comp *computerhttp.Service, squads *squadhttp.Service,
	browser *browserhttp.Service, orch *orchestratorhttp.Service, cloud *cloudhttp.Service,
	projects *projectsops.Service, configs *configops.Service,
) {
	observe.WithCapacityArea("projectassistant", bots.CapacityMeasures)
	observe.WithCapacityArea("board", work.BoardCapacityMeasures)
	observe.WithCapacityArea("work", work.WorkCapacityMeasures)
	observe.WithCapacityArea("work_gate", work.WorkGateCapacityMeasures)
	observe.WithCapacityArea("session", func() map[string]func() capacity.Reading {
		out := sess.SessionCapacityMeasures()
		if read := sessFeat.Hooks().CapacityMeasures; read != nil {
			for name, m := range read() {
				out[name] = m
			}
		}
		return out
	})
	observe.WithCapacityArea("sessions", sess.SessionsCapacityMeasures)
	observe.WithCapacityArea("iterm", sess.ITermCapacityMeasures)
	observe.WithCapacityArea("terminal", sess.TerminalCapacityMeasures)
	observe.WithCapacityArea("computer", comp.CapacityMeasures)
	observe.WithCapacityArea("squad", squads.CapacityMeasures)
	observe.WithCapacityArea("squadpackage", squads.PackageCapacityMeasures)
	observe.WithCapacityArea("intent", sessFeat.IntentCapacityMeasures)
	observe.WithCapacityArea("artifacts", func() map[string]func() capacity.Reading {
		out := sess.ArtifactsCapacityMeasures()
		for name, measure := range voice.CapacityMeasures() {
			out[name] = measure
		}
		return out
	})
	observe.WithCapacityArea("antigravity", ag.CapacityMeasures)
	observe.WithCapacityArea("browser", browser.CapacityMeasures)
	observe.WithCapacityArea("broker", orch.BrokerCapacityMeasures)
	observe.WithCapacityArea("resources", orch.ResourcesCapacityMeasures)
	observe.WithCapacityArea("cloud", func() map[string]func() capacity.Reading {
		out := cloud.CapacityMeasures()
		for name, m := range observe.ConnectionHealthCapacityMeasures() {
			out[name] = m
		}
		return out
	})
	observe.WithCapacityArea("cache", projects.CacheCapacityMeasures)
	observe.WithCapacityArea("memory", projects.MemoryCapacityMeasures)
	observe.WithCapacityArea("places", projects.PlacesCapacityMeasures)
	observe.WithCapacityArea("projectfiles", projects.ProjectFilesCapacityMeasures)
	observe.WithCapacityArea("projectsync", projects.ProjectSyncCapacityMeasures)
	observe.WithCapacityArea("toollibrary", configs.ToolLibraryCapacityMeasures)
}

func bindAntigravityRuntime(ag *antigravity.Service, srv *Server) {
	title, quota, memory := srv.OwnedSessionCallbacks()
	ag.BindRuntime(antigravity.Runtime{
		Store: srv.Store(), RegisteredProject: srv.RegisteredProjectPath, Language: srv.OrchestratorBroker().SessionLanguage,
		Title: title, GeminiQuota: quota, Memory: memory,
	})
}

// Option runs after transport construction and can adjust daemon bindings
// used when the feature modules bind their runtime callbacks.
type Option func(*Server)

// WithUpdateChecker supplies the hosted build checker to observability.
func WithUpdateChecker(factory daemonports.UpdateCheckerFactory) Option {
	return func(s *Server) { s.ext.updateCheckerFactory = factory }
}
