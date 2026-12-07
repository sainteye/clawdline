package daemon

import (
	"context"
	"fmt"
	"log"
	"net"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/logs"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type brokerProgress struct{ broker *orchestrator.Broker }

func (p brokerProgress) SubscribeProgress() (<-chan contract.BrokerProgressEvent, func()) {
	notes, unsubscribe := p.broker.SubscribeProgress()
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
	notes, err := p.broker.RecentProgress(ctx)
	if err != nil {
		return nil, err
	}
	events := make([]contract.BrokerProgressEvent, 0, len(notes))
	for _, note := range notes {
		events = append(events, progressEvent(note))
	}
	return events, nil
}

func progressEvent(note store.BrokerNote) contract.BrokerProgressEvent {
	return contract.BrokerProgressEvent{Seq: note.Seq, TaskID: note.TaskID, Note: note.Note, At: note.At.Unix()}
}

// Server owns the daemon runtime and its HTTP transport.
type Server struct {
	*httptransport.Server
	*daemonports.SessionProviders
	sessionAssembly
	coordinationAssembly
	productAssembly
	machineAssembly

	cfg                 config.Config
	store               *store.Store
	broker              *orchestrator.Broker
	lifecycle           daemonports.SessionLifecycleService
	agents              daemonports.SubagentsPort
	bootID              daemonports.BootIDFunc
	desktopCapabilities daemonports.DesktopCapabilitiesFunc
	ext                 *featureBindings
}

type sessionAssembly struct{ server *Server }
type coordinationAssembly struct{ server *Server }
type productAssembly struct{ server *Server }
type machineAssembly struct{ server *Server }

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
}

func newAssembly(cfg config.Config, bindings *featureBindings) (*Server, error) {
	st, err := store.Open(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("could not open the store at %s: %w", cfg.Dir, err)
	}
	srv := &Server{cfg: cfg, store: st, ext: bindings, SessionProviders: bindings.sessions.Providers()}
	srv.sessionAssembly.server = srv
	srv.coordinationAssembly.server = srv
	srv.productAssembly.server = srv
	srv.machineAssembly.server = srv
	return srv, nil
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

	if ag := srv.antigravityService(); ag != nil {
		ag.BindTerminals(processes, identity, hosts)
		hosts = append(hosts, ag.Terminal())
	}
	inventory.Terminals = hosts
	inventory.SquadRole = srv.sessionSquadRole
	isolated := config.Isolated()
	inventory.DiscoverExternal = func() bool {
		if isolated {
			// A live process can name an open rollout outside the provider home.
			return false
		}
		v, err := srv.settingsFile().Read()
		// An unreadable preference must not broaden discovery.
		return err == nil && v.SessionAutoDiscovery()
	}
	srv.ConfigureInventory(inventory)
	if srv.agents != nil {
		srv.agents.SetRecord(srv.recordPath)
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
	if v, err := srv.settingsFile().Read(); err == nil {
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
	srv.setSubagentLimit(httptransport.CapacityLimit(capacity.CacheBackgroundAgents))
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
	if screens := s.sessionScreens(); screens != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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

func (s *Server) reading(ctx context.Context) session.Inventory {
	return s.SessionProviders.Reading(ctx)
}

func (s *Server) freshReading(ctx context.Context) session.Inventory {
	return s.SessionProviders.FreshReading(ctx)
}
