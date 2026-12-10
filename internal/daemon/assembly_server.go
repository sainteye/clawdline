package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/logs"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	apppa "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/projectassistants"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type brokerProgress struct{ broker *orchestrator.Broker }

func (p brokerProgress) SubscribeProgress() (<-chan contract.BrokerProgressEvent, func()) {
	notes, unsubscribe := p.broker.Beat.SubscribeProgress()
	events := make(chan contract.BrokerProgressEvent)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(events)
		for {
			select {
			case <-ctx.Done():
				return
			case note, ok := <-notes:
				if !ok {
					return
				}
				select {
				case events <- progressEvent(note):
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return events, func() {
		cancel()
		unsubscribe()
	}
}

func (p brokerProgress) RecentProgress(ctx context.Context) ([]contract.BrokerProgressEvent, error) {
	notes, err := p.broker.Beat.RecentProgress(ctx)
	if err != nil {
		return nil, err
	}
	events := make([]contract.BrokerProgressEvent, 0, len(notes))
	for _, note := range notes {
		events = append(events, progressEvent(note))
	}
	return events, nil
}

func progressEvent(note ledger.BrokerNote) contract.BrokerProgressEvent {
	return contract.BrokerProgressEvent{Seq: note.Seq, TaskID: note.TaskID, Note: note.Note, At: note.At.Unix()}
}

// daemonHost exposes live Server handles to domain assemblers without coupling
// assembler methods to *Server.
type daemonHost interface {
	config() config.Config
	storeHandle() *store.Store
	brokerHandle() *orchestrator.Broker
	httpServer() *httptransport.Server
	sessionProviders() *daemonports.SessionProviders
	reading(context.Context) session.Inventory
	freshReading(context.Context) session.Inventory
	lifecycleSvc() daemonports.SessionLifecycleService
	subagents() daemonports.SubagentsPort
	bootIDFunc() daemonports.BootIDFunc
	desktopCapsFunc() daemonports.DesktopCapabilitiesFunc
}

// Server owns the daemon runtime and its HTTP transport.
type Server struct {
	*httptransport.Server
	*daemonports.SessionProviders

	cfg                 config.Config
	store               *store.Store
	broker              *orchestrator.Broker
	lifecycle           daemonports.SessionLifecycleService
	agents              daemonports.SubagentsPort
	bootID              daemonports.BootIDFunc
	desktopCapabilities daemonports.DesktopCapabilitiesFunc
	ext                 *featureBindings
	sessions            *sessionAssembly
	sessionLifecycle    *sessionLifecycleAssembly
	work                *workAssembly
	orchestrator        *orchestratorAssembly
	projects            *projectsAssembly
	configCloud         *configCloudAssembly
	integrations        *integrationsAssembly
	background          context.Context
	cancelBackground    context.CancelFunc
	closeOnce           sync.Once
	closeErr            error
}

type featureBindings struct {
	projectAssistants    daemonports.ProjectAssistantRuntime
	computer             daemonports.ComputerService
	browser              daemonports.BrowserService
	antigravity          daemonports.AntigravityService
	schedules            daemonports.ScheduleService
	squad                daemonports.SquadRuntime
	startVoiceWork       func(context.Context)
	projectsOps          daemonports.ProjectsOpsService
	observability        daemonports.ObservabilityService
	updateCheckerFactory daemonports.UpdateCheckerFactory
	work                 daemonports.WorkV2Hooks
	configOps            daemonports.ConfigOpsHooks
	orchestrator         daemonports.OrchestratorHooks
	sessions             daemonports.SessionService
	sessionFeatures      daemonports.SessionFeaturesHooks
	cloudPublish         cloudPublishHook
	runs                 *app.Runs
}

type cloudPublishHook interface {
	TaskListChanged()
	MayHaveSessionViewer(id string, maxAge time.Duration) (bool, bool)
	ProbeSessionViewer(ctx context.Context, id string, maxAge time.Duration)
}

func newAssembly(cfg config.Config, bindings *featureBindings) (*Server, error) {
	st, err := store.Open(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("could not open the store at %s: %w", cfg.Dir, err)
	}
	background, cancel := context.WithCancel(context.Background())
	bindings.runs = &app.Runs{Store: st}
	srv := &Server{
		cfg: cfg, store: st, ext: bindings, SessionProviders: bindings.sessions.Providers(),
		background: background, cancelBackground: cancel,
	}
	sessions := &sessionAssembly{host: srv, ext: bindings}
	lifecycle := &sessionLifecycleAssembly{host: srv, ext: bindings}
	work := &workAssembly{host: srv, ext: bindings}
	orch := &orchestratorAssembly{host: srv, ext: bindings}
	proj := &projectsAssembly{host: srv, ext: bindings}
	cfgCloud := &configCloudAssembly{host: srv, ext: bindings}
	integ := &integrationsAssembly{host: srv, ext: bindings}

	sessions.lifecycle, sessions.work, sessions.orchestrator = lifecycle, work, orch
	sessions.projects, sessions.configCloud, sessions.integrations = proj, cfgCloud, integ

	lifecycle.sessions, lifecycle.work, lifecycle.orchestrator = sessions, work, orch
	lifecycle.projects, lifecycle.configCloud, lifecycle.integrations = proj, cfgCloud, integ

	work.sessions, work.lifecycle, work.orchestrator = sessions, lifecycle, orch
	work.projects, work.configCloud, work.integrations = proj, cfgCloud, integ

	orch.sessions, orch.lifecycle, orch.work = sessions, lifecycle, work
	orch.projects, orch.configCloud, orch.integrations = proj, cfgCloud, integ

	proj.sessions, proj.lifecycle, proj.integrations = sessions, lifecycle, integ

	cfgCloud.sessions, cfgCloud.lifecycle, cfgCloud.work = sessions, lifecycle, work
	cfgCloud.orchestrator, cfgCloud.projects, cfgCloud.integrations = orch, proj, integ

	integ.sessions, integ.lifecycle = sessions, lifecycle
	integ.projects, integ.configCloud = proj, cfgCloud

	srv.sessions, srv.sessionLifecycle, srv.work = sessions, lifecycle, work
	srv.orchestrator, srv.projects, srv.configCloud, srv.integrations = orch, proj, cfgCloud, integ
	return srv, nil
}

func (s *Server) config() config.Config                           { return s.cfg }
func (s *Server) storeHandle() *store.Store                       { return s.store }
func (s *Server) brokerHandle() *orchestrator.Broker              { return s.broker }
func (s *Server) httpServer() *httptransport.Server               { return s.Server }
func (s *Server) sessionProviders() *daemonports.SessionProviders { return s.SessionProviders }
func (s *Server) reading(ctx context.Context) session.Inventory {
	return s.SessionProviders.Reading(ctx)
}
func (s *Server) freshReading(ctx context.Context) session.Inventory {
	return s.SessionProviders.FreshReading(ctx)
}
func (s *Server) lifecycleSvc() daemonports.SessionLifecycleService { return s.lifecycle }
func (s *Server) subagents() daemonports.SubagentsPort              { return s.agents }
func (s *Server) bootIDFunc() daemonports.BootIDFunc                { return s.bootID }
func (s *Server) desktopCapsFunc() daemonports.DesktopCapabilitiesFunc {
	return s.desktopCapabilities
}

// BackgroundContext ends when the daemon starts closing.
func (s *Server) BackgroundContext() context.Context { return s.background }

// Close stops the daemon's workers and modules before closing their shared store.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		if s.cancelBackground != nil {
			s.cancelBackground()
		}
		var moduleErr error
		if s.Server != nil {
			moduleErr = s.Server.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var graphErr error
		if s.ext != nil && s.ext.projectsOps != nil {
			graphErr = s.ext.projectsOps.StopCodeGraph(ctx)
			if graphErr != nil {
				graphErr = fmt.Errorf("codegraph: shutdown cleanup did not finish: %w", graphErr)
			}
			s.ext.projectsOps.StopGitHub()
		}
		var resourceErr error
		if s.orchestrator != nil {
			resourceErr = s.orchestrator.closeTaskResources()
		}
		var storeErr error
		if s.store != nil {
			storeErr = s.store.Close()
		}
		s.closeErr = errors.Join(moduleErr, graphErr, resourceErr, storeErr)
	})
	return s.closeErr
}

func (srv *Server) configureInventory() {
	cfg := srv.cfg
	hosts := terminal.Hosts()
	terminal.ConnectTerminalServer(hosts, cfg.Dir)
	identity := transcript.NewHost()
	processes := process.New()
	processes.RemoteControl = identity.RemoteControlSession
	inventory := app.Inventory{
		Process:   processes,
		Terminals: hosts,
		Identity:  identity,
		Screen:    terminal.NewScreens(hosts...),
		// The list's screens are held and refreshed behind the answer; the
		// live reader above stays what a keystroke and the broker read.
		Held:     app.NewHeldScreens(terminal.NewScreens(hosts...)),
		Activity: app.NewActivityReads(),
		Agents:   srv.agents,
	}

	if srv.ext != nil && srv.ext.antigravity != nil {
		srv.ext.antigravity.BindTerminals(processes, identity, hosts)
		hosts = append(hosts, srv.ext.antigravity.Terminal())
	}
	inventory.Terminals = hosts
	inventory.SquadRole = srv.integrations.sessionSquadRole
	isolated := config.Isolated()
	inventory.DiscoverExternal = func() bool {
		if isolated {
			// A live process can name an open rollout outside the provider home.
			return false
		}
		v, err := daemonports.SettingsFile(cfg.Dir).Read()
		// An unreadable preference must not broaden discovery.
		return err == nil && v.SessionAutoDiscovery()
	}
	srv.ConfigureInventory(inventory)
	if srv.agents != nil {
		srv.agents.SetRecord(srv.sessions.recordPath)
	}
	inventoryBackoffMax := time.Duration(httptransport.CapacityLimit(capacity.CacheSessionInventory)) * time.Second
	inventoryBackoffFirst := min(app.ScreenBackoffFirst, inventoryBackoffMax)
	for _, host := range inventory.Terminals {
		if configurable, ok := host.(interface {
			SetInventoryBackoff(time.Duration, time.Duration)
		}); ok {
			configurable.SetInventoryBackoff(inventoryBackoffFirst, inventoryBackoffMax)
		}
	}
	// An iTerm2 that stops answering Apple Events writes one diagnosis into
	// this daemon's own logs directory (docs/limits.md N64).
	terminal.ConfigureITermStall(filepath.Join(cfg.Dir, logs.DirName), terminal.StallLimits{
		Failures:     int(httptransport.CapacityLimit(capacity.ITermStallFailures)),
		Diagnoses:    int(httptransport.CapacityLimit(capacity.ITermStallDiagnoses)),
		Cooldown:     time.Duration(httptransport.CapacityLimit(capacity.ITermStallCooldown)) * time.Second,
		SectionBytes: int(httptransport.CapacityLimit(capacity.ITermStallSectionBytes)),
		Step:         time.Duration(httptransport.CapacityLimit(capacity.ITermStallStepSeconds)) * time.Second,
	})
	// The iTerm2 scan switch follows the settings file from the first
	// reading on; a write that names it moves it again (settings.go).
	if v, err := daemonports.SettingsFile(cfg.Dir).Read(); err == nil {
		daemonports.ApplyITermScan(v)
	} else {
		terminal.SetITermIntegration(false)
		log.Printf("settings: could not read iTerm2 consent; integration stays off: %v", err)
	}
	srv.ReadingSource().Observe(func(ctx context.Context, inv session.Inventory) {
		if err := app.ReconcileWorkflowLaunches(ctx, &srv.store.Work.Workflow, inv); err != nil {
			log.Printf("workflow launch reconciliation: %v", err)
		}
		if err := app.ReconcileSquadLaunches(ctx, squadstore.NewLaunch(srv.store.DB()), srv.cfg.Dir, inv); err != nil {
			log.Printf("squad launch reconciliation: %v", err)
		}
	})
	inventory.Held.SetLimits(httptransport.CapacityLimit(capacity.ScreensCaptureSlots),
		httptransport.CapacityLimit(capacity.CacheTerminalScreens))
	if srv.agents != nil {
		srv.agents.SetLimit(httptransport.CapacityLimit(capacity.CacheBackgroundAgents))
	}
	inventory.Activity.SetLimit(httptransport.CapacityLimit(capacity.SessionsActivityReads))
	if h, ok := inventory.Identity.(*transcript.Host); ok {
		h.Titles().SetLimit(httptransport.CapacityLimit(capacity.CacheTranscriptTitles))
		h.Movements().SetLimit(httptransport.CapacityLimit(capacity.CacheSessionActivity))
	}
}

func (s *Server) StartScheduler(ctx context.Context) {
	go s.store.MaintainEvery(ctx, store.ReferenceImageSweepIntervalLimit)
	s.Server.StartScheduler(ctx)
}

func (s *Server) Serve(ln net.Listener) error {
	// The serving lifetime owns the bounded reclaim worker.
	if screens := s.sessions.screens(); screens != nil {
		ctx, cancel := context.WithTimeout(s.background, 30*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if taken := screens.Reclaim(ctx); len(taken) > 0 {
				log.Printf("live screens: took back %d pipe(s) from a previous run: %v", len(taken), taken)
			}
		}()
		defer func() { cancel(); <-done }()
	}
	return s.Server.Serve(ln)
}

func newProjectAssistantsBroker(b *orchestrator.Broker) *projectassistants.BrokerPort {
	if b == nil {
		return nil
	}
	workPort := &apppa.WorkBrokerPort{
		Actions: b,
		Events: func() brokerstate.BrokerEventRepository {
			if b.Ledger == nil || b.Ledger.Store == nil {
				return nil
			}
			return b.Ledger.Store.Events
		},
	}
	if b.Ledger != nil {
		workPort.Ledger = b.Ledger
	}
	if b.Coordination != nil {
		workPort.Coordination = b.Coordination
	}
	if b.Bots != nil {
		workPort.Bots = b.Bots
	}
	hostPort := &projectassistanthost.BrokerPort{
		Work: workPort,
		Outbox: func() brokerstate.BrokerOutboxRepository {
			if b.Ledger == nil || b.Ledger.Store == nil {
				return nil
			}
			return b.Ledger.Store.Outbox
		},
		HasStore: func() bool {
			return b.Ledger != nil && b.Ledger.Store != nil
		},
	}
	if b.Bots != nil {
		hostPort.Bots = b.Bots
	}
	port := &projectassistants.BrokerPort{
		Host: hostPort,
		MessageSourceLabel: func(sender session.Session) string {
			if b.Host == nil || b.Host.Sessions == nil {
				return ""
			}
			return b.Host.Sessions.MessageSourceLabel(sender)
		},
		RunRecorded: b.RunRecorded,
	}
	if b.Bots != nil {
		port.ReportViewing = b.Bots.ReportViewing
	}
	return port
}
