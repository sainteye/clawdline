package http

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/auth"
)

// The gate and the assembled handlers must agree on the request path before
// a dynamic segment is decoded.
func TestHTTPProductionCodeUsesRoutePath(t *testing.T) {
	fset := token.NewFileSet()
	for _, root := range []string{".", filepath.Join("..", "..", "daemon")} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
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
					t.Errorf("%s reads .URL.Path directly; use RoutePath(r) and DecodeSegment for dynamic segments", pos)
				}
				if id, ok := sel.X.(*ast.Ident); ok && urlAliases[id.Name] {
					pos := fset.Position(sel.Pos())
					t.Errorf("%s reads %s.Path via URL alias; use RoutePath(r)", pos, id.Name)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestRoutePolicyTableComplete ensures every route registered in routeTable()
// declares an explicit policy and no pattern is registered twice with
// conflicting policies.
func TestRoutePolicyTableComplete(t *testing.T) {
	if err := VerifyDeclaredPolicies(&Server{}); err != nil {
		t.Fatal(err)
	}
}

// TestRoutePolicyMatrix pins the unified declarative route policy against the
// gate's admission, machine-scope, task-secret, and write-authorization rules.
func TestRoutePolicyMatrix(t *testing.T) {
	table := testRoutePolicies()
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
		{"/v1/squad-packages/preview", false, false, false},
		{"/v1/squad-packages/adopt", false, false, false},
		{"/v1/tool-library", false, true, false},
		{"/v1/tool-library/prepare", false, true, false},
		{"/v1/tool-library/other", false, false, false},
	} {
		p := cleanPath(tc.path)
		pol, _ := table.lookup(p)
		if got := pol.open || openStaticAssetPath(p); got != tc.wantOpen {
			t.Errorf("openPath(%q) = %v, want %v", tc.path, got, tc.wantOpen)
		}
		if got := pol.allowsMachine(p); got != tc.wantMach {
			t.Errorf("machineScoped(%q) = %v, want %v", tc.path, got, tc.wantMach)
		}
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
		pol, _ := testRoutePolicies().lookup(tc.path)
		if got := pol.allowsTaskSecret(tc.method, tc.path); got != tc.want {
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
		{"read-only allowed on squad preview", http.MethodPost, "/v1/squad-packages/preview", false, readOnly, 0, ""},
		{"read-only allowed on squad export", http.MethodPost, "/v1/squad-packages/export", false, readOnly, 0, ""},
		{"read-only blocked on squad adopt", http.MethodPost, "/v1/squad-packages/adopt", false, readOnly, http.StatusForbidden, "This device may read the squad, and not change it."},
		{"unauthenticated blocked on squad preview", http.MethodPost, "/v1/squad-packages/preview", false, denied, http.StatusForbidden, "This device may not read squad packages."},
		{"send allowed on peer send", http.MethodPost, "/v1/cloud/peer/send", false, sender, 0, ""},
		{"local without send blocked on peer send", http.MethodPost, "/v1/cloud/peer/send", false, localOnly, http.StatusForbidden, "This device may read, and not send peer work."},
		{"local blocked on coordinator move", http.MethodPost, "/v1/next/coordinator", false, localSender, http.StatusForbidden, "Moving the machine coordinator needs the orchestrator token."},
		{"machine allowed on coordinator move", http.MethodPost, "/v1/next/coordinator", true, denied, 0, ""},
		{"sender blocked on local-only settings", http.MethodPost, "/v1/settings", false, sender, http.StatusForbidden, "Only this machine's own token may change its settings."},
		{"sender blocked on percent-encoded local-only settings", http.MethodPost, "/v1/setting%73", false, sender, http.StatusForbidden, "Only this machine's own token may change its settings."},
		{"local allowed on local-only settings", http.MethodPost, "/v1/settings", false, localOnly, 0, ""},
		{"sender blocked on local-only project-assistants settings", http.MethodPost, "/v1/settings/project-assistants", false, sender, http.StatusForbidden, "Only this machine's own token may change its settings."},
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
		pol, _ := table.lookup(tc.path)
		status, _, msg := pol.checkWrite(tc.method, tc.path, tc.machine, tc.v)
		if status != tc.want || (tc.wantMsg != "" && msg != tc.wantMsg) {
			t.Errorf("%s: got (%d, %q), want (%d, %q)", tc.name, status, msg, tc.want, tc.wantMsg)
		}
	}
}

func TestReadOnlyWriteReturnsRouteSpecificRefusal(t *testing.T) {
	f, h := newGateFixture(t)
	_, token, err := f.g.auth.AddDeviceWithPermission("settings reader", true)
	if err != nil {
		t.Fatal(err)
	}
	rec := call{method: http.MethodPost, path: "/v1/settings", body: `{}`, headers: map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  "application/json",
	}}.do(h)
	if rec.Code != http.StatusForbidden || refusalCode(rec) != "forbidden" ||
		!strings.Contains(rec.Body.String(), "Only this machine's own token may change its settings.") {
		t.Fatalf("read-only settings write returned %d %s", rec.Code, rec.Body)
	}
}

// TestPercentEncodedRoutesCannotBypassGateOrHandlerPolicies verifies that
// percent-encoded equivalents of exact routes (which http.ServeMux matches
// after per-segment decoding) still hit the exact same gate policies,
// no-store headers, and defense-in-depth local checks.
func TestPercentEncodedRoutesCannotBypassGateOrHandlerPolicies(t *testing.T) {
	f, h := newGateFixture(t)
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		{http.MethodPost, "/v1/setting%73", f.send, http.StatusForbidden},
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
