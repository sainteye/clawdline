package http

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/manifest"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

// VerifyDeclaredPolicies checks the policies of the server's registered routes.
func VerifyDeclaredPolicies(s *Server) error {
	return verifyDeclaredPolicies(s.routeTable(), false)
}

// VerifyOperationManifest checks the complete static daemon route inventory
// and the Cloud decoder requests without starting a daemon.
func VerifyOperationManifest(inventory []Route, checkCloud bool) error {
	if _, err := manifest.Load(); err != nil {
		return err
	}
	routes := make([]route, 0, len(inventory))
	for _, r := range inventory {
		routes = append(routes, route{Route: r, policy: PolicyFromManifest(r.Pattern), handle: writeNoSuchRoute})
	}
	return verifyOperationManifest(routes, checkCloud)
}

// VerifyOperationManifest checks this server's assembled route and gate tables.
func (s *Server) VerifyOperationManifest() error {
	return verifyOperationManifest(s.routeTable(), true)
}

func verifyOperationManifest(routes []route, checkCloud bool) error {
	if err := verifyDeclaredPolicies(routes, true); err != nil {
		return err
	}
	if !checkCloud {
		return nil
	}

	mux := newRouteMux(routes)
	policies := buildRoutePolicyTable(routes)
	return cloudops.VerifyManifest(func(op manifest.CloudOperation, req cloudops.LocalRequest) error {
		return verifyCloudRoute(mux, policies, op, req)
	})
}

func verifyDeclaredPolicies(routes []route, complete bool) error {
	seen := make(map[string]bool, len(routes))
	for _, rt := range routes {
		if seen[rt.Pattern] {
			return fmt.Errorf("operation manifest: duplicate mux pattern %s", rt.Pattern)
		}
		seen[rt.Pattern] = true
		entry, ok := manifest.HTTPRouteForPattern(rt.Pattern)
		if !ok {
			return fmt.Errorf("operation manifest: no declaration for mux pattern %s", rt.Pattern)
		}
		if rt.Method != entry.Method {
			return fmt.Errorf("operation manifest: %s has mux method %s, want %s", rt.Pattern, rt.Method, entry.Method)
		}
		if !samePolicy(rt.policy, policyFromDeclaration(entry)) || rt.policy.scope() != entry.Scope {
			return fmt.Errorf("operation manifest: %s has a different runtime policy, refusal message or scope from %s (%s)", rt.Pattern, entry.Policy, entry.Scope)
		}
	}
	if complete {
		for _, entry := range manifest.HTTPRoutes() {
			if !seen[entry.Pattern] {
				return fmt.Errorf("operation manifest: %s is declared but absent from the mux", entry.Pattern)
			}
		}
	}
	for _, entry := range manifest.Fallbacks() {
		if policyFromDeclaration(entry).scope() != entry.Scope {
			return fmt.Errorf("operation manifest: fallback %s is inconsistent with its runtime policy", entry.Pattern)
		}
	}
	return nil
}

// The predicate fields are fixed, named functions. Compare their identity
// separately from the policy's scalar fields.
func samePolicy(a, b routePolicy) bool {
	if !samePredicate(a.machineMatch, b.machineMatch) ||
		!samePredicate(a.taskSecret, b.taskSecret) ||
		!samePredicate(a.readOnlyWriteMatch, b.readOnlyWriteMatch) {
		return false
	}
	a.machineMatch, b.machineMatch = nil, nil
	a.taskSecret, b.taskSecret = nil, nil
	a.readOnlyWriteMatch, b.readOnlyWriteMatch = nil, nil
	return reflect.DeepEqual(a, b)
}

func samePredicate(a, b any) bool {
	return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

func verifyCloudRoute(mux *http.ServeMux, policies *routePolicyTable, op manifest.CloudOperation, req cloudops.LocalRequest) error {
	target, err := url.ParseRequestURI(req.Path)
	if err != nil {
		return fmt.Errorf("operation manifest: %s emitted invalid request path %q: %w", op.Op, req.Path, err)
	}
	r := &http.Request{Method: req.Method, URL: target, Header: http.Header{}}
	for name, value := range req.Header {
		r.Header.Set(name, value)
	}
	p := routePath(r)
	_, mounted := mux.Handler(r)
	policy, gated := policies.lookup(p)
	if mounted != op.HTTPRoutePattern || gated != mounted {
		return fmt.Errorf("operation manifest: %s %s %s resolves to mux %q and policy %q, want %q",
			op.Op, req.Method, req.Path, mounted, gated, op.HTTPRoutePattern)
	}
	if device := judgedAsDevice(r); device != op.DeviceActor {
		return fmt.Errorf("operation manifest: %s device actor is %t, want %t", op.Op, device, op.DeviceActor)
	}

	// Check the actual credential combination supplied by the in-process
	// relay and whether the gate requires a local exemption. Handler-owned
	// exemptions are tested at the daemon boundary.
	cloud.LocalAuthorizer("local-token", "machine-token")(r)
	machine := !op.DeviceActor && r.Header.Get(machineHeader) != "" && policy.allowsMachine(p)
	sender := auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read, auth.Send), Local: !op.DeviceActor}
	if status, code, msg := policy.checkWrite(req.Method, p, machine, sender); status != 0 {
		return fmt.Errorf("operation manifest: %s is refused by its HTTP policy (%d %s: %s)", op.Op, status, code, msg)
	}
	needsLocal := policy.localReadOnly || (isChange(req.Method) && policy.write == writeLocalOnly)
	if needsLocal && (!op.LocalExemption || op.DeviceActor) {
		return fmt.Errorf("operation manifest: %s needs an explicit local exemption", op.Op)
	}
	if op.WriteGate && !isChange(req.Method) {
		return fmt.Errorf("operation manifest: %s needs the write gate but emits %s", op.Op, req.Method)
	}
	if !op.WriteGate && isChange(req.Method) {
		reader := auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read)}
		if status, _, _ := policy.checkWrite(req.Method, p, false, reader); status != 0 {
			return fmt.Errorf("operation manifest: %s runs at read level, but its HTTP policy requires write access", op.Op)
		}
	}
	return nil
}
