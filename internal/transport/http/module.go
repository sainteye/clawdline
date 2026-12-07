package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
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

// serverExtensions holds modular route registrations and lifecycle hooks in a
// single struct pointer so Server does not grow fields as features are wired in.
type serverExtensions struct {
	modules          []RouteModule
	extraRoutes      []route
	healthHooks      []func(*contract.Health)
	diagnosticsHooks []func(context.Context, *contract.Diagnostics)
	backgroundHooks  []func(context.Context)
	closeHooks       []func() error
	events           EventSources
}

func (s *Server) ensureExt() *serverExtensions {
	if s.ext == nil {
		s.ext = &serverExtensions{}
	}
	return s.ext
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

// WithCloseHook registers a named module cleanup callback invoked by Close.
func WithCloseHook(name string, fn func() error) Option {
	return func(s *Server) {
		if fn != nil {
			ext := s.ensureExt()
			ext.closeHooks = append(ext.closeHooks, func() error {
				if err := fn(); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				return nil
			})
		}
	}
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

// Close runs all registered module shutdown hooks and joins their errors.
func (s *Server) Close() error {
	if s.ext == nil {
		return nil
	}
	var errs []error
	for _, fn := range s.ext.closeHooks {
		if err := fn(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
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
func NewRouter(cfg config.Config, opts GateOptions, modules ...RouteModule) (http.Handler, *GateHandle, error) {
	g := gateForConfig(cfg, opts)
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
