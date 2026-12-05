package http

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
)

// TestHTTPProductionCodeUsesRoutePath prevents any handler or middleware in
// internal/transport/http from reading r.URL.Path directly (or via an alias
// like u := r.URL; u.Path) instead of the mux-aligned routePath(r). Reading
// r.URL.Path caused the 2026-09-18 %2F path-normalization mismatch between the
// gate and http.ServeMux.
func TestHTTPProductionCodeUsesRoutePath(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		urlAliases := make(map[string]bool)
		ast.Inspect(file, func(n ast.Node) bool {
			if assign, ok := n.(*ast.AssignStmt); ok {
				for i := 0; i < len(assign.Lhs) && i < len(assign.Rhs); i++ {
					if sel, ok := assign.Rhs[i].(*ast.SelectorExpr); ok && sel.Sel.Name == "URL" {
						if id, ok := assign.Lhs[i].(*ast.Ident); ok {
							urlAliases[id.Name] = true
						}
					}
				}
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Path" {
				return true
			}
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "URL" {
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d reads .URL.Path directly; use routePath(r) (and decodeSegment for dynamic segments)", name, pos.Line)
			}
			if id, ok := sel.X.(*ast.Ident); ok && urlAliases[id.Name] {
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d reads %s.Path via URL alias; use routePath(r)", name, pos.Line, id.Name)
			}
			return true
		})
	}
}

// TestRoutePolicyTableComplete ensures every route registered in routeTable()
// declares an explicit policy and no pattern is registered twice with
// conflicting policies.
func TestRoutePolicyTableComplete(t *testing.T) {
	routes := (&Server{}).routeTable()
	if len(routes) == 0 {
		t.Fatal("routeTable returned no routes")
	}
	seen := make(map[string]Route, len(routes))
	for _, rt := range routes {
		if !rt.policy.declared {
			t.Errorf("route %s %s has no declared routePolicy", rt.Method, rt.Pattern)
		}
		if prev, dup := seen[rt.Pattern]; dup {
			t.Errorf("duplicate pattern %s (%s and %s)", rt.Pattern, prev.Method, rt.Method)
		}
		seen[rt.Pattern] = rt.Route
	}
}

// TestRoutePolicyMatrix pins the unified declarative route policy against the
// gate's admission, machine-scope, task-secret, and write-authorization rules.
func TestRoutePolicyMatrix(t *testing.T) {
	readOnly := auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read)}
	sender := auth.Verdict{Allowed: true, Caps: auth.NewCaps(auth.Read, auth.Send)}
	localOnly := auth.Verdict{Allowed: true, Local: true, Caps: auth.NewCaps(auth.Read)}
	localSender := auth.Verdict{Allowed: true, Local: true, Caps: auth.NewCaps(auth.Read, auth.Send)}
	denied := auth.Verdict{}

	for _, tc := range []struct {
		path      string
		wantOpen  bool
		wantMach  bool
		wantLocal bool
	}{
		{"/v1/health", true, false, false},
		{"/v1/strings", true, false, false},
		{"/v1/auth/open", true, false, false},
		{"/assets/app.js", true, false, false},
		{"/v1/diagnostics", false, false, false},
		{"/v1/settings/dispatch-policy", false, false, true},
		{"/v1/settings/dispatch%2Dpolicy", false, false, true},
		{"/v1/board", false, true, false},
		{"/v1/work/v2/items", false, true, false},
		{"/v1/orchestrator/inventory", false, true, false},
		{"/v1/orchestrator/unregistered-future-route", false, true, false},
		{"/v1/browser/unregistered-future-route", false, true, false},
		{"/v1/computer/unregistered-future-route", false, true, false},
		{"/v1/sessions/%251/outputs", false, true, false},
		{"/v1/sessions/%251/info", false, false, false},
		{"/v1/projects/p1/memory", false, true, false},
		{"/v1/projects/p1/other", false, false, false},
		{"/v1/project-assistant-charters/workflow", false, true, false},
		{"/v1/project-assistant-charters/other", false, false, false},
		{"/v1/squad/catalog", false, true, false},
		{"/v1/squad/events", false, false, false},
		{"/v1/tool-library", false, true, false},
		{"/v1/tool-library/prepare", false, true, false},
		{"/v1/tool-library/other", false, false, false},
	} {
		if got := openPath(tc.path); got != tc.wantOpen {
			t.Errorf("openPath(%q) = %v, want %v", tc.path, got, tc.wantOpen)
		}
		if got := machineScoped(tc.path); got != tc.wantMach {
			t.Errorf("machineScoped(%q) = %v, want %v", tc.path, got, tc.wantMach)
		}
		pol, _ := compiledRoutePolicies().lookup(tc.path)
		if pol.localReadOnly != tc.wantLocal {
			t.Errorf("localReadOnly(%q) = %v, want %v", tc.path, pol.localReadOnly, tc.wantLocal)
		}
	}

	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/v1/orchestrator/proposals", true},
		{http.MethodGet, "/v1/orchestrator/proposals", false},
		{http.MethodPost, "/v1/orchestrator/tasks/t1/complete", true},
		{http.MethodPost, "/v1/orchestrator/tasks/t1/gate-evidence", true},
		{http.MethodGet, "/v1/orchestrator/tasks/t1/inflight", true},
		{http.MethodPost, "/v1/orchestrator/tasks/t1/inflight", false},
	} {
		if got := taskSecretRoute(tc.method, tc.path); got != tc.want {
			t.Errorf("taskSecretRoute(%s, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}

	for _, tc := range []struct {
		name    string
		method  string
		path    string
		machine bool
		v       auth.Verdict
		want    int
		wantMsg string
	}{
		{"read-only blocked on generic write", http.MethodPost, "/v1/intents", false, readOnly, http.StatusForbidden, "This device may read, and not send."},
		{"read-only allowed on push subscribe", http.MethodPost, "/v1/push/subscribe", false, readOnly, 0, ""},
		{"read-only blocked on unknown push subpath", http.MethodPost, "/v1/push/other", false, readOnly, http.StatusForbidden, "This device may read, and not send."},
		{"read-only allowed on diagnostics report", http.MethodPost, diagnosticReportRoute, false, readOnly, 0, ""},
		{"read-only allowed on squad preview", http.MethodPost, "/v1/squad-packages/preview", false, readOnly, 0, ""},
		{"unauthenticated blocked on squad preview", http.MethodPost, "/v1/squad-packages/preview", false, denied, http.StatusForbidden, "This device may not read squad packages."},
		{"send allowed on peer send", http.MethodPost, "/v1/cloud/peer/send", false, sender, 0, ""},
		{"local without send blocked on peer send", http.MethodPost, "/v1/cloud/peer/send", false, localOnly, http.StatusForbidden, "This device may read, and not send peer work."},
		{"local blocked on coordinator move", http.MethodPost, "/v1/next/coordinator", false, localSender, http.StatusForbidden, "Moving the machine coordinator needs the orchestrator token."},
		{"machine allowed on coordinator move", http.MethodPost, "/v1/next/coordinator", true, denied, 0, ""},
		{"sender blocked on local-only settings", http.MethodPost, "/v1/settings", false, sender, http.StatusForbidden, "Only this machine's own token may change its settings."},
		{"sender blocked on percent-encoded local-only settings", http.MethodPost, "/v1/setting%73", false, sender, http.StatusForbidden, "Only this machine's own token may change its settings."},
		{"local allowed on local-only settings", http.MethodPost, "/v1/settings", false, localOnly, 0, ""},
		{"sender blocked on local-only project-assistants settings", http.MethodPost, "/v1/settings/project-assistants", false, sender, http.StatusForbidden, "Only this machine's own token may change its settings."},
		{"local allowed on voice setup", http.MethodPost, "/v1/voice/setup", false, localOnly, 0, ""},
		{"sender allowed on copilot call", http.MethodPost, "/v1/voice/copilot-session", false, sender, 0, ""},
		{"local without send blocked on board write", http.MethodPost, "/v1/board", false, localOnly, http.StatusForbidden, "This device may only read the board."},
		{"machine allowed on board write", http.MethodPost, "/v1/board", true, denied, 0, ""},
		{"machine allowed on squad agent write", http.MethodPost, "/v1/squad/definitions/a", true, denied, 0, ""},
		{"machine blocked on non-agent squad write", http.MethodPost, "/v1/squad/events", true, denied, http.StatusForbidden, "This device may read the squad, and not change it."},
		{"unregistered orchestrator path needs machine", http.MethodPost, "/v1/orchestrator/future", false, localSender, http.StatusForbidden, "That needs the orchestrator token."},
		{"machine allowed on orchestrator path", http.MethodPost, "/v1/orchestrator/future", true, denied, 0, ""},
		{"handler-owned orchestrator tasks skips orchestrator-only refusal", http.MethodPost, "/v1/orchestrator/tasks", false, sender, 0, ""},
		{"read-only allowed on bot read metadata", http.MethodPost, "/v1/project-assistants/bot-1/read", false, readOnly, 0, ""},
		{"read-only blocked on percent-encoded bot read metadata", http.MethodPost, "/v1/project-assistants/bot-1/%72ead", false, readOnly, http.StatusForbidden, "This device may read, and not send."},
		{"read-only blocked on bot send", http.MethodPost, "/v1/project-assistants/bot-1/messages", false, readOnly, http.StatusForbidden, "This device may read, and not send."},
	} {
		status, _, msg := writePolicy(tc.method, tc.path, tc.machine, tc.v)
		if status != tc.want || (tc.wantMsg != "" && msg != tc.wantMsg) {
			t.Errorf("%s: got (%d, %q), want (%d, %q)", tc.name, status, msg, tc.want, tc.wantMsg)
		}
	}
}

// TestPercentEncodedRoutesCannotBypassGateOrHandlerPolicies verifies that
// percent-encoded equivalents of exact routes (which http.ServeMux matches
// after per-segment decoding) still hit the exact same gate policies,
// no-store headers, and defense-in-depth local checks.
func TestPercentEncodedRoutesCannotBypassGateOrHandlerPolicies(t *testing.T) {
	f, h := newGateFixture(t)
	// Paired device must be refused on percent-encoded dispatch-policy GET/PUT.
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		{http.MethodGet, "/v1/settings/dispatch%2Dpolicy", f.read, http.StatusForbidden},
		{http.MethodGet, "/v1/settings/dispatch%2Dpolicy", f.send, http.StatusForbidden},
		{http.MethodGet, "/v1/settings/dispatch%2Dpolicy", f.local, http.StatusOK},
		{http.MethodPut, "/v1/settings/dispatch%2Dpolicy", f.send, http.StatusForbidden},
		{http.MethodPost, "/v1/setting%73", f.send, http.StatusForbidden},
		{http.MethodPost, "/v1/voice/setu%70", f.send, http.StatusForbidden},
	} {
		headers := map[string]string{"Authorization": "Bearer " + tc.token}
		body := ""
		if tc.method != http.MethodGet {
			headers["Content-Type"] = "application/json"
			body = `{}`
		}
		rec := call{method: tc.method, path: tc.path, body: body, headers: headers}.do(h)
		if rec.Code != tc.want {
			t.Errorf("%s %s: status %d, want %d (%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body)
		}
	}

	// no-store header applies to percent-encoded /v1/api-performance too.
	rec := call{method: http.MethodGet, path: "/v1/api%2Dperformance",
		headers: map[string]string{"Authorization": "Bearer " + f.local}}.do(h)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("/v1/api%%2Dperformance Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	// Defense-in-depth: calling dispatchPolicySettings without local access fails closed.
	s := &Server{cfg: config.Config{Dir: t.TempDir()}}
	direct := httptest.NewRecorder()
	s.dispatchPolicySettings(direct, httptest.NewRequest(http.MethodGet, "/v1/settings/dispatch-policy", nil))
	if direct.Code != http.StatusForbidden {
		t.Errorf("direct dispatchPolicySettings without local verdict: status %d, want 403", direct.Code)
	}

	// Unregistered /v1/browser/* and /v1/computer/* subpaths accept machine token
	// at the gate so the handler/fallback can answer 501 not_implemented.
	for _, p := range []string{"/v1/browser/unregistered", "/v1/computer/unregistered"} {
		rec := call{method: http.MethodGet, path: p,
			headers: map[string]string{machineHeader: f.machine}}.do(h)
		if rec.Code != http.StatusOK {
			t.Errorf("machine token on %s: status %d, want 200 (%s)", p, rec.Code, rec.Body)
		}
	}
}
