// Package squadhttp is the squad and squad-package HTTP feature: the private
// /v1/squad catalog, settings, events and role drafting, and /v1/squad-packages.
// It is mounted as a httptransport.RouteModule and does not depend on
// *httptransport.Server.
package squadhttp

import (
	"context"
	"net/http"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Receipter answers one request under its durable receipt.
type Receipter func(w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	file func(status int) bool, body func(http.ResponseWriter))

// RoleDrafter turns a description into an editable role draft.
type RoleDrafter func(ctx context.Context, description, provider string) (planner.RoleDraft, error)

// Options configures the squad HTTP module. Every hook may be bound later with
// BindRuntime; a missing one fails closed.
type Options struct {
	Core      *httptransport.SquadCore
	Reading   func(context.Context) session.Inventory
	Receipted Receipter
	RunIntent func(func()) bool
	DraftRole RoleDrafter
}

// Service owns the /v1/squad and /v1/squad-packages routes.
type Service struct {
	mu   sync.Mutex
	opts Options
}

// New constructs the squad HTTP module.
func New(opts Options) *Service { return &Service{opts: opts} }

// BindRuntime attaches the composition root's squad core and runtime hooks
// once the transport Server exists. Zero-valued fields keep the current hook.
func (s *Service) BindRuntime(opts Options) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if opts.Core != nil {
		s.opts.Core = opts.Core
	}
	if opts.Reading != nil {
		s.opts.Reading = opts.Reading
	}
	if opts.Receipted != nil {
		s.opts.Receipted = opts.Receipted
	}
	if opts.RunIntent != nil {
		s.opts.RunIntent = opts.RunIntent
	}
	if opts.DraftRole != nil {
		s.opts.DraftRole = opts.DraftRole
	}
}

func (s *Service) snapshot() Options {
	if s == nil {
		return Options{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts
}

func (s *Service) core() *httptransport.SquadCore {
	if c := s.snapshot().Core; c != nil {
		return c
	}
	return &httptransport.SquadCore{}
}

func (s *Service) reading(ctx context.Context) session.Inventory {
	if f := s.snapshot().Reading; f != nil {
		return f(ctx)
	}
	return session.Inventory{}
}

func (s *Service) receipted(w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	file func(status int) bool, body func(http.ResponseWriter)) {
	if f := s.snapshot().Receipted; f != nil {
		f(w, r, k, digest, file, body)
		return
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The squad store is not attached.")
}

func (s *Service) runIntent(fn func()) bool {
	if f := s.snapshot().RunIntent; f != nil {
		return f(fn)
	}
	fn()
	return true
}

func (s *Service) roleDrafter() RoleDrafter { return s.snapshot().DraftRole }

// actor verifies the request's per-Session squad capability against the store.
func (s *Service) actor(r *http.Request) (squad.Actor, error) {
	st := s.core().Store
	if st == nil {
		return squad.Actor{}, squad.ErrActorUnverified
	}
	bound, ok, err := st.AuthenticateSquadActor(r.Context(), r.Header.Get(httptransport.SquadSessionCapabilityHeader))
	if err != nil {
		return squad.Actor{}, err
	}
	if !ok {
		return squad.Actor{}, squad.ErrActorUnverified
	}
	return squad.Actor{Verified: true, DefinitionID: bound.DefinitionID, ScopeID: bound.ScopeID}, nil
}

// ResolveSquadLaunch reads the complete, versioned value for one session start.
func (s *Service) ResolveSquadLaunch(ctx context.Context, personaID, projectPath string) (squad.LaunchSnapshot, error) {
	return s.core().ResolveLaunch(ctx, personaID, projectPath)
}

// Routes returns every squad route with its gate policy.
func (s *Service) Routes() []httptransport.RouteSpec {
	r := func(pattern string, h http.HandlerFunc, p httptransport.RoutePolicy) httptransport.RouteSpec {
		return httptransport.RouteSpec{Route: httptransport.Route{Method: "*", Pattern: pattern}, Handle: h, Policy: p}
	}
	return []httptransport.RouteSpec{
		r("/v1/squad/events/head", s.squadEventHead, httptransport.PolicySquad),
		r("/v1/squad/events", s.squadEvents, httptransport.PolicySquad),
		r("/v1/squad/session-bindings", s.squadSessionBindings, httptransport.PolicySquad),
		r("/v1/squad/session-snapshots", s.squadRoute, httptransport.PolicySquad),
		r("/v1/squad/session-snapshots/", s.squadRoute, httptransport.PolicySquad),
		r("/v1/squad/session-events", s.squadSessionEvents, httptransport.PolicySquad),
		r("/v1/squad/", s.squadRoute, httptransport.PolicySquad),
		r("/v1/squad-packages/", s.squadPackagesRoute, httptransport.PolicySquadPackages),
	}
}

// StaticRoutes declares the squad routes for contract generation and verification.
func StaticRoutes() []httptransport.Route {
	var nilSvc *Service
	specs := nilSvc.Routes()
	out := make([]httptransport.Route, 0, len(specs))
	for _, sp := range specs {
		out = append(out, sp.Route)
	}
	return out
}

// CapacityMeasures measures the register's "squad" area.
func (s *Service) CapacityMeasures() map[string]func() capacity.Reading {
	return s.squadCapacityMeasures()
}

// PackageCapacityMeasures measures the register's "squadpackage" area.
func (s *Service) PackageCapacityMeasures() map[string]func() capacity.Reading {
	return s.squadPackageCapacityMeasures()
}
