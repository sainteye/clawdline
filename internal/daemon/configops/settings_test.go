package configops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
)

func settingsCall(t *testing.T, s *fixture, method, contentType, body string) (*httptest.ResponseRecorder, contract.SettingsSnapshot, contract.Refusal) {
	t.Helper()
	rec := settingsRequest(s, method, "/v1/settings", contentType, body)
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
	s := newFixture(t, filepath.Join(t.TempDir(), "next"))
	call := func(body string) *httptest.ResponseRecorder {
		return s.call(http.MethodPost, "/v1/settings/browser", body, s.sender)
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
	read := s.call(http.MethodGet, "/v1/settings/browser", "", s.readOnly)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"language":"en"`) {
		t.Fatalf("saved browser setting: %d %s", read.Code, read.Body)
	}
	for _, body := range []string{`{"mascot":"clawd"}`, `{"notch":false}`, `{"voice_language":"zh-Hant-TW"}`} {
		if rec := call(body); rec.Code != http.StatusOK {
			t.Fatalf("machine setting %s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

func defaultModelsCall(t *testing.T, s *fixture, method, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	return settingsRequest(s, method, "/v1/settings/default-models", contentType, body)
}

func workGateSettingsCall(t *testing.T, s *fixture, method, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	return settingsRequest(s, method, "/v1/settings/work-gates", contentType, body)
}

func settingsRequest(f *fixture, method, path, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+f.local)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestNotificationSettingsAreIndependentOfThisBrowser(t *testing.T) {
	s := newFixture(t, filepath.Join(t.TempDir(), "next"))
	call := func(method, body string) *httptest.ResponseRecorder {
		return s.call(method, "/v1/settings/notifications", body, s.sender)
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

func TestSettingsRoutesKeepOwnerAndDevicePermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	f := newFixture(t, t.TempDir())
	for _, path := range []string{"/v1/settings", "/v1/settings/browser", "/v1/settings/notifications", "/v1/settings/default-models"} {
		send := http.StatusOK
		if path == "/v1/settings" {
			send = http.StatusForbidden
		}
		for _, tc := range []struct {
			method, body, token string
			status              int
		}{
			{http.MethodGet, "", f.local, http.StatusOK},
			{http.MethodGet, "", f.readOnly, http.StatusOK},
			{http.MethodHead, "", f.sender, http.StatusOK},
			{http.MethodPost, "{}", f.readOnly, http.StatusForbidden},
			{http.MethodPost, "{}", f.sender, send},
		} {
			if got := f.call(tc.method, path, tc.body, tc.token); got.Code != tc.status {
				t.Errorf("%s %s: %d, want %d (%s)", tc.method, path, got.Code, tc.status, got.Body)
			}
		}
	}
}

func TestMachineSettingsPublishOnlyAcceptedChanges(t *testing.T) {
	f := newFixture(t, t.TempDir())
	var reloads, updates int
	f.BindRuntime(Runtime{
		ReloadPromptSuggestions: func() {
			reloads++
			values, err := f.settingsFile().Read()
			if on, _ := values.Bool(promptSuggestionSetting); err != nil || !on {
				t.Errorf("prompt setting not saved when reloaded: %t (%v)", on, err)
			}
		},
		UpdateTailscale: func(values nextconfig.Values) {
			updates++
			if host, _ := values.String("tailscale_hostname"); host != "fixture.example.ts.net" {
				t.Errorf("Tailscale received %q", host)
			}
		},
	})
	const path = "/v1/settings"
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"prompt_suggestions":true,"tailscale_hostname":"fixture.example.ts.net","remote":"bad"}`, http.StatusBadRequest},
		{`{"prompt_suggestions":null}`, http.StatusOK},
		{`{"prompt_suggestions":true,"tailscale_hostname":"fixture.example.ts.net","remote":true}`, http.StatusOK},
	} {
		if got := f.call(http.MethodPost, path, tc.body, f.local); got.Code != tc.status {
			t.Fatalf("settings write: %d, want %d (%s)", got.Code, tc.status, got.Body)
		}
	}
	if reloads != 1 || updates != 1 {
		t.Errorf("prompt reloads = %d, Tailscale updates = %d, want one each", reloads, updates)
	}
}

func TestWorkGateSettingsRouteNeverCarriesOtherSettings(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := newServiceFixture(t, New(Options{StateDir: dir}), workv2.New(dir))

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
	s := newFixture(t, dir)

	rec := defaultModelsCall(t, s, http.MethodPost, "application/json",
		`{"codex_default_model":"gpt-6","claude_default_model":"claude-sonnet-4-5","codex_default_effort":"xhigh"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 7 || got["openrouter_configured"] != false || got["codex_default_effort"] != "xhigh" || got["codex_default_model"] != "gpt-6" || got["claude_default_model"] != "claude-sonnet-4-5" {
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
	s := newFixture(t, dir)

	rec, snap, _ := settingsCall(t, s, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || snap.Exists || snap.Hotkey != nil || snap.ScopeApp != nil {
		t.Fatalf("first read: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"hotkey":null`) {
		t.Fatalf("an absent key is null on the wire: %s", rec.Body)
	}

	// A simple cross-site request: plain text, no preflight.
	badBody := `{"hotkey":"cmd+shift+k"}`
	if rec := settingsRequest(s, http.MethodPost, "/v1/settings", "text/plain", badBody); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("plain text through the gate: %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/settings", strings.NewReader(badBody))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	s.settingsRoute(rec, req)
	var refusal contract.Refusal
	_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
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
	s := newFixture(t, dir)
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

func TestProductLanguageSettingDoesNotRewriteAgentOrVoicePreferences(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := newFixture(t, dir)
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
		s := newFixture(t, filepath.Join(t.TempDir(), "next"))
		if err := os.MkdirAll(s.stateDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.stateDir, "config.json"), []byte(legacy), 0600); err != nil {
			t.Fatal(err)
		}
		v, err := s.settingsFile().Read()
		if err != nil {
			t.Fatal(err)
		}
		terminal.SetITermIntegration(true)
		daemonports.ApplyITermScan(v)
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
	s := newFixture(t, t.TempDir())
	post := func(body string) *httptest.ResponseRecorder {
		return s.call(http.MethodPost, "/v1/settings", body, s.local)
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

func TestKeepRunningInBackgroundSettingRoundTripsOnLocalAndBrowserRoutes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	s := newFixture(t, dir)

	rec, _, refusal := settingsCall(t, s, http.MethodPost, "application/json", `{"keep_running_in_background":true}`)
	if rec.Code != http.StatusOK || refusal.Error != "" || !strings.Contains(rec.Body.String(), `"keep_running_in_background":true`) {
		t.Fatalf("local write true: %d %s %s", rec.Code, refusal.Error, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/settings/browser", strings.NewReader(`{"keep_running_in_background":false}`))
	req.Header.Set("Content-Type", "application/json")
	brec := httptest.NewRecorder()
	s.settingsRoute(brec, req)
	if brec.Code != http.StatusOK || !strings.Contains(brec.Body.String(), `"keep_running_in_background":false`) {
		t.Fatalf("browser write false: %d %s", brec.Code, brec.Body.String())
	}

	rec, _, refusal = settingsCall(t, s, http.MethodPost, "application/json", `{"keep_running_in_background":"yes"}`)
	if rec.Code != http.StatusBadRequest || refusal.Error != "invalid_keep_running_in_background" {
		t.Fatalf("invalid type: %d %s %s", rec.Code, refusal.Error, rec.Body.String())
	}
}

func TestOpenRouterKeyIsWriteOnlyAndSeparateFromDefaults(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	s := newFixture(t, dir)
	catalogFixture(s.Service)
	const sample = "local-fixture"
	for _, step := range []struct {
		body       string
		status     int
		configured bool
	}{
		{`{"openrouter_key":"local-fixture","codex_default_model":"other"}`, 400, false},
		{`{"openrouter_key":"local-fixture"}`, 200, true},
		{`{"openrouter_key":null}`, 400, true},
		{`{"openrouter_key":"bad key"}`, 400, true},
		{`{"codex_default_model":"openrouter-glm-5.4"}`, 200, true},
		{`{"openrouter_key":""}`, 200, false},
	} {
		rec := defaultModelsCall(t, s, http.MethodPost, "application/json", step.body)
		if rec.Code != step.status || strings.Contains(rec.Body.String(), sample) {
			t.Fatalf("write returned %d or disclosed key", rec.Code)
		}
		rec = defaultModelsCall(t, s, http.MethodGet, "", "")
		var snapshot map[string]any
		if json.Unmarshal(rec.Body.Bytes(), &snapshot) != nil || snapshot["openrouter_configured"] != step.configured || snapshot["openrouter_key"] != nil || strings.Contains(rec.Body.String(), sample) {
			t.Fatal("incorrect credential state or disclosure")
		}
		if data, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil && strings.Contains(string(data), sample) {
			t.Fatal("key persisted in plain settings")
		}
	}
}
