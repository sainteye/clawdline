package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

func settingsCall(t *testing.T, s *Server, method, contentType, body string) (*httptest.ResponseRecorder, contract.SettingsSnapshot, contract.Refusal) {
	t.Helper()
	req := httptest.NewRequest(method, "/v1/settings", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	s.settingsRoute(rec, req)
	var snap contract.SettingsSnapshot
	var refusal contract.Refusal
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("%s: %v in %s", method, err, rec.Body)
		}
	} else {
		_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
	}
	return rec, snap, refusal
}

func TestBrowserSettingsKeepInputBarAndHotkeyUnavailable(t *testing.T) {
	s := &Server{cfg: config.Config{Dir: filepath.Join(t.TempDir(), "next")}}
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/settings/browser", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.settingsRoute(rec, req)
		return rec
	}
	for _, body := range []string{`{"hotkey":"option+space"}`, `{"scope_app":""}`, `{"width":720}`} {
		rec := call(body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"browser_setting_unavailable"`) {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec := call(`{"language":"en"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("visible setting: %d %s", rec.Code, rec.Body)
	}
	read := httptest.NewRecorder()
	s.settingsRoute(read, httptest.NewRequest(http.MethodGet, "/v1/settings/browser", nil))
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"language":"en"`) {
		t.Fatalf("saved browser setting: %d %s", read.Code, read.Body)
	}
	for _, body := range []string{`{"mascot":"clawd"}`, `{"notch":false}`, `{"voice_language":"zh-Hant-TW"}`} {
		if rec := call(body); rec.Code != http.StatusOK {
			t.Fatalf("machine setting %s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

func defaultModelsCall(t *testing.T, s *Server, method, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/v1/settings/default-models", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	s.defaultModelsRoute(rec, req)
	return rec
}

func workGateSettingsCall(t *testing.T, s *Server, method, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/v1/settings/work-gates", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	s.workGateSettingsRoute(rec, req)
	return rec
}

func TestNotificationSettingsAreIndependentOfThisBrowser(t *testing.T) {
	s := &Server{cfg: config.Config{Dir: filepath.Join(t.TempDir(), "next")}}
	call := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/v1/settings/notifications", strings.NewReader(body))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		s.notificationSettingsRoute(rec, req)
		return rec
	}
	if rec := call(http.MethodPost, `{"push_on_waiting":false,"push_on_model_capacity":false}`); rec.Code != http.StatusOK {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	read := call(http.MethodGet, "")
	var got map[string]any
	if err := json.Unmarshal(read.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["push_on_waiting"] != false || got["push_on_model_capacity"] != false {
		t.Fatalf("notification-only answer: %v", got)
	}
	for _, body := range []string{`{"tailscale_hostname":"example.invalid"}`, `{"push_on_waiting":"false"}`} {
		if rec := call(http.MethodPost, body); rec.Code != http.StatusBadRequest {
			t.Errorf("accepted %s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

func TestWorkGateSettingsRouteNeverCarriesOtherSettings(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := &Server{cfg: config.Config{Dir: dir}}

	rec := workGateSettingsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"planning_gate\":true,\"verify_gate\":false}\n" {
		t.Fatalf("defaults: %d %s", rec.Code, rec.Body)
	}
	rec = workGateSettingsCall(t, s, http.MethodPost, "application/json",
		`{"planning_gate":false,"verify_gate":true}`)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"planning_gate\":false,\"verify_gate\":true}\n" {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	rec = workGateSettingsCall(t, s, http.MethodPost, "application/json", `{"remote":true}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"bad_request"`) {
		t.Fatalf("unrelated key: %d %s", rec.Code, rec.Body)
	}
	rec = workGateSettingsCall(t, s, http.MethodPost, "application/json", `{"planning_gate":"on"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"invalid_planning_gate"`) {
		t.Fatalf("wrong shape: %d %s", rec.Code, rec.Body)
	}
	rec = workGateSettingsCall(t, s, http.MethodPost, "text/plain", `{"planning_gate":true}`)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("plain text: %d %s", rec.Code, rec.Body)
	}
}

func TestDefaultModelsRouteNeverCarriesOtherSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "models_cache.json"), []byte(`{"models":[
		{"slug":"gpt-6-sol","display_name":"GPT-6 Sol","visibility":"list"},
		{"slug":"gpt-hidden","display_name":"Hidden","visibility":"hide"}
	]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{
		"clientDataCacheSlots":{"opus":{"model":"claude-opus-5-5"}},
		"additionalModelOptionsCache":[{"value":"claude-fable-5-1[1m]"}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(claudeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeBin, "claude"), []byte(
		"claude-opus-5-5 claude-fable-5-1 claude-fable-5 claude-opus-5"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := &Server{cfg: config.Config{Dir: dir}}

	rec := defaultModelsCall(t, s, http.MethodPost, "application/json",
		`{"codex_default_model":"gpt-6","claude_default_model":"claude-sonnet-4-5","codex_default_effort":"xhigh"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 || got["codex_default_effort"] != "xhigh" || got["codex_default_model"] != "gpt-6" || got["claude_default_model"] != "claude-sonnet-4-5" {
		t.Fatalf("narrow answer: %#v", got)
	}
	models, ok := got["models"].(map[string]any)
	if !ok || len(models) != 3 || !strings.Contains(rec.Body.String(), `"value":"gpt-6-sol","label":"GPT-6 Sol"`) ||
		strings.Contains(rec.Body.String(), "gpt-hidden") ||
		!strings.Contains(rec.Body.String(), `"value":"opus","label":"Opus 5.5"`) ||
		!strings.Contains(rec.Body.String(), `"value":"fable","label":"Fable 5.1"`) ||
		!strings.Contains(rec.Body.String(), `"value":"claude-fable-5","label":"Fable 5"`) {
		t.Fatalf("provider model choices: %s", rec.Body)
	}

	rec = defaultModelsCall(t, s, http.MethodPost, "application/json", `{"remote":true}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"bad_request"`) {
		t.Fatalf("unrelated key: %d %s", rec.Code, rec.Body)
	}
	rec = defaultModelsCall(t, s, http.MethodPost, "application/json", `{"codex_default_model":"GPT 6"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"invalid_default_model"`) {
		t.Fatalf("invalid model: %d %s", rec.Code, rec.Body)
	}

	rec = defaultModelsCall(t, s, http.MethodPost, "application/json", `{"codex_default_effort":"unsupported"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"invalid_default_effort"`) {
		t.Fatalf("invalid effort: %d %s", rec.Code, rec.Body)
	}

	rec = defaultModelsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "remote") || strings.Contains(rec.Body.String(), "hotkey") {
		t.Fatalf("read disclosed another setting: %d %s", rec.Code, rec.Body)
	}
}

// The route reads the file as it is, writes only what it was sent, and refuses
// the write a page elsewhere could make without asking.
func TestSettingsRoute(t *testing.T) {
	if runtime.GOOS != "darwin" {
		// The hotkey is the macOS shell's; elsewhere it is refused by name
		// (TestSettingsRefuseWhatThisMachineCannotDo).
		t.Skip("walks the hotkey, which only the macOS shell registers")
	}
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := &Server{cfg: config.Config{Dir: dir}}

	rec, snap, _ := settingsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || snap.Exists || snap.Hotkey != nil || snap.ScopeApp != nil {
		t.Fatalf("first read: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"hotkey":null`) {
		t.Fatalf("an absent key is null on the wire: %s", rec.Body)
	}

	// A simple cross-site request: plain text, no preflight.
	rec, _, refusal := settingsCall(t, s, http.MethodPost, "text/plain", `{"hotkey":"cmd+shift+k"}`)
	if rec.Code != http.StatusUnsupportedMediaType || refusal.Error != "unsupported_media_type" {
		t.Fatalf("plain text: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused write left a file: %v", err)
	}

	for body, code := range map[string]string{
		`{"hotkey":"k"}`:               "invalid_hotkey",
		`{"scope_app":"com.x;rm -rf"}`: "invalid_scope",
		// A key this app does not set, and one it does with a value it will not take.
		`{"status_dir":"/tmp"}`:             "bad_request",
		`{"language":"kl"}`:                 "invalid_language",
		`{"terminal":"ghostty"}`:            "invalid_terminal",
		`{"codex_default_model":"GPT 6"}`:   "invalid_default_model",
		`{"claude_default_model":"-opus"}`:  "invalid_default_model",
		`{"output_size":40}`:                "invalid_output_size",
		`{"orchestrator_max_children":2.5}`: "invalid_orchestrator_max_children",
		`{"notch":"yes"}`:                   "invalid_notch",
		`{"mascot":"../escape"}`:            "invalid_mascot",
		`not json`:                          "bad_request",
	} {
		rec, _, refusal = settingsCall(t, s, http.MethodPost, "application/json", body)
		if rec.Code != http.StatusBadRequest || refusal.Error != code {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	rec, snap, _ = settingsCall(t, s, http.MethodPost, "application/json; charset=utf-8",
		`{"hotkey":"cmd+shift+k","scope_app":null}`)
	if rec.Code != http.StatusOK || !snap.Exists || snap.Hotkey == nil || *snap.Hotkey != "cmd+shift+k" || snap.ScopeApp != nil {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	rec, snap, _ = settingsCall(t, s, http.MethodPost, "application/json", `{"scope_app":""}`)
	if rec.Code != http.StatusOK || snap.Hotkey == nil || *snap.Hotkey != "cmd+shift+k" || snap.ScopeApp == nil || *snap.ScopeApp != "" {
		t.Fatalf("second write: %d %s", rec.Code, rec.Body)
	}
	// The way back to the native iTerm2 tab is a value the route takes.
	rec, snap, _ = settingsCall(t, s, http.MethodPost, "application/json", `{"terminal":"iterm_native"}`)
	if rec.Code != http.StatusOK || snap.Terminal == nil || *snap.Terminal != "iterm_native" {
		t.Fatalf("iterm_native: %d %s", rec.Code, rec.Body)
	}

	// A file somebody broke by hand is refused and left as it was.
	broken := []byte(`{"hotkey": "cmd+shift+k",`)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), broken, 0o600); err != nil {
		t.Fatal(err)
	}
	rec, _, refusal = settingsCall(t, s, http.MethodPost, "application/json", `{"hotkey":"cmd+j"}`)
	if rec.Code != http.StatusConflict || refusal.Error != "settings_file_invalid" {
		t.Fatalf("broken file: %d %s", rec.Code, rec.Body)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "config.json")); string(after) != string(broken) {
		t.Fatalf("broken file was replaced with %s", after)
	}

	rec, _, _ = settingsCall(t, s, http.MethodDelete, "", "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete: %d", rec.Code)
	}
}

func TestSettingsRouteCarriesWorkGateDefaultsAndUpdates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := &Server{cfg: config.Config{Dir: dir}}
	rec, _, _ := settingsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"planning_gate":true`) ||
		!strings.Contains(rec.Body.String(), `"verify_gate":false`) {
		t.Fatalf("default gates: %d %s", rec.Code, rec.Body)
	}
	rec, _, refusal := settingsCall(t, s, http.MethodPost, "application/json",
		`{"planning_gate":false,"verify_gate":true}`)
	if rec.Code != http.StatusOK || refusal.Error != "" ||
		!strings.Contains(rec.Body.String(), `"planning_gate":false`) ||
		!strings.Contains(rec.Body.String(), `"verify_gate":true`) {
		t.Fatalf("updated gates: %d %s", rec.Code, rec.Body)
	}
	rec, _, refusal = settingsCall(t, s, http.MethodPost, "application/json", `{"planning_gate":"off"}`)
	if rec.Code != http.StatusBadRequest || refusal.Error != "invalid_planning_gate" {
		t.Fatalf("wrong-shaped gate: %d %s", rec.Code, rec.Body)
	}
}

func RunGeneralBrowserSettingsUseTheLiveProfile(t *testing.T, mount MountBrowser) {
	f := newBotCoreFixture(t)
	mount(f.s, f.s.cfg)
	f.h = f.s.Handler()
	const native = `{"browser_policy":{"order":["native","isolated","user_chrome"],"automatic":{"native":true,"isolated":false,"user_chrome":false}}}`
	const isolated = `{"browser_policy":{"order":["isolated","native","user_chrome"],"automatic":{"native":true,"isolated":true,"user_chrome":false}}}`
	set := func(path, token, body string) *httptest.ResponseRecorder {
		return f.request(t, http.MethodPost, path, token, body)
	}
	if w := set("/v1/settings/browser", f.lan, isolated); w.Code != http.StatusConflict || codeOf(t, w) != "browser_setup_required" {
		t.Fatalf("general settings enabled an unconfigured profile: %d %s", w.Code, w.Body)
	}
	paServerOK(t, set("/v1/settings/browser", f.lan, native))
	bridge, err := f.s.browserService().Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	info := browserbridge.HostInfo{Mode: "isolated", Version: "fixture"}
	probe, cancel := context.WithCancel(t.Context())
	cancel()
	bridge.Poll(probe, info)
	paServerOK(t, set("/v1/settings/browser", f.lan, isolated))
	got := f.request(t, http.MethodGet, "/v1/settings/browser", f.lan, nil)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"order":["isolated","native","user_chrome"]`) {
		t.Fatalf("general settings did not round-trip the policy: %d %s", got.Code, got.Body)
	}
	machine := call{method: http.MethodPost, path: "/v1/settings/browser", body: native, headers: map[string]string{
		"X-Clawdline-Orchestrator": f.machine, "Content-Type": "application/json",
	}}.do(f.h)
	if machine.Code != http.StatusForbidden {
		t.Fatalf("machine settings write: %d %s", machine.Code, machine.Body)
	}

	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := bridge.Do(ctx, "c1", "tabs", nil)
		done <- err
	}()
	for bridge.Status().Pending == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if bridge.Status().Pending != 1 {
		t.Fatal("command did not queue")
	}
	paServerOK(t, set("/v1/settings", f.local, native))
	commands := bridge.Poll(ctx, info)
	if len(commands) != 1 {
		t.Fatalf("settings change withdrew the queued command: %+v", commands)
	}
	if err := bridge.Deliver([]browserbridge.Result{{ID: commands[0].ID, OK: true, Value: json.RawMessage(`[]`)}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Every row of the native settings window, through the one route it writes.
//
// The window is a web page and its rows are data (web/console/src/pages/settings/window);
// what makes a row real is that this route takes the value and hands it back. A
// key that reaches the file but comes back missing is a control that silently
// does nothing, which is the failure this walks the whole table to rule out.
func RunSettingsEveryWindowRow(t *testing.T, mount MountBrowser) {
	fixture := newBotCoreFixture(t)
	mount(fixture.s, fixture.s.cfg)
	fixture.h = fixture.s.Handler()
	s, dir := fixture.s, fixture.s.cfg.Dir

	// Enabling a Chrome row also requires its transport to be ready. This
	// settings round-trip fixture supplies readiness; native installation is
	// exercised by the separate real-profile integration test.
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	bridge, err := s.browserService().Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	bridge.Poll(probe, browserbridge.HostInfo{Mode: "isolated", Version: "settings-fixture"})

	// One value per key, each inside what the file accepts.
	sent := map[string]any{}
	for _, key := range nextconfig.Settables {
		// What only the macOS shell acts on is refused by name elsewhere
		// (capabilities.go), and walked there by its own test.
		if _, shells := platformSettings[key.Name]; shells && runtime.GOOS != "darwin" {
			continue
		}
		switch key.Kind {
		case "string":
			switch {
			case key.Name == "workflow_profile":
				sent[key.Name] = "superpowers" // Consistent with the legacy opt-in written in the same fixture.
			case len(key.Choices) > 0:
				sent[key.Name] = key.Choices[len(key.Choices)-1]
			case key.Name == "antigravity_default_effort":
				sent[key.Name] = "max"
			case key.Name == "hotkey":
				sent[key.Name] = "cmd+shift+k"
			case key.Name == "scope_app":
				sent[key.Name] = "com.googlecode.iterm2,com.apple.Terminal"
			case key.Name == "output_font":
				sent[key.Name] = "Menlo"
			case key.Name == "tailscale_hostname":
				sent[key.Name] = "mac.tailnet-example.ts.net"
			case key.Name == "setup_skipped":
				sent[key.Name] = "browser,phone"
			default:
				sent[key.Name] = "clawd"
			}
		case "bool":
			sent[key.Name] = true
		case "number":
			sent[key.Name] = (key.Min + key.Max) / 2
		case "int":
			sent[key.Name] = int64((key.Min + key.Max) / 2)
		case "strings":
			sent[key.Name] = []string{"Tailscale", "PostgreSQL"}
		}
	}
	body, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	rec := fixture.request(t, http.MethodPost, "/v1/settings", fixture.local, string(body))
	var refusal contract.Refusal
	_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
	if rec.Code != http.StatusOK {
		t.Fatalf("the whole window: %d %s %s", rec.Code, refusal.Error, rec.Body)
	}

	// Read it back off disk through the route, as the window does when it opens.
	rec = fixture.request(t, http.MethodGet, "/v1/settings", fixture.local, nil)
	var back map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	for name, want := range sent {
		got, ok := back[name]
		if !ok || got == nil {
			t.Fatalf("%s: written and not answered (%v)", name, got)
		}
		if wantNumber, isNumber := want.(float64); isNumber {
			if got != wantNumber {
				t.Fatalf("%s: sent %v, answered %v", name, want, got)
			}
			continue
		}
		if wantInt, isInt := want.(int64); isInt {
			if got != float64(wantInt) {
				t.Fatalf("%s: sent %v, answered %v", name, want, got)
			}
			continue
		}
		if wantList, isList := want.([]string); isList {
			if fmt.Sprint(got) != fmt.Sprint(wantList) {
				t.Fatalf("%s: sent %v, answered %v", name, want, got)
			}
			continue
		}
		if got != want {
			t.Fatalf("%s: sent %v, answered %v", name, want, got)
		}
	}

	// `on_state_change` is read, never written: a hand edit reaches the window
	// as the statement the original window shows.
	file := filepath.Join(dir, "config.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk map[string]any
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	onDisk["on_state_change"] = []string{"/usr/local/bin/tell me", "--quiet"}
	edited, err := json.Marshal(onDisk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	rec, snap, _ := settingsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || len(snap.OnStateChange) != 2 || snap.OnStateChange[0] != "/usr/local/bin/tell me" {
		t.Fatalf("on_state_change: %d %v", rec.Code, snap.OnStateChange)
	}
	rec, _, refusal = settingsCall(t, s, http.MethodPost, "application/json",
		`{"on_state_change":["rm","-rf","/"]}`)
	if rec.Code != http.StatusBadRequest || refusal.Error != "bad_request" {
		t.Fatalf("on_state_change is not writable here: %d %s", rec.Code, rec.Body)
	}

	// A key whose value is the wrong shape for it is left out of the answer
	// rather than guessed at, and the rest of the file still reads.
	onDisk["output_size"] = "eleven"
	edited, _ = json.Marshal(onDisk)
	if err := os.WriteFile(file, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	rec, snap, _ = settingsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || snap.OutputSize != nil || snap.Mascot == nil {
		t.Fatalf("a key of the wrong shape: %d %s", rec.Code, rec.Body)
	}
}

func TestProductLanguageSettingDoesNotRewriteAgentOrVoicePreferences(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := &Server{cfg: config.Config{Dir: dir}}
	rec, _, refusal := settingsCall(t, s, http.MethodPost, "application/json",
		`{"language":"zh-Hant","voice_language":"ja","product_language":"fr"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("write: %d %s %s", rec.Code, refusal.Error, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"language": "zh-Hant", "voice_language": "ja", "product_language": "fr"} {
		if got[key] != want {
			t.Fatalf("%s = %v, want %s", key, got[key], want)
		}
	}
	rec, _, refusal = settingsCall(t, s, http.MethodPost, "application/json", `{"product_language":"ru"}`)
	if rec.Code != http.StatusBadRequest || refusal.Error != "invalid_product_language" {
		t.Fatalf("unsupported language: %d %s", rec.Code, rec.Body.String())
	}
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	if nextconfig.ProductLanguage(values) != "fr" {
		t.Fatalf("rejected change altered saved product language: %#v", values.Raw)
	}
}

func TestITermIntegrationRequiresFreshConsentAndCanBeRevoked(t *testing.T) {
	previous := terminal.ITermIntegration()
	t.Cleanup(func() { terminal.SetITermIntegration(previous); terminal.SetITermScan(true) })
	for _, legacy := range []string{`{}`, `{"iterm_scan":true,"terminal":"iterm_native"}`, `{"iterm_scan":false}`, `{"iterm_integration":"true"}`, `{"iterm_integration":null}`} {
		s := &Server{cfg: config.Config{Dir: filepath.Join(t.TempDir(), "next")}}
		if err := os.MkdirAll(s.cfg.Dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.cfg.Dir, "config.json"), []byte(legacy), 0600); err != nil {
			t.Fatal(err)
		}
		v, err := s.settingsFile().Read()
		if err != nil {
			t.Fatal(err)
		}
		terminal.SetITermIntegration(true)
		applyITermScan(v)
		if terminal.ITermIntegration() || terminal.ITermScan() {
			t.Fatalf("legacy settings enabled iTerm2: %s", legacy)
		}
		rec, snap, _ := settingsCall(t, s, http.MethodPost, "application/json", `{"iterm_integration":true}`)
		if rec.Code != http.StatusOK || snap.ItermIntegration == nil || !*snap.ItermIntegration || !terminal.ITermIntegration() {
			t.Fatalf("opt-in failed: %d %s", rec.Code, rec.Body)
		}
		rec, snap, _ = settingsCall(t, s, http.MethodPost, "application/json", `{"iterm_integration":false}`)
		if rec.Code != http.StatusOK || snap.ItermIntegration == nil || *snap.ItermIntegration || terminal.ITermIntegration() || terminal.ITermScan() {
			t.Fatalf("revocation failed: %d %s", rec.Code, rec.Body)
		}
	}
}

// The settings window can write the key, and a value that could not be a
// language is refused by name rather than stored for whisper to choke on.
func TestVoiceLanguageIsASettableKey(t *testing.T) {
	s := &Server{cfg: config.Config{Dir: t.TempDir()}}
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.settingsRoute(rec, req)
		return rec
	}
	for _, ok := range []string{"auto", "zh-Hant", "zh-Hans", "zh_TW", "en"} {
		if rec := post(`{"voice_language":"` + ok + `"}`); rec.Code != http.StatusOK {
			t.Fatalf("%s refused: %d %s", ok, rec.Code, rec.Body)
		}
	}
	var snap contract.SettingsSnapshot
	rec := post(`{"voice_language":"zh-Hant"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil || snap.VoiceLanguage == nil || *snap.VoiceLanguage != "zh-Hant" {
		t.Fatalf("snapshot = %s (%v)", rec.Body, err)
	}
	for _, bad := range []string{`""`, `"../zh"`, `"zh Hant"`, `"1zh"`, `7`} {
		rec := post(`{"voice_language":` + bad + `}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_voice_language") {
			t.Fatalf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
}
