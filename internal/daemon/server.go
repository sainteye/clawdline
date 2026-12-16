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
	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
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
	projectOps, err := projectsops.New(projectsops.Options{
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
	wireCapacityAreas(observe, bots, work, sess, sessFeat, voice, ag, comp, squads, browser, orch, cloud, projectOps, configs)
	srv, err := newAssembly(cfg, &featureBindings{
		projectAssistants: bots, work: work.TransportHooks(), sessions: sess,
		schedules: sched, computer: comp, sessionFeatures: sessFeat.Hooks(),
		startVoiceWork: voice.StartVoiceWork, antigravity: ag, browser: browser,
		observability: observe, orchestrator: orch.TransportHooks(), projectsOps: projectOps, configOps: configs.Hooks(),
		cloudPublish:         cloud,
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
		httptransport.WithHealthHook(srv.integrations.capacityHealth),
		httptransport.WithHealthHook(orch.PopulateHealth),
		httptransport.WithRouteModule(cloud),
		httptransport.WithBackgroundHook(cloud.MaintainPeerStore),
		httptransport.WithCloseHook("cloud", cloud.Close),
		httptransport.WithRouteModule(projectOps),
		httptransport.WithBackgroundHook(projectOps.MaintainProjectMemory),
		httptransport.WithRouteModule(configs),
		httptransport.WithAPIPerformanceStore(apiperfstore.Open),
		httptransport.WithRefusalMetricsStore(refusalmetricsstore.Open),
		httptransport.WithEventSources(httptransport.EventSources{
			Sessions: srv.sessions.eventSource,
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
	observe.Capacity().BindRuntime(srv.integrations.observabilityCapacityRuntime())
	squadCore := &squadhttp.Core{Store: srv.store, PlaceList: srv.integrations.squadListedPlaces}
	srv.ext.squad = squadCore
	broker := orch.NewBroker(srv.store, cfg.Dir, cfg.Port, srv.orchestrator.bindPorts)
	srv.broker = broker
	lifecycle.BindRuntime(srv.sessionLifecycle.runtime())
	orch.BindRuntime(orchestratorhttp.Runtime{
		OrchestratorHostPorts: srv.orchestrator.hostPorts(),
		Broker:                broker, Store: srv.store, StateDir: cfg.Dir,
		StartedAt:          daemonports.OrchestratorStartedAt(),
		Runs:               srv.orchestrator.runsOrNil(),
		Reading:            srv.reading,
		FreshReading:       srv.freshReading,
		SessionSubroute:    srv.orchestrator.serveSessionSubroute,
		NameHandoff:        srv.sessionLifecycle.nameUntitledHandoff,
		OpenMachineSession: srv.orchestrator.openMachineSession,
		TreeBytes:          gocache.TreeBytes,
	})
	sessFeat.BindRuntime(srv.sessionLifecycle.featuresRuntime())
	if src := srv.ReadingSource(); src != nil {
		src.Observe(sessFeat.Recaps().Observe)
	}
	title, quota, memory := srv.integrations.ownedSessionCallbacks()
	ag.BindRuntime(antigravity.Runtime{
		Store:             srv.store,
		RegisteredProject: srv.integrations.registeredProjectPath,
		Language:          broker.Host.SessionLanguage,
		Title:             title, GeminiQuota: quota, Memory: memory,
	})
	projectOps.BindRuntime(srv.projects.runtime())
	sess.BindRuntime(srv.sessions.runtime())
	bots.BindRuntime(projectassistants.Runtime{
		Store: srv.store, Broker: newProjectAssistantsBroker(broker), Icons: projectOps.Icons(), Thumbs: sess.ArtifactThumbnails(),
		Memory: srv.projects.memoryStore(), Quotas: srv.integrations.quotaReader(),
		Browser: srv.ext.browser, Computer: srv.ext.computer, TurnReports: reports,
		FreshReading:    srv.freshReading,
		RecentPlaces:    srv.projects.recentPlaces,
		ProjectRegistry: srv.projects.registry,
		SquadCatalog:    squadCore.Catalog,
		OwnedAgent:      srv.integrations.ownedAgent,
		ModelOffered:    srv.configCloud.modelOffered,
		ReleaseStatus:   srv.integrations.releaseStatus,
		CountCloudHook:  srv.CountCloudRoutineHook,
	})
	bots.BindSecretHandoffs(configs.SecretMemory())
	cfgRT := srv.configCloud.runtime(squadCore.Catalog)
	cfgRT.ResolveBotSecret = bots.ResolveBotSecretHandoff
	configs.BindRuntime(cfgRT)
	sched.BindRuntime(srv.configCloud.scheduleRuntime())
	workRT := srv.work.runtime()
	workRT.Thumbnails = sess.ArtifactThumbnails()
	workRT.WorkflowSettingsChanged = configs.ApplyWorkflowSettings
	work.BindRuntime(workRT)
	comp.BindRuntime(srv.orchestrator.liveSession, bots.CloudAccountID, bots.ComputerBotPolicy)
	squads.BindRuntime(squadhttp.Options{
		Core:      squadCore,
		Reading:   srv.reading,
		Receipted: daemonports.ReceiptedOver(srv.store.Tasks.Receipts),
		RunIntent: sessFeat.RunIntent,
		DraftRole: sessFeat.RoleDrafter(),
	})
	voice.BindRuntime(voicecopilot.Runtime{
		Store:              srv.store,
		Sessions:           srv.sessions.serveList,
		Transcript:         sess.ServeTranscript,
		FindSession:        srv.sessions.find,
		FindSessionForRead: srv.sessions.findForRead,
		TaskRecord:         srv.orchestrator.readTaskRecord,
		TodoConversation:   work.FindTodoConversation,
		WorkSystem:         work.WorkSystem,
		Recaps:             sessFeat.Recaps(),
		ProjectPaths:       srv.projects.paths,
		GitHubConnection:   projectOps.GitHubConnection,
	})
	var browserBroker browserhttp.BrokerPort
	if broker != nil {
		browserBroker = broker
		broker.ForgetClosedBrowserSession = browser.ForgetClosedSession
	}
	browser.BindRuntime(browserhttp.Runtime{
		BotChoiceOwners: bots.BrowserChoiceOwners,
		ReadSessions:    srv.freshReading,
		Store:           srv.store,
		Broker:          browserBroker,
		BotTarget:       bots.ResolveBrowserBotTarget,
		OwnerBot:        bots.BrowserOwnerBot,
	})
	observe.BindRuntime(observability.Runtime{
		Performance:   srv.APIPerformanceRuntime,
		Refusals:      srv.RefusalMetricsRuntime,
		Version:       srv.Version,
		Reading:       srv.reading,
		ListedPlaces:  srv.integrations.squadListedPlaces,
		OpenRoot:      srv.orchestrator.openRootAssignment,
		UpdateChecker: srv.ext.updateCheckerFactory,
		Store:         func() *store.Store { return srv.store },
		Broker: func() *observability.BrokerPort {
			if srv.broker == nil {
				return nil
			}
			port := &observability.BrokerPort{Runner: srv.broker}
			if srv.broker.Ledger != nil {
				port.Ledger = srv.broker.Ledger
			}
			if srv.broker.Coordination != nil {
				port.Coordination = srv.broker.Coordination
			}
			if srv.broker.Maintenance != nil {
				port.Maintenance = srv.broker.Maintenance
			}
			return port
		},
		BotShell:    srv.integrations.botShellState,
		GeminiQuota: srv.integrations.antigravityAccountQuota,
	})
	var cloudBroker *cloudhttp.BrokerPort
	if broker != nil {
		cloudBroker = &cloudhttp.BrokerPort{Actions: broker}
		if broker.Ledger != nil {
			cloudBroker.Ledger = broker.Ledger
		}
	}
	cloud.BindRuntime(cloudhttp.Runtime{
		Store:              srv.store,
		Broker:             cloudBroker,
		AssistantInstalled: srv.configCloud.cloudAssistantInstalled,
		Version:            srv.Version,
		ProjectDir:         sess.ProjectDir,
		AdmitExecution:     srv.AdmitExecutionTarget,
		FreshReading:       srv.freshReading,
		ObserveExecutions:  srv.configCloud.cloudObserveExecutions,
		Inventory:          srv.configCloud.cloudInventory,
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

// Option runs after transport construction and can adjust daemon bindings
// used when the feature modules bind their runtime callbacks.
type Option func(*Server)

// WithUpdateChecker supplies the hosted build checker to observability.
func WithUpdateChecker(factory daemonports.UpdateCheckerFactory) Option {
	return func(s *Server) { s.ext.updateCheckerFactory = factory }
}
