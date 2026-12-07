package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/computer"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// RoutePolicy declares a route's gate admission and write-authorization contract.
type RoutePolicy = routePolicy

// Exported gate policies for vertical feature modules registering routes on Server.
var (
	PolicyDeviceDefault     = policyDeviceDefault
	PolicyOpen              = policyOpen
	PolicyOpenReadOnlyWrite = policyOpenReadOnlyWrite
	PolicyNoStore           = policyNoStore
	PolicyReadOnlyWrite     = policyReadOnlyWrite
	PolicyMachine           = policyMachine
	PolicyMachineHandler    = policyMachineHandler
	PolicySendPeer          = policySendPeer
	PolicyMachineOrSend     = policyMachineOrSend
	PolicyMachineBoard      = policyMachineBoard
	PolicyOrchestrator      = policyOrchestrator
	PolicySquad             = policySquad
	PolicySquadPackages     = policySquadPackages
	PolicyToolLibrary       = policyToolLibrary
	PolicyPush              = policyPush
	PolicyDispatchPolicy    = policyDispatchPolicy
	PolicySessions          = policySessions
	PolicyProjects          = policyProjects
	PolicyProjectAssistants = policyProjectAssistants
	PolicyChartersSubtree   = policyChartersSubtree
	PolicyOrchestratorTasks = policyOrchestratorTasks
	PolicyOrchestratorProps = policyOrchestratorProposals
)

// PolicyLocalOnly constructs a policy restricting writes to this machine's local token.
func PolicyLocalOnly(msg string) RoutePolicy { return policyLocalOnly(msg) }

// PolicyLocalOrSend constructs a policy restricting writes to local token or Send capability.
func PolicyLocalOrSend(msg string) RoutePolicy { return policyLocalOrSend(msg) }

// PolicyMachineOnly constructs a policy restricting writes to the orchestrator credential.
func PolicyMachineOnly(msg string) RoutePolicy { return policyMachineOnly(msg) }

// PolicyMachineOrSendMsg constructs a policy allowing machine or Send capability with a custom refusal message.
func PolicyMachineOrSendMsg(msg string) RoutePolicy { return policyMachineOrSendMsg(msg) }

// RouteSpec pairs one API route pattern with its handler and gate policy.
type RouteSpec struct {
	Route
	Handle http.HandlerFunc
	Policy RoutePolicy
}

// RouteModule supplies a vertical feature's HTTP routes to Server without
// depending on *Server.
type RouteModule interface {
	Routes() []RouteSpec
}

// rawPathModule handles routes whose original path must reach the feature
// before ServeMux cleans it. Its routes still use the normal gate policy.
type rawPathModule interface {
	HandleRawPath(http.ResponseWriter, *http.Request) bool
}

func withRawModulePaths(next http.Handler, modules []RouteModule) http.Handler {
	var handlers []rawPathModule
	for _, module := range modules {
		if raw, ok := module.(rawPathModule); ok {
			handlers = append(handlers, raw)
		}
	}
	if len(handlers) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, handler := range handlers {
			if handler.HandleRawPath(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routeModules() []RouteModule {
	if s.ext != nil {
		return s.ext.modules
	}
	return nil
}

// ComputerService is the narrow bridge interface between the extracted computer
// feature module and remaining in-process callers (Bot host computer access).
type ComputerService interface {
	Bridge() *computerbridge.Bridge
	Driver() computer.Driver
	SetBotLiveness(check func(computer.Actor) bool)
	PersonOperates(r *http.Request) bool
	Close() error
}

// BrowserService connects the browser module to Bot host actions, machine
// settings and Session cleanup while those callers remain in the transport.
type BrowserService interface {
	Profiles() *browserbridge.Profiles
	Policy() (nextconfig.BrowserPolicy, error)
	SetSettings(*nextconfig.File, map[string]any) (nextconfig.Values, error)
	ForgetClosedSession(string)
}

// ConfigOpsHooks connects the extracted configuration module to shared
// Session routes, background workers and diagnostic readings.
type ConfigOpsHooks struct {
	PushSend                 func(context.Context, string, string, string, string, string) (adapterpush.Delivery, error)
	NotificationEnabled      func(string) bool
	ReadModelCatalog         func(string) (mc.Catalog, error)
	ModelOffered             func(string, string) (bool, []string)
	ModelCatalogUsage        func() (int, int64, int)
	SubmitSecretHandoff      func(http.ResponseWriter, *http.Request, string, string, string)
	ClaimSecretHandoff       func(http.ResponseWriter, *http.Request, string)
	SecretPending            func(string, string) bool
	SecretUsage              func() (int64, int64)
	SessionSkills            func(http.ResponseWriter, *http.Request, string)
	SkillsReading            func() capacity.Reading
	PushReading              func() capacity.Reading
	NotificationRulesReading func() capacity.Reading
}

// AntigravityService connects the managed bridge and protocol-owned Sessions
// to the shared inventory, project routes and dispatch paths.
type AntigravityService interface {
	Start(context.Context)
	Close() error
	BindTerminals(*process.PS, *transcript.Host, []ports.TerminalHost)
	Terminal() ports.TerminalHost
	Bindings() ports.AntigravityBindings
	CheckActionPolicy(context.Context, ports.AntigravityBinding) error
	AvailableAssistants() []contract.StartAssistant
	OwnedHost(session.Assistant) *antigravitysession.Host
	OwnedHosts() []*antigravitysession.Host
	OwnedModel(app.Starter, string, string) string
	OwnedStartRefusal(string, error) app.StartRefusal
	OpenOwnedAssistant(context.Context, app.Starter, projects.Place, string, string, []string, string) (session.Session, error)
	OwnedHistory(context.Context, projects.Place, string, string, int) (contract.PastSessionList, error)
	ResumeOwnedAssistant(context.Context, projects.Place, string, string, string) (contract.PlaceResumed, error)
	OpenOwnedChild(context.Context, orchestrator.Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (orchestrator.OwnedChild, error)
	StopOwnedChild(context.Context, string, string, string) error
	ProjectConsent(http.ResponseWriter, *http.Request, string, func([]byte) (string, string, string), func(http.ResponseWriter, int, string, string)) (contract.AntigravityConsentStatus, bool)
	RenewGrokSignIn(context.Context) error
}

// SessionFeaturesHooks connects the feature module to shared Session actions,
// list projections and lifecycle events.
type SessionFeaturesHooks struct {
	SessionTail             func(session.Session) (transcript.Page, error)
	NamingAssistant         func(session.Session) (string, error)
	TitleRoute              func(context.Context, http.ResponseWriter, *http.Request, string, string)
	MachineTitleRoute       func(http.ResponseWriter, *http.Request, string)
	AutomaticTitle          func(context.Context, session.Session)
	NameHandoff             func(orchestrator.Handoff)
	WithOwnTitles           func(ownrecords.Snapshot, time.Time) ownrecords.Snapshot
	DisplayLabel            func(context.Context, session.Session) string
	PublishedLabel          func(session.Session) string
	RecapsOn                func() bool
	RecapFor                func(session.Session) *contract.SessionRecap
	PromptSuggestion        func(session.Session, string, time.Time) *contract.PromptSuggestion
	ReloadPromptSuggestions func()
	WaitTargets             func(context.Context, []*ownrecords.Task, map[string]string, map[string]HeavySlotPlace) ([]contract.SessionWaitTarget, int64)
	Rotation                func(context.Context, session.Session) *contract.SessionRotation
	RunIntent               func(func()) bool
	StartWaiting            func(context.Context)
	CapacityMeasures        func() map[string]func() capacity.Reading
}

// WithSessionFeaturesHooks attaches the operations consumed by shared routes.
func WithSessionFeaturesHooks(hooks SessionFeaturesHooks) Option {
	return func(s *Server) { s.ensureExt().sessionFeatures = hooks }
}

func (s *Server) sessionFeaturesHooks() *SessionFeaturesHooks {
	if s.ext == nil {
		return &SessionFeaturesHooks{}
	}
	return &s.ext.sessionFeatures
}

// serverExtensions holds modular route registrations and lifecycle hooks in a
// single struct pointer so Server does not grow fields as features are wired in.
type serverExtensions struct {
	modules           []RouteModule
	projectAssistants ProjectAssistantRuntime
	extraRoutes       []route
	healthHooks       []func(*contract.Health)
	diagnosticsHooks  []func(context.Context, *contract.Diagnostics)
	backgroundHooks   []func(context.Context)
	closeHooks        []func() error
	computer          ComputerService
	browser           BrowserService
	antigravity       AntigravityService
	schedules         ScheduleService
	squad             SquadRuntime
	startVoiceWork    func(context.Context)
	projectsOps       ProjectsOpsService
	observability     ObservabilityService
	// updateCheckerFactory builds the hosted BUILD.json checker the
	// observability module uses outside a release install (WithUpdateChecker).
	updateCheckerFactory UpdateCheckerFactory
	work                 WorkV2Hooks
	configOps            ConfigOpsHooks
	orchestrator         OrchestratorHooks
	sessions             SessionService
	sessionFeatures      SessionFeaturesHooks
}

// WithWorkV2Hooks connects work callbacks to the transport's shared endpoints.
func WithWorkV2Hooks(hooks WorkV2Hooks) Option {
	return func(s *Server) { s.ensureExt().work = hooks }
}

func (s *Server) workHooks() *WorkV2Hooks {
	if s.ext == nil {
		return &WorkV2Hooks{}
	}
	return &s.ext.work
}

func (s *Server) ensureExt() *serverExtensions {
	if s.ext == nil {
		s.ext = &serverExtensions{}
	}
	return s.ext
}

// WithConfigOps attaches the configuration module's shared operations.
func WithConfigOps(hooks ConfigOpsHooks) Option {
	return func(s *Server) { s.ensureExt().configOps = hooks }
}

func (s *Server) configOpsHooks() *ConfigOpsHooks {
	if s.ext == nil {
		return &ConfigOpsHooks{}
	}
	return &s.ext.configOps
}

// WithRouteModule mounts a vertical feature module's routes on Server.
func WithRouteModule(m RouteModule) Option {
	return func(s *Server) {
		if m != nil {
			s.ensureExt().modules = append(s.ensureExt().modules, m)
		}
	}
}

// WithRoutes mounts individual RouteSpecs on Server.
func WithRoutes(specs ...RouteSpec) Option {
	return func(s *Server) {
		ext := s.ensureExt()
		for _, sp := range specs {
			ext.extraRoutes = append(ext.extraRoutes, route{
				Route:  sp.Route,
				handle: sp.Handle,
				policy: sp.Policy,
			})
		}
	}
}

// WithHealthHook registers a contributor to GET /v1/health.
func WithHealthHook(fn func(*contract.Health)) Option {
	return func(s *Server) {
		if fn != nil {
			s.ensureExt().healthHooks = append(s.ensureExt().healthHooks, fn)
		}
	}
}

// WithDiagnosticsHook registers a contributor to GET /v1/diagnostics.
func WithDiagnosticsHook(fn func(context.Context, *contract.Diagnostics)) Option {
	return func(s *Server) {
		if fn != nil {
			s.ensureExt().diagnosticsHooks = append(s.ensureExt().diagnosticsHooks, fn)
		}
	}
}

// WithBackgroundHook registers a background worker started by StartScheduler.
func WithBackgroundHook(fn func(context.Context)) Option {
	return func(s *Server) {
		if fn != nil {
			s.ensureExt().backgroundHooks = append(s.ensureExt().backgroundHooks, fn)
		}
	}
}

// WithCloseHook registers a shutdown cleanup callback invoked by Close.
func WithCloseHook(fn func() error) Option {
	return func(s *Server) {
		if fn != nil {
			s.ensureExt().closeHooks = append(s.ensureExt().closeHooks, fn)
		}
	}
}

// WithComputerService attaches the extracted computer control service for
// in-process Bot host access and shutdown cleanup.
func WithComputerService(svc ComputerService) Option {
	return func(s *Server) {
		if svc != nil {
			s.ensureExt().computer = svc
		}
	}
}

// WithVoiceWorkStart attaches the voice worker to the daemon shutdown context.
func WithVoiceWorkStart(start func(context.Context)) Option {
	return func(s *Server) { s.ensureExt().startVoiceWork = start }
}

// StartVoiceWork provides the daemon lifetime to the registered voice worker.
func (s *Server) StartVoiceWork(ctx context.Context) {
	if s.ext != nil && s.ext.startVoiceWork != nil {
		s.ext.startVoiceWork(ctx)
	}
}

// WithAntigravityService installs the daemon's provider runtime.
func WithAntigravityService(svc AntigravityService) Option {
	return func(s *Server) { s.ensureExt().antigravity = svc }
}

// WithBrowserService attaches the extracted browser service for in-process use.
func WithBrowserService(svc BrowserService) Option {
	return func(s *Server) {
		if svc != nil {
			s.ensureExt().browser = svc
		}
	}
}

func (s *Server) browserService() BrowserService {
	if s.ext == nil {
		return nil
	}
	return s.ext.browser
}

// Routes returns this Server's sorted route table, including registered modules.
func (s *Server) Routes() []Route {
	table := s.routeTable()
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

// Close runs all registered module shutdown hooks, returning the first error.
func (s *Server) Close() error {
	if s.ext == nil {
		return nil
	}
	var firstErr error
	for _, fn := range s.ext.closeHooks {
		if err := fn(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// CloseComputer stops the computer driver if a ComputerService was wired.
func (s *Server) CloseComputer() error {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Close()
	}
	return nil
}

// SetComputerBotLiveness registers how a Bot actor's turn is judged live.
func (s *Server) SetComputerBotLiveness(check func(computer.Actor) bool) {
	if s.ext != nil && s.ext.computer != nil {
		s.ext.computer.SetBotLiveness(check)
	}
}

// GateHandle exposes auth-authority controls for standalone feature-module HTTP
// router tests that exercise the real gate without constructing *Server.
type GateHandle struct {
	gate *gate
	dir  string
}

// Authority returns the gate's auth.Authority for provisioning test devices.
func (g *GateHandle) Authority() *auth.Authority {
	if g == nil || g.gate == nil {
		return nil
	}
	return g.gate.auth
}

// LocalToken returns the state directory's local owner bearer token.
func (g *GateHandle) LocalToken() (string, error) {
	return g.gate.auth.LocalToken()
}

// MachineToken returns the state directory's orchestrator token.
func (g *GateHandle) MachineToken() (string, error) {
	return g.gate.files.MachineToken()
}

// Close removes the gate entry from the process gate map (for test cleanup).
func (g *GateHandle) Close() {
	if g != nil && g.dir != "" {
		gates.Delete(g.dir)
	}
}

// NewRouter builds a pure transport-only http.Handler backed by the real gate,
// route policy table, and body-size middleware for the supplied RouteModules,
// without opening SQLite stores, terminals, or *Server.
func NewRouter(cfg config.Config, modules ...RouteModule) (http.Handler, *GateHandle, error) {
	g := gateForConfig(cfg)
	if g.err != nil {
		return nil, nil, g.err
	}
	var routes []route
	for _, m := range modules {
		if m == nil {
			continue
		}
		for _, sp := range m.Routes() {
			routes = append(routes, route{Route: sp.Route, handle: sp.Handle, policy: sp.Policy})
		}
	}
	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.HandleFunc(rt.Pattern, rt.handle)
	}
	mux.HandleFunc("/", writeNoSuchRoute)
	policies := buildRoutePolicyTable(routes)
	h := g.wrapWithPolicies(policies, noteCaller(withRawModulePaths(boundBodies(mux), modules)))
	return h, &GateHandle{gate: g, dir: cfg.Dir}, nil
}

// SquadSessionCapabilityHeader carries a launched Session's squad capability.
const SquadSessionCapabilityHeader = "X-Clawdline-Session-Capability"

const squadSessionCapabilityHeader = SquadSessionCapabilityHeader

// squadAgentPath is the explicit local Agent contract. It does not grant AI
// drafting, package imports, Session telemetry, or paired-device permissions.
func squadAgentPath(path string) bool {
	switch path {
	case "/v1/squad/catalog", "/v1/squad/settings", "/v1/squad/scopes":
		return true
	}
	return strings.HasPrefix(path, "/v1/squad/definitions/")
}

// SquadAgentPath reports whether path is one of the squad routes a local Agent
// may write with the machine credential.
func SquadAgentPath(path string) bool { return squadAgentPath(path) }

var ErrSquadLaunchProject = errors.New("unknown_project")
var ErrSquadLaunchDefinition = errors.New("unknown_definition")

// SquadRuntime provides the squad operations shared by transport entry points.
type SquadRuntime interface {
	Catalog(context.Context) (squad.Catalog, error)
	AutoDispatchEnabled(context.Context) (bool, error)
	ResolveLaunch(context.Context, string, string) (squad.LaunchSnapshot, error)
	ResolveSnapshot(context.Context, string, string) (json.RawMessage, error)
	SessionRole(context.Context, session.Session) string
	RequireWorkActor(http.ResponseWriter, *http.Request, string) bool
}

var errSquadUnavailable = errors.New("squad runtime is not attached")

// BindSquadRuntime attaches the daemon's squad callbacks before serving requests.
func (s *Server) BindSquadRuntime(runtime SquadRuntime) {
	s.ensureExt().squad = runtime
}

func (s *Server) squadRuntime() SquadRuntime {
	if s.ext == nil {
		return nil
	}
	return s.ext.squad
}

func (s *Server) squadCatalog(ctx context.Context) (squad.Catalog, error) {
	if squad := s.squadRuntime(); squad != nil {
		return squad.Catalog(ctx)
	}
	return squad.Catalog{}, errSquadUnavailable
}

func (s *Server) squadListedPlaces(ctx context.Context) []projects.Place {
	return s.listProjectPlaces(s.liveDirectories(ctx), int(CapacityLimit(capacity.SquadPlaceLookup)))
}

func (s *Server) squadAutoDispatchEnabled(ctx context.Context) (bool, error) {
	if squad := s.squadRuntime(); squad != nil {
		return squad.AutoDispatchEnabled(ctx)
	}
	return false, errSquadUnavailable
}

func (s *Server) sessionSquadRole(ctx context.Context, row session.Session) string {
	if squad := s.squadRuntime(); squad != nil {
		return squad.SessionRole(ctx, row)
	}
	return ""
}
