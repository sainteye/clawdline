// Package daemon wires feature modules and platform adapters to the HTTP transport.
package daemon

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/apiperfstore"
	"github.com/sainteye/clawdline/internal/adapters/bootid"
	"github.com/sainteye/clawdline/internal/adapters/clauderemote"
	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/refusalmetricsstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/subagents"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/adapters/workmetrics"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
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
	"github.com/sainteye/clawdline/internal/domain/session"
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
		httptransport.WithHealthHook(func(h *contract.Health) {
			CapacityHealth(srv, h)
		}),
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
			Sessions: func() httptransport.SessionEventSource {
				return sessionEventSource(srv)
			},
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
	observe.Capacity().BindRuntime(observabilityCapacityRuntime(srv))
	squadCore := &squadhttp.Core{Store: srv.store, PlaceList: func(ctx context.Context) []projects.Place {
		return ListedPlaces(srv, ctx)
	}}
	BindSquadRuntime(srv, squadCore)
	broker := orch.NewBroker(srv.store, cfg.Dir, cfg.Port, func(b *orchestrator.Broker) {
		BindOrchestratorPorts(srv, b)
	})
	SetOrchestratorBroker(srv, broker)
	lifecycle.BindRuntime(SessionLifecycleRuntime(srv))
	orch.BindRuntime(orchestratorhttp.Runtime{
		OrchestratorHostPorts: OrchestratorHostPorts(srv),
		Broker:                broker, Store: srv.store, StateDir: cfg.Dir,
		StartedAt: daemonports.OrchestratorStartedAt(), Runs: OrchestratorRuns(srv),
		Reading: srv.Reading, FreshReading: srv.freshReading,
		SessionSubroute: func(w http.ResponseWriter, r *http.Request, id string, action string) {
			ServeOrchestratorSessionSubroute(srv, w, r, id, action)
		},
		NameHandoff: func(h brokerstate.Handoff) {
			NameOrchestratorHandoff(srv, h)
		},
		OpenMachineSession: func(ctx context.Context, inv session.Inventory, workspace string, assistant string) (app.Started, error) {
			return OpenMachineSession(srv, ctx, inv, workspace, assistant)
		},
		TreeBytes: gocache.TreeBytes,
	})
	sessFeat.BindRuntime(SessionFeaturesRuntimeFor(srv))
	ObserveSessionRecaps(srv, sessFeat.Recaps().Observe)
	bindAntigravityRuntime(ag, srv)
	projectOps.BindRuntime(ProjectsOpsRuntime(srv))
	sess.BindRuntime(SessionRuntimeFor(srv))
	bots.BindRuntime(projectassistants.Runtime{
		Store: srv.store, Broker: broker, Icons: projectOps.Icons(), Thumbs: sess.ArtifactThumbnails(),
		Memory: ProjectMemory(srv), Quotas: QuotaReader(srv), Browser: BrowserRuntime(srv), Computer: ComputerRuntime(srv), TurnReports: reports,
		FreshReading: srv.FreshReading, RecentPlaces: func(ctx context.Context) []projects.Place {
			return RecentProjectPlaces(srv, ctx)
		},
		ProjectRegistry: func() *projects.PlaceRegistry {
			return ProjectRegistry(srv)
		},
		SquadCatalog: squadCore.Catalog,
		OwnedAgent: func(assistant session.Assistant) bool {
			return OwnedAgent(srv, assistant)
		},
		ModelOffered: func(agent string, model string) (bool, []string) {
			return ModelOffered(srv, agent, model)
		},
		ReleaseStatus: func() contract.UpdateStatus {
			return ReleaseStatus(srv)
		},
		CountCloudHook: srv.CountCloudRoutineHook,
	})
	configs.BindRuntime(configOpsRuntime(srv, squadCore.Catalog))
	sched.BindRuntime(ScheduleRuntime(srv))
	workRT := WorkRuntime(srv)
	workRT.Thumbnails = sess.ArtifactThumbnails()
	workRT.WorkflowSettingsChanged = configs.ApplyWorkflowSettings
	work.BindRuntime(workRT)
	comp.BindRuntime(func(ctx context.Context, conversation string) (session.Session, error) {
		return LiveSession(srv, ctx, conversation)
	}, bots.CloudAccountID, bots.ComputerBotPolicy)
	squads.BindRuntime(squadhttp.Options{
		Core:      squadCore,
		Reading:   srv.Reading,
		Receipted: daemonports.ReceiptedOver(srv.store.Tasks.Receipts),
		RunIntent: sessFeat.RunIntent,
		DraftRole: sessFeat.RoleDrafter(),
	})
	voice.BindRuntime(voicecopilot.Runtime{
		Store: srv.store,
		Sessions: func(w http.ResponseWriter, r *http.Request) {
			ServeSessions(srv, w, r)
		},
		Transcript: sess.ServeTranscript,
		FindSession: func(ctx context.Context, id string) (session.Session, error) {
			return FindSession(srv, ctx, id)
		},
		FindSessionForRead: func(ctx context.Context, id string) (session.Session, error) {
			return FindSessionForRead(srv, ctx, id)
		},
		TaskRecord: func(ctx context.Context, id string) (brokerstate.Record, error) {
			return ReadTaskRecord(srv, ctx, id)
		},
		TodoConversation: work.FindTodoConversation,
		WorkSystem:       work.WorkSystem,
		Recaps:           sessFeat.Recaps(),
		ProjectPaths: func(limit int) []string {
			return ProjectPaths(srv, limit)
		},
		GitHubConnection: projectOps.GitHubConnection,
	})
	browser.BindRuntime(browserhttp.Runtime{
		Store:     srv.store,
		Broker:    broker,
		BotTarget: bots.ResolveBrowserBotTarget,
		OwnerBot:  bots.BrowserOwnerBot,
	})
	observe.BindRuntime(observability.Runtime{
		Performance: srv.APIPerformanceRuntime,
		Refusals:    srv.RefusalMetricsRuntime,
		Version:     srv.Version,
		Reading:     srv.Reading,
		ListedPlaces: func(ctx context.Context) []projects.Place {
			return ListedPlaces(srv, ctx)
		},
		OpenRoot: func(ctx context.Context, key string, req brokerstate.RootAssignmentRequest) (orchmodel.RootAssignment, bool, error) {
			return OpenRootAssignment(srv, ctx, key, req)
		},
		UpdateChecker: UpdateCheckerFactory(srv),
		Store: func() *store.Store {
			return srv.store
		},
		Broker: func() *orchestrator.Broker {
			return OrchestratorBroker(srv)
		},
		BotShell: func() ports.BotShellState {
			return BotShellState(srv)
		},
		GeminiQuota: func() func(context.Context) (*contract.SessionLimits, error) {
			return AntigravityAccountQuota(srv)
		},
	})
	cloud.BindRuntime(cloudhttp.Runtime{
		Store:  srv.store,
		Broker: broker,
		AssistantInstalled: func(assistant string, now time.Time) bool {
			return CloudAssistantInstalled(srv, assistant, now)
		},
		Version:        srv.Version,
		ProjectDir:     sess.ProjectDir,
		AdmitExecution: srv.AdmitExecutionTarget,
		FreshReading:   srv.freshReading,
		ObserveExecutions: func(ctx context.Context, inventory session.Inventory, items []session.Session) map[string]string {
			return CloudObserveExecutions(srv, ctx, inventory, items)
		},
		Inventory: func(ctx context.Context) (any, any, []contract.StartAssistant) {
			return CloudInventory(srv, ctx)
		},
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
	title, quota, memory := OwnedSessionCallbacks(srv)
	ag.BindRuntime(antigravity.Runtime{
		Store: srv.store, RegisteredProject: func(ctx context.Context, root string) bool {
			return RegisteredProjectPath(srv, ctx, root)
		},
		Language: OrchestratorBroker(srv).SessionLanguage,
		Title:    title, GeminiQuota: quota, Memory: memory,
	})
}

// Option runs after transport construction and can adjust daemon bindings
// used when the feature modules bind their runtime callbacks.
type Option func(*Server)

// WithUpdateChecker supplies the hosted build checker to observability.
func WithUpdateChecker(factory daemonports.UpdateCheckerFactory) Option {
	return func(s *Server) { s.ext.updateCheckerFactory = factory }
}
