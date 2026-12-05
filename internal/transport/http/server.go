// Package http is an inbound adapter: it decodes requests, authenticates them
// and calls application commands. It owns no domain state, and nothing in
// internal/domain may import it.
package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/antigravitylaunch"
	"github.com/sainteye/clawdline/internal/adapters/antigravityproject"
	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/githubissues"
	"github.com/sainteye/clawdline/internal/adapters/healthupload"
	"github.com/sainteye/clawdline/internal/adapters/logs"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/projectlinks"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	psync "github.com/sainteye/clawdline/internal/adapters/projectsync"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/adapters/skillmenu"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/modelcatalog"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/connectionhealth"
	"github.com/sainteye/clawdline/internal/domain/copilot"
	"github.com/sainteye/clawdline/internal/domain/icon"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/projectsync"
	"github.com/sainteye/clawdline/internal/domain/retryonce"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

type Server struct {
	workClose        workAutoClose
	questionAnalysis copilotQuestionBook
	// recaps keeps each Session's forked recap (session_recaps.go).
	recaps            *recapBook
	projectAssistants projectAssistantServer
	// botAgents replaces the Bot host's agent registry in tests; nil reads the host.
	botAgents func(conversationID string) (projectassistanthost.AgentCaller, bool)
	// The daemon's one model catalog (model_catalog.go). The two func fields
	// are private fixture seams; production reads the installed agents.
	modelCatalogOnce    sync.Once
	modelCatalogService *modelcatalog.Service
	modelCatalogNative  func(string) []mc.Model
	modelCatalogProbe   func(context.Context, string) (pa.ConfigurationCatalog, error)
	voiceWorkMu         sync.Mutex
	voiceWorkWake       uint64
	voiceWorkSessions   []copilotDecisionSession
	voiceWorkContracts  json.RawMessage
	voiceWorkRunning    bool
	voiceWorkContext    context.Context
	codegraphMu         sync.Mutex
	browserMu           sync.Mutex
	browserBridge       *browserbridge.Bridge
	browserProfiles     *browserbridge.Profiles
	// browserRelaunched is the extension version the test Chrome was last
	// relaunched for (browser_upkeep.go); guarded by browserMu.
	browserRelaunched string
	// computerCtl is the computer-control bridge and its seams (computer.go).
	computerCtl               computerState
	codegraphFactory          func(enabled func() bool) CodeGraphPort
	codegraphPort             CodeGraphPort
	githubMu                  sync.Mutex
	githubConn                *githubissues.Connection
	jira                      JiraPort
	issueSync                 *issueSyncWorker
	claudeRemote              ClaudeRemotePort
	bootID                    BootIDFunc
	desktopCapabilities       DesktopCapabilitiesFunc
	treeBytes                 TreeBytesFunc
	opsMu                     sync.Mutex
	opsDocSvc                 *app.OpsDocuments
	opsDocsFactory            func(token func(context.Context) string) OpsDocsPort
	opsDocsPort               OpsDocsPort
	transcriptBaselines       transcriptBaselines
	antigravityProjectMu      sync.Mutex
	antigravityProjectOwner   atomic.Pointer[antigravityproject.Manager]
	antigravityPolicyInputs   atomic.Pointer[antigravityPolicyInputs]
	antigravityRuntimeMu      sync.Mutex
	antigravityRuntimeStarted bool
	antigravityInstallation   func(context.Context) antigravity.Installation
	antigravityBridge         atomic.Pointer[antigravity.Bridge]
	antigravityLaunchStore    atomic.Pointer[antigravitylaunch.Store]
	antigravityLaunchMu       sync.Mutex
	cfg                       config.Config
	// routeStats counts every API call by route and caller (route_stats.go).
	routeStats      *routeStats
	routeStatsOnce  sync.Once
	viewerMu        sync.Mutex
	viewer          *adaptercloud.ViewerClient
	viewerSignature string
	viewerCancel    context.CancelFunc
	// cloudReload replaces the live Cloud line after local onboarding changes
	// its identity or enabled switch. It is installed by serve, never by a
	// remote Cloud request.
	cloudReload  func() error
	cloudLoginMu sync.Mutex
	cloudLogin   cloudLoginAttempt
	// connectionHealth is the daemon's per-boot connection-health runtime
	// (connection_health.go); nil when monitoring is off.
	connectionHealth *connectionhealth.Runtime
	// connectionHealthStore is the durable copy of its journal, once opened
	// off the startup path (connection_health.go); nil before.
	connectionHealthStore atomic.Pointer[durableHealth]
	// connectionHealthUpload reads the health uploader's status, once set.
	connectionHealthUpload atomic.Pointer[func() healthupload.Status]
	// version is this build as `clawdline version` prints it, for /v1/health
	// (SetVersion). Empty leaves `version` out of the answer.
	version        string
	inventory      app.Inventory
	store          *store.Store
	secretHandoffs *app.SecretHandoffs
	// Tests can supply a machine identity without starting a Cloud link.
	executionMachineID string

	// Private fixture seam for a policy/metadata change just before publication.
	projectAssistantTargetsBeforePublish func()

	// replaceMachineItemReceipt is a test seam for a failed post-create
	// receipt refinement. Nil uses the durable store implementation.
	replaceMachineItemReceipt func(context.Context, store.ReceiptKey, store.ReceiptAnswer) error
	antigravityOwnedMu        sync.Mutex
	antigravityOwnedCtx       context.Context
	antigravityOwnedCancel    context.CancelFunc
	antigravityOwnedAuto      bool
	antigravitySessions       atomic.Pointer[antigravitysession.Host]
	grokSessions              atomic.Pointer[antigravitysession.Host]
	terminals                 []ports.TerminalHost
	// closes is the Sessions' own closes waiting for their turn to end
	// (agent_close_schedule.go).
	closes closeSchedule
	// facts holds the model and spend read out of each record, keyed on the
	// file's size and time, so the status line's minute-by-minute read of an
	// unchanged session opens nothing.
	facts *transcript.RecordFacts
	// liveContext is each Session's window reading for its list row, renewed
	// from a short tail at most every LiveContextRefreshSecondsLimit.
	liveContext *liveContext
	// icons derives each project's mark by the same rules the Swift app uses,
	// reading the same registry, so the two draw the same creature.
	icons *icon.Registry
	// projectSync offers this machine's project settings and mirrors another's.
	projectSync *psync.Service
	// pictures is this daemon's own picture stores, the pasteboard a send
	// lends pictures to, and the Swift app's picture store, read-only.
	pictures pictures
	// thumbs holds the reference-image thumbnails Board cards and to-do rows
	// ask for, at most the `cache.image_thumbs` row's limit of bytes. Nil
	// caches nothing: every thumbnail is drawn when it is asked for.
	thumbs *artifacts.ThumbnailCache
	// skillMenu holds each session's slash-menu skills for five minutes
	// (skills.go), at most the `cache.session_skills` row's limit of them.
	skillMenu      *skillmenu.Cache
	skillInstaller SkillInstallPort
	// skillMu serialises installs of the clawdline skill.
	skillMu sync.Mutex
	// links holds where each project can be opened (links.go), one reading per
	// working directory, at most the `cache.session_links` row's limit of
	// them. A held reading is served however old it is and refreshed behind
	// the request, so the walk's one subprocess is never on a request a person
	// is waiting on twice.
	links *projectlinks.Cache
	// agents reads provider-native background threads. Broker children are
	// already first-class records and are joined with these in the console.
	agents SubagentsPort
	// lastScreen is the sessions the last list was built from, so a task list
	// can place a task under its root without scanning the machine again.
	lastScreen atomic.Pointer[screenReading]
	// screens is the one owner of this daemon's `pipe-pane` state: who is
	// watching which terminal, and the leases that decide whether a pipe stays
	// on a pane. Nothing else may attach or detach one.
	screens *app.Screens
	// readings is the one producer of this machine's session reading. Every
	// loop that used to scan for itself — the event stream, the Cloud
	// publisher, the broker's beat — reads it instead, and each says whether
	// it may be answered from the held reading (`reading`) or must have one
	// taken for it (`freshReading`). See internal/app/inventory_reading.go.
	readings *app.InventoryReading
	// restore records which conversations this boot has open, from every
	// scan readings takes, and offers the previous boot's back
	// (session_restore.go, docs/session-restore.md).
	restore *app.SessionRestore
	// archive is the record of the Sessions a person archived: closed to give
	// their memory back, and resumable again (session_archive.go,
	// docs/session-archive.md).
	archive *app.SessionArchive
	// listsProducer builds the session list and the first task page once per
	// tick for every stream, the route and the Cloud publisher (producer.go).
	// Made on first use by lists().
	listsOnce     sync.Once
	listsProducer *listProducer
	// executions remembers what observeExecutions last committed, so an
	// unchanged scan does not open a write transaction (execution_memo.go).
	executions executionMemo
	// projectKeys holds each working directory's Project key for the
	// session list's `project_key` (project_keys.go).
	projectKeys projectKeyCache
	// signInChecks caches proven signed-in CLI probes per binary stamp
	// (start_auth_cache.go) so repeated Session starts skip redundant subprocesses.
	signInChecks signInCheckCache
	// turns keeps each working session's turn start steady across readings,
	// so `working_since` is a change only when a new turn starts (sessions.go).
	turns workingClock
	// screenBus carries a moved screen's revision to every open event stream.
	screenBus         *screenBus
	promptSuggestions *promptSuggestions
	// broker is the loop from a root asking for work to a child reporting that
	// the work is done: /v1/orchestrator/*. It owns this daemon's own task
	// records — the Swift store is read for the Swift app's tasks and never
	// written (plan.md §4).
	broker *orchestrator.Broker
	// Quota metadata readers are shared by every paired browser on this daemon.
	doctor               DoctorPort
	doctorBusy           atomic.Bool
	botShellEnv          ports.BotShellEnvironment
	providerQuotaOnce    sync.Once
	providerQuotaService *providerquota.Service
	// update is the update check behind GET /v1/update (update.go), made on
	// first use; StartScheduler starts its background refresh.
	update     *updatecheck.Checker
	updateOnce sync.Once
	// releaseUpdate is set by tests or resolved via releaseUpdateOnce (update.go).
	releaseUpdate     *updater.Daemon
	releaseUpdateOnce retryonce.Once[*updater.Daemon]
	// devStanding is the last answer of update_dev_standing.go, for the one
	// pair of commits it was asked about.
	devStanding      devStandingMemo
	machineUsage     MachineUsagePort
	reclaimSummaryMu sync.Mutex
	reclaimSummaryAt time.Time
	reclaimSummary   contract.MachineReclaimSummary
	storageBreakdown storageBreakdownState
	// pulse is the scheduler's own account of its last pass, read by
	// /v1/diagnostics.
	pulse atomic.Pointer[schedules.Pulse]
	tick  time.Duration
	// retired counts the calls the retired workflow route still gets
	// (workflow.go), for /v1/diagnostics.
	retired retiredWorkflow
	// planIntent is the paid model seam behind /v1/intents. Tests replace it
	// with a deterministic draft and never spend an account's quota.
	planIntent func(context.Context, string, []planner.Place, []string) (contract.IntentDraft, error)
	// nameSession is the paid model seam behind /v1/sessions/{id}/smart-title.
	// firstSessionRequest is the record-reading seam before it. Tests replace
	// both, so verification never consumes an assistant account's quota.
	nameSession func(context.Context, string, string) (string, error)
	// suggestPersona is the paid model seam behind the explicit Board button.
	// Tests replace it, so verification never consumes an assistant account.
	suggestPersona      func(context.Context, planner.PersonaRequest, string) (planner.PersonaSuggestion, error)
	draftRole           func(context.Context, string, string) (planner.RoleDraft, error)
	firstSessionRequest func(session.Session) (string, error)
	sessionTailRead     func(session.Session) (transcript.Page, error)
	intentContext       func(context.Context) ([]planner.Place, []string)
	intentMu            sync.Mutex
	intentRun           sync.Mutex
	intentQueued        int
	// pairAgent is the dispatch seam behind /v1/cloud/pairing/agent: nil is
	// the broker's own DispatchPairingAgent. Tests replace it so that they read
	// the brief without opening a terminal.
	pairAgent func(context.Context, orchestrator.PairingAgentRun) (orchestrator.Dispatched, error)
	// pairAgentTask is the record-reading seam behind
	// /v1/cloud/pairing/agent/<task_id>: nil reads the broker's own record.
	pairAgentTask func(context.Context, string) (orchestrator.Record, error)
	// squadPlace is the known-place lookup seam. A real request resolves only
	// places the machine knows; tests substitute a bounded catalog.
	squadPlace  func(context.Context, string) (projects.Scope, bool)
	squadPlaces func(context.Context) []projects.Place
	// Root wires a per-Session capability verifier here. Nil fails closed.
	squadActor func(*http.Request) (squad.Actor, error)
	// term is the terminal routes' service and its seams (terminals.go).
	term terminalState
}

// servedBy names which implementation answered. It is how a reader tells this
// daemon from the Swift app that held the same port until 2026-09-19, in a
// transcript, a log or a capture taken while both existed.
const servedBy = "clawdline-go"

func New(cfg config.Config, opts ...Option) (*Server, error) {
	// A store that cannot be opened is a refusal at startup, not a daemon that
	// runs without durability and discovers it later.
	st, err := store.Open(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("could not open the store at %s: %w", cfg.Dir, err)
	}
	icons, err := icon.NewRegistryWithOverrides(cfg.Dir)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("could not open project icons: %w", err)
	}
	mirror, err := projectsync.OpenMirror(cfg.Dir)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("could not open the project mirror: %w", err)
	}
	icons.SetMirror(mirrorLookup(mirror))
	hosts := terminal.Hosts()
	terminal.ConnectTerminalServer(hosts, cfg.Dir)
	identity := transcript.NewHost()
	processes := process.New()
	processes.RemoteControl = identity.RemoteControlSession
	srv := &Server{
		store:          st,
		secretHandoffs: app.NewSecretHandoffs(),
		cfg:            cfg,
		terminals:      hosts,
		facts:          transcript.NewRecordFacts(),
		liveContext:    newLiveContext(),
		icons:          icons,
		pictures:       newPictures(cfg.Dir),
		thumbs:         artifacts.NewThumbnailCache(int(CapacityLimit(capacity.CacheImageThumbs))),
		skillMenu:      skillmenu.NewCache(),
		links:          projectlinks.NewCache(),
		inventory: app.Inventory{
			Process:   processes,
			Terminals: hosts,
			Identity:  identity,
			Screen:    terminal.NewScreens(hosts...),
			// The list's screens are held and refreshed behind the answer; the
			// live reader above stays what a keystroke and the broker read.
			Held: app.NewHeldScreens(terminal.NewScreens(hosts...)),
			// And the bound on how many of its rows one reading may ask an
			// activity time of.
			Activity: app.NewActivityReads(),
		},
	}
	srv.applyOptions(opts)
	hosts = append(hosts, ownedAntigravityTerminal{srv})
	srv.terminals = hosts
	srv.inventory.Terminals = hosts
	srv.inventory.SquadRole = srv.sessionSquadRole
	// Inventory, actions and native identity share actual backend instances.
	srv.wireAntigravity()
	isolated := config.Isolated()
	srv.inventory.DiscoverExternal = func() bool {
		if isolated {
			// A live process can name an open rollout outside the provider home.
			return false
		}
		v, err := srv.settingsFile().Read()
		// An unreadable preference must not broaden discovery.
		return err == nil && v.SessionAutoDiscovery()
	}
	// Background agents resolver is wired when WithSubagents provides a reader.
	localPlanner := planner.New()
	localPlanner.Timeout = time.Duration(CapacityLimit(capacity.IntentPlannerSeconds)) * time.Second
	srv.planIntent = localPlanner.Draft
	srv.nameSession = localPlanner.Name
	srv.draftRole = localPlanner.DraftRole
	// One producer in front of it, so three loops are one scan.
	srv.readings = app.NewInventoryReading(func(ctx context.Context) session.Inventory { return srv.inventory.Read(ctx) }, 0)
	srv.readings.SetRetentionAge(CapacityLimit(capacity.CacheSessionInventory))
	recapPlanner := planner.New()
	recapPlanner.Timeout = maxSessionRecapDuration
	srv.recaps = newRecapBook(cfg.Dir, recapPlanner.Recap, func() string {
		v, err := srv.readCopilot()
		if err != nil {
			return copilot.RecapOff
		}
		return v.Effective().SessionRecaps
	}, srv.recordPath)
	srv.recaps.language = srv.productLanguage
	srv.readings.Observe(srv.recaps.Observe)
	srv.readings.SetAnswerAge(CapacityLimit(capacity.CacheSourceAnswer))
	inventoryBackoffMax := time.Duration(CapacityLimit(capacity.CacheSessionInventory)) * time.Second
	inventoryBackoffFirst := min(app.ScreenBackoffFirst, inventoryBackoffMax)
	for _, host := range srv.inventory.Terminals {
		if configurable, ok := host.(interface {
			SetInventoryBackoff(time.Duration, time.Duration)
		}); ok {
			configurable.SetInventoryBackoff(inventoryBackoffFirst, inventoryBackoffMax)
		}
	}
	// An iTerm2 that stops answering Apple Events writes one diagnosis into
	// this daemon's own logs directory (docs/limits.md N64).
	terminal.ConfigureITermStall(filepath.Join(cfg.Dir, logs.DirName), terminal.StallLimits{
		Failures:     int(CapacityLimit(capacity.ITermStallFailures)),
		Diagnoses:    int(CapacityLimit(capacity.ITermStallDiagnoses)),
		Cooldown:     time.Duration(CapacityLimit(capacity.ITermStallCooldown)) * time.Second,
		SectionBytes: int(CapacityLimit(capacity.ITermStallSectionBytes)),
		Step:         time.Duration(CapacityLimit(capacity.ITermStallStepSeconds)) * time.Second,
	})
	// The iTerm2 scan switch follows the settings file from the first
	// reading on; a write that names it moves it again (settings.go).
	if v, err := srv.settingsFile().Read(); err == nil {
		applyITermScan(v)
	} else {
		terminal.SetITermIntegration(false)
		log.Printf("settings: could not read iTerm2 consent; integration stays off: %v", err)
	}
	srv.restore = srv.newSessionRestore()
	srv.archive = srv.newSessionArchive()
	srv.readings.Observe(srv.restore.Observe)
	srv.readings.Observe(func(ctx context.Context, inv session.Inventory) {
		if err := app.ReconcileWorkflowLaunches(ctx, srv.store, inv); err != nil {
			log.Printf("workflow launch reconciliation: %v", err)
		}
		if err := app.ReconcileSquadLaunches(ctx, srv.store, srv.cfg.Dir, inv); err != nil {
			log.Printf("squad launch reconciliation: %v", err)
		}
	})
	srv.squadActor = func(r *http.Request) (squad.Actor, error) {
		bound, ok, err := srv.store.AuthenticateSquadActor(r.Context(), r.Header.Get(squadSessionCapabilityHeader))
		if err != nil {
			return squad.Actor{}, err
		}
		if !ok {
			return squad.Actor{}, squad.ErrActorUnverified
		}
		return squad.Actor{Verified: true, DefinitionID: bound.DefinitionID, ScopeID: bound.ScopeID}, nil
	}
	srv.inventory.Held.SetLimits(CapacityLimit(capacity.ScreensCaptureSlots),
		CapacityLimit(capacity.CacheTerminalScreens))
	// The transcript caches and the skills cache hold their register rows' limits.
	srv.skillMenu.SetLimit(CapacityLimit(capacity.CacheSessionSkills))
	srv.links.SetLimit(CapacityLimit(capacity.CacheSessionLinks))
	srv.setSubagentLimit(CapacityLimit(capacity.CacheBackgroundAgents))
	srv.inventory.Activity.SetLimit(CapacityLimit(capacity.SessionsActivityReads))
	if h, ok := srv.inventory.Identity.(*transcript.Host); ok {
		h.Titles().SetLimit(CapacityLimit(capacity.CacheTranscriptTitles))
		h.Movements().SetLimit(CapacityLimit(capacity.CacheSessionActivity))
	}
	// The live screens, and the FIFO directory that is their ownership record.
	// A pane this daemon piped and did not take back is a `%N.fifo` left in
	// there, which is why the directory is under this daemon's own state and
	// not under a temporary one somebody else may empty.
	srv.broker = newBroker(srv)
	if err := srv.broker.EnableTaskResources(); err != nil {
		log.Print("task resources: ownership root unavailable; new heavy work remains fenced")
	}
	srv.screenBus = newScreenBus()
	screenDir := filepath.Join(cfg.Dir, "screens")
	srv.screens = app.NewScreens(hosts, terminal.NewPaneSignal(screenDir, terminal.NewTmux()),
		srv.screenBus.publish)
	srv.promptSuggestions = srv.newPromptSuggestions(localPlanner)
	srv.reloadPromptSuggestions()
	srv.projectSync = srv.newProjectSync(mirror)
	srv.workClose.reviewSettled = srv.workReviewSettled
	return srv, nil
}

// reading is this machine's last bounded display list while its next scan runs.
//
// Every route that draws or projects rows reads this. A prior row beyond
// app.InventoryTTL is marked unverified while one scan serves the console,
// Cloud publisher and broker's pass instead of three separate scans.
func (s *Server) reading(ctx context.Context) session.Inventory {
	if s.readings == nil {
		return s.inventory.Read(ctx)
	}
	if t, ok := app.ReadingSince(ctx); ok {
		return s.readings.Since(ctx, t)
	}
	return s.readings.Fast(ctx)
}

// freshReading is a reading taken for this call.
//
// It is for the two callers that decide something from it rather than draw it:
// the broker's beat, which settles a task and closes a session when a child's
// tab is no longer there, and a person's action, which names a session and
// then types into it. Neither may be answered from a snapshot that had already
// finished before they asked (docs/design-decisions.md D05 ③).
func (s *Server) freshReading(ctx context.Context) session.Inventory {
	if s.readings == nil {
		return s.inventory.Read(ctx)
	}
	return s.readings.Fresh(ctx)
}

func (s *Server) Handler() http.Handler {
	// Every route is behind the gate, with no exception for loopback: see gate.go.
	// Outside it, every call is counted by route and caller (route_stats.go).
	gate := s.gate()
	mux := http.NewServeMux()
	stats := s.routeStatsTable()
	wrap := func() http.Handler {
		return stats.countRoutes(mux, gate.wrap(noteCaller(s.withDocuments(boundBodies(mux)))))
	}
	for _, rt := range s.routeTable() {
		mux.HandleFunc(rt.Pattern, rt.handle)
	}
	// A route this daemon does not own answers by name (notImplemented).
	if root := WebRoot(); root != "" {
		mux.Handle("/app/", newPage(root))
		// The home-screen shell in front of the console (pwa.go): the
		// launch images are drawn, and everything else there is a file in
		// the bundle that `page` already serves.
		mux.Handle("/", s.withPWA(&fallback{page: newPage(root), miss: s.notImplemented}))
		return wrap()
	}
	// No web root is not a route this daemon has yet to write: `/` is its
	// own, and it was not told where the files are. The page says that by
	// name (no_web_root); an unowned /v1 route still says not_implemented.
	mux.Handle("/", &fallback{page: newPage(""), miss: s.notImplemented})
	return wrap()
}

// health is the first route this daemon owns. It answers for itself and says so,
// so that a reader can tell which of the two daemons replied.
//
// It is on the gate's open list, so it says nothing but that: no path, no
// port, nothing about the work. What a person diagnosing this machine wants is
// at /v1/diagnostics, behind this machine's own token.
//
// Two answers are about the door rather than the machine, and the Swift page
// reads both (net/live.js `check`): `authed`, whether the credential this
// request carried is one this machine lets in — the one way a page can tell
// "not let in" from "not running", since an event stream fails without a
// reason — and `password`, whether there is a password door to offer. Both
// come from the gate that judged this very request.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := accessOf(r)
	h := contract.Health{
		OK:         true,
		ServedBy:   servedBy,
		At:         time.Now().Unix(),
		Authed:     a.verdict.Allowed,
		LocalOwner: a.verdict.Allowed && a.verdict.Local && !cloud.ViaCloud(r.Context()),
		Password:   a.gate != nil && a.gate.auth != nil && a.gate.auth.HasPassword(),
		Version:    s.version,
		APILevel:   APILevel,
	}
	s.brokerHealth(&h)
	s.capacityHealth(&h)
	writeJSON(w, h)
}

// diagnostics is what health used to say about this process: where its state
// is, which ports it holds, and the clock's last pass. Only this machine's own
// token reads it — a paired phone has no use for a path on this disk.
func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "Diagnostics are read with GET.")
		return
	}
	if !requireLocal(w, r) {
		return
	}
	broker := s.brokerDiagnostics(r.Context())
	capacity, capacityOK := s.capacityDiagnostics()
	writeJSON(w, contract.Diagnostics{
		OK:        (broker == nil || !broker.Beat.Stalled) && capacityOK,
		Broker:    broker,
		Capacity:  capacity,
		Console:   consoleReading(WebRoot()),
		Platform:  s.platformDiagnostics(r.Context()),
		Proposals: s.proposalDiagnostics(r.Context()),
		Routes:    s.routeStatsTable().reading(),
		Scheduler: s.schedulerPulse(),
		Terminals: s.terminalDiagnostics(),
		ServedBy:  servedBy,
		Port:      int64(s.cfg.Port),
		Usage:     s.usageDiagnostics(),
		Dir:       s.cfg.Dir,
		At:        time.Now().Unix(),
	})
}

// StartScheduler runs the clock that fires stored templates. It is started by
// the daemon rather than by the first request, because a schedule nobody
// happens to visit is still due.
func (s *Server) StartScheduler(ctx context.Context) {
	tick := schedulerTick()
	s.tick = tick
	go schedules.Scheduler{
		Book:   s.scheduleBook(),
		Tick:   tick,
		Report: func(p schedules.Pulse) { s.pulse.Store(&p) },
	}.Run(ctx)
	log.Printf("scheduler ticking every %s", tick)
	// Reference-image files no row names: swept at Open, then on this clock.
	// Events past their retention: pruned now, then on the same clock.
	go s.store.MaintainEvery(ctx, store.ReferenceImageSweepIntervalLimit)
	go s.maintainBotRuntimeOrphans(ctx)
	go s.maintainSessionBoardActivity(ctx, tick)
	go s.maintainProjectMemory(ctx)
	// Whether this machine trails the cloud's latest build: read now and on
	// its own clock, so GET /v1/update never waits on the network.
	go s.runUpdateCheck(ctx)
	// One daemon.log line an hour counting the osascript runs behind it, so
	// a week with iTerm2 scanning off can be compared with one with it on.
	go runOsascriptReport(ctx, osascriptReportPeriod)
}

// schedulerTick is the clock's period: a minute, or CLAWDLINE_NEXT_TICK. The
// capacity beat keeps the same one (docs/limits.md §4.6).
func schedulerTick() time.Duration {
	if v := os.Getenv("CLAWDLINE_NEXT_TICK"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return time.Minute
}

// schedulerPulse is what /v1/diagnostics says about the clock.
//
// Before the first pass there is no `at`, and that absence is the honest
// answer: a daemon thirty seconds old has not had a pass yet, and reporting a
// zero timestamp would read as a pass in 1970.
func (s *Server) schedulerPulse() contract.SchedulerPulse {
	out := contract.SchedulerPulse{TickSeconds: int64(s.tick / time.Second)}
	p := s.pulse.Load()
	if p == nil {
		return out
	}
	out.At = p.At.Unix()
	out.Considered = int64(p.Considered)
	out.Due = int64(p.Due)
	out.Fired = int64(p.Fired)
	out.Note = p.Note
	return out
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// fallback serves the console where it can and names what it cannot, so the
// list of unimplemented routes is produced by running the real client rather
// than by guessing at it.
type fallback struct {
	page *page
	miss http.HandlerFunc
}

func (f *fallback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(routePath(r), "/v1/") {
		f.miss(w, r)
		return
	}
	f.page.ServeHTTP(w, r)
}

// notImplemented answers a route this daemon does not own yet, by name.
//
// The list of these is exactly what P4 costs, and it is measured rather than
// estimated: run the console against this daemon with nothing behind it and
// read what it asks for.
func (s *Server) notImplemented(w http.ResponseWriter, r *http.Request) { writeNoSuchRoute(w, r) }

// Listen binds the daemon's address, and is the first thing `serve` does.
//
// Binding used to be the last. Everything before it had already run: the
// broker's beat, the cloud line, and a `listening` line in the shared log from a daemon that was
// about to fail to listen. On 2026-09-21 that line was written at 10:52:13 by a
// daemon that never held the port. A daemon that cannot have the port now
// finds out before it has done anything else.
func Listen(cfg config.Config) (net.Listener, error) {
	return net.Listen("tcp", fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
}

// Serve answers on a listener Listen bound.
func (s *Server) Serve(ln net.Listener) error {
	// Construction does not launch subprocesses. Serve owns and joins the
	// bounded reclaim worker, including when the HTTP listener fails early.
	if s.screens != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if taken := s.screens.Reclaim(ctx); len(taken) > 0 {
				log.Printf("live screens: took back %d pipe(s) from a previous run: %v", len(taken), taken)
			}
		}()
		defer func() { cancel(); <-done }()
	}
	addr := ln.Addr().String()
	if s.cfg.Host != "127.0.0.1" && s.cfg.Host != "localhost" {
		// Said out loud, once, in the log a person reads when something is
		// wrong: this daemon is reachable from outside this machine.
		log.Printf("WARNING: binding to %s, which is not loopback", s.cfg.Host)
	}
	log.Printf("clawdline-go listening on http://%s (an unowned route answers 501 not_implemented and names itself)", addr)
	// Directly under `listening`, because that is the line somebody reads
	// after a restart, and whether this address shows a page is the thing
	// they restarted it for.
	log.Print(consoleLogLine(consoleReading(WebRoot())))
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.Serve(ln)
}
