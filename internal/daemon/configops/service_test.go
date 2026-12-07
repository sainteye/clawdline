package configops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type fixture struct {
	*Service
	handler                 http.Handler
	local, readOnly, sender string
	gate                    *httptransport.GateHandle
}

func newFixture(t *testing.T, dir string) *fixture {
	t.Helper()
	return newServiceFixture(t, New(Options{StateDir: dir}))
}

func newServiceFixture(t *testing.T, s *Service, extra ...httptransport.RouteModule) *fixture {
	t.Helper()
	modules := append([]httptransport.RouteModule{s}, extra...)
	handler, gate, err := daemonports.NewRouter(config.Config{Dir: s.stateDir, Port: 7757}, modules...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, readOnly, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	_, sender, err := gate.Authority().AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{Service: s, handler: handler, gate: gate, local: local, readOnly: readOnly, sender: sender}
}

func (f *fixture) call(method, path, body, token string) *httptest.ResponseRecorder {
	return f.callKeyed(method, path, body, token, "")
}

func (f *fixture) callKeyed(method, path, body, token, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

type testRoutes []httptransport.RouteSpec

func (r testRoutes) Routes() []httptransport.RouteSpec { return r }

func TestIntegrationSettingsAreIndependentMachineOptIns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	read := func(f *fixture, method, body string) map[string]bool {
		t.Helper()
		w := f.call(method, "/v1/settings/integrations", body, f.local)
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, body, w.Code, w.Body)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		var profile string
		if err := json.Unmarshal(raw["workflow_profile"], &profile); err != nil {
			t.Fatal(err)
		}
		delete(raw, "workflow_profile")
		encoded, _ := json.Marshal(raw)
		var got map[string]bool
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	f := newFixture(t, dir)
	got := read(f, "GET", "")
	if len(got) != 4 || got["workflow_skills_enabled"] || got["codegraph_enabled"] || got["space_saving_images"] || got["tool_library_suggestions_enabled"] {
		t.Fatalf("new machine must opt in: %v", got)
	}
	got = read(f, "POST", `{"workflow_skills_enabled":true}`)
	if !got["workflow_skills_enabled"] || got["codegraph_enabled"] {
		t.Fatalf("skills toggle affected codegraph: %v", got)
	}
	got = read(f, "POST", `{"codegraph_enabled":true}`)
	if !got["workflow_skills_enabled"] || !got["codegraph_enabled"] {
		t.Fatalf("codegraph toggle lost skills opt-in: %v", got)
	}
	got = read(f, "POST", `{"space_saving_images":true}`)
	if !got["space_saving_images"] || !got["workflow_skills_enabled"] || !got["codegraph_enabled"] {
		t.Fatalf("image toggle changed other opt-ins: %v", got)
	}
	got = read(f, "POST", `{"tool_library_suggestions_enabled":true}`)
	if !got["tool_library_suggestions_enabled"] || !got["space_saving_images"] || !got["workflow_skills_enabled"] || !got["codegraph_enabled"] {
		t.Fatalf("tool suggestions changed other opt-ins: %v", got)
	}
	got = read(f, "POST", `{"workflow_skills_enabled":false}`)
	if got["workflow_skills_enabled"] || !got["codegraph_enabled"] {
		t.Fatalf("disabling skills changed codegraph: %v", got)
	}
	values, err := New(Options{StateDir: dir}).settingsFile().Read()
	if err != nil {
		t.Fatal(err)
	}
	if on, _ := values.Bool("codegraph_enabled"); !on {
		t.Fatal("restart did not retain machine settings")
	}
	got = read(newFixture(t, t.TempDir()), "GET", "")
	if got["workflow_skills_enabled"] || got["codegraph_enabled"] {
		t.Fatalf("another machine inherited opt-in: %v", got)
	}
}

func TestIntegrationSettingsRejectMalformedChangesAtomically(t *testing.T) {
	f := newFixture(t, t.TempDir())
	for _, body := range []string{
		`{"tool_library_suggestions_enabled":null}`, `{"tool_library_suggestions_enabled":"on"}`, `{"space_saving_images":null}`, `{"space_saving_images":"on"}`, `{"graphify_enabled":true}`, `{"workflow_skills_enabled":null}`, `{"codegraph_enabled":"on"}`,
		`{"workflow_skills_enabled":true,"remote":true}`, `{"project":"/somewhere"}`,
		`{"workflow_skills_enabled":true} {}`, `[]`, `null`,
		`{"workflow_profile":"unknown","codegraph_enabled":true}`, `{"workflow_profile":null}`,
		`{"workflow_profile":"poteto","workflow_skills_enabled":true}`,
	} {
		w := f.call("POST", "/v1/settings/integrations", body, f.local)
		if w.Code != 400 {
			t.Fatalf("accepted %s: %d %s", body, w.Code, w.Body)
		}
		values, err := f.settingsFile().Read()
		if err != nil {
			t.Fatal(err)
		}
		if enabled, _ := values.Bool("workflow_skills_enabled"); enabled {
			t.Fatalf("rejected write partially enabled skills: %s", body)
		}
	}
}

func TestIntegrationSettingsRequireSendCapableDevice(t *testing.T) {
	f := newFixture(t, t.TempDir())
	for _, tc := range []struct {
		token string
		want  int
	}{{f.readOnly, 403}, {f.sender, 200}} {
		answer := f.call("POST", "/v1/settings/integrations", `{"workflow_skills_enabled":true}`, tc.token)
		if answer.Code != tc.want {
			t.Fatalf("device gate: %d %s; want %d", answer.Code, answer.Body, tc.want)
		}
	}
}

func TestDispatchPolicySettingsKeepsBaseAndRejectsStaleSave(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, dir)
	call := func(method, body string) *httptest.ResponseRecorder {
		return f.call(method, "/v1/settings/dispatch-policy", body, f.local)
	}
	var original struct{ Base, Local, Source, Version string }
	if rec := call(http.MethodGet, ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &original) != nil || original.Base == "" || original.Source != "none" {
		t.Fatalf("initial policy: %d %s", rec.Code, rec.Body)
	}
	change, _ := json.Marshal(map[string]string{"local": "My local rule.\n", "version": original.Version})
	if rec := call(http.MethodPut, string(change)); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if rec := call(http.MethodPut, string(change)); rec.Code != http.StatusConflict {
		t.Fatalf("stale save: %d %s", rec.Code, rec.Body)
	}
	held, err := os.ReadFile(filepath.Join(dir, "dispatch-policy.local.md"))
	if err != nil || string(held) != "My local rule.\n" {
		t.Fatalf("local file: %q %v", held, err)
	}
	var saved struct{ Base, Local, Source string }
	rec := call(http.MethodGet, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || saved.Base != original.Base || saved.Local != string(held) || saved.Source != "next" {
		t.Fatalf("saved policy: %d %s %v", rec.Code, rec.Body, err)
	}
}

func TestDispatchPolicySettingsStaysOnThisMachine(t *testing.T) {
	f := newFixture(t, t.TempDir())
	for _, token := range []string{f.sender, f.readOnly} {
		if rec := f.call(http.MethodGet, "/v1/settings/dispatch-policy", "", token); rec.Code != http.StatusForbidden {
			t.Fatalf("device read: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := f.call(http.MethodGet, "/v1/settings/dispatch-policy", "", f.local); rec.Code != http.StatusOK {
		t.Fatalf("local read: %d %s", rec.Code, rec.Body)
	}
}

// Defense-in-depth: calling the handler without a local verdict fails closed.
func TestDispatchPolicySettingsDirectCallWithoutLocalAccessIsRefused(t *testing.T) {
	s := New(Options{StateDir: t.TempDir()})
	direct := httptest.NewRecorder()
	s.dispatchPolicySettings(direct, httptest.NewRequest(http.MethodGet, "/v1/settings/dispatch-policy", nil))
	if direct.Code != http.StatusForbidden {
		t.Errorf("direct dispatchPolicySettings without local verdict: status %d, want 403", direct.Code)
	}
}

// Percent-encoded equivalents of the dispatch policy route still meet its
// local-only gate policy and handler check.
func TestDispatchPolicyPercentEncodedPathStaysLocal(t *testing.T) {
	f := newFixture(t, t.TempDir())
	for _, tc := range []struct {
		method, token string
		want          int
	}{
		{http.MethodGet, f.readOnly, http.StatusForbidden},
		{http.MethodGet, f.sender, http.StatusForbidden},
		{http.MethodGet, f.local, http.StatusOK},
		{http.MethodPut, f.sender, http.StatusForbidden},
	} {
		body := ""
		if tc.method != http.MethodGet {
			body = `{}`
		}
		if rec := f.call(tc.method, "/v1/settings/dispatch%2Dpolicy", body, tc.token); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d (%s)", tc.method, rec.Code, tc.want, rec.Body)
		}
	}
}
