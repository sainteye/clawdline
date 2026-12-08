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
	"github.com/sainteye/clawdline/internal/domain/ledger"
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

func progressEvent(note ledger.BrokerNote) contract.BrokerProgressEvent {
	return contract.BrokerProgressEvent{Seq: note.Seq, TaskID: note.TaskID, Note: note.Note, At: note.At.Unix()}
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
	return &Server{
		cfg: cfg, store: st, ext: bindings, SessionProviders: bindings.sessions.Providers(),
		background: background, cancelBackground: cancel,
	}, nil
}

// BackgroundContext ends when the daemon starts closing.
func (s *Server) BackgroundContext() context.Context { return s.background }

// Close stops the daemon's workers and modules before closing their shared store.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.cancelBackground()
		moduleErr := s.Server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		graphErr := StopCodeGraph(s, ctx)
		if graphErr != nil {
			graphErr = fmt.Errorf("codegraph: shutdown cleanup did not finish: %w", graphErr)
		}
		StopGitHub(s)
		resourceErr := CloseTaskResources(s)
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

	if ag := antigravityService(srv); ag != nil {
		ag.BindTerminals(processes, identity, hosts)
		hosts = append(hosts, ag.Terminal())
	}
	inventory.Terminals = hosts
	inventory.SquadRole = func(ctx context.Context, row session.Session) string {
		return sessionSquadRole(srv, ctx, row)
	}
	isolated := config.Isolated()
	inventory.DiscoverExternal = func() bool {
		if isolated {
			// A live process can name an open rollout outside the provider home.
			return false
		}
		v, err := settingsFile(srv).Read()
		// An unreadable preference must not broaden discovery.
		return err == nil && v.SessionAutoDiscovery()
	}
	srv.ConfigureInventory(inventory)
	if srv.agents != nil {
		srv.agents.SetRecord(func(item session.Session) string {
			return recordPath(srv, item)
		})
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
	if v, err := settingsFile(srv).Read(); err == nil {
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
	setSubagentLimit(srv, httptransport.CapacityLimit(capacity.CacheBackgroundAgents))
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

func (s *Server) reading(ctx context.Context) session.Inventory {
	return s.SessionProviders.Reading(ctx)
}

func (s *Server) freshReading(ctx context.Context) session.Inventory {
	return s.SessionProviders.FreshReading(ctx)
}
