package configops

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
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/browser"
)

func newSettingsBrowserFixture(t *testing.T) (*fixture, *browser.Service) {
	t.Helper()
	dir := t.TempDir()
	b := browser.New(config.Config{Dir: dir})
	f := newFixture(t, dir)
	f.BindRuntime(Runtime{SetMachineSettings: func(_ context.Context, file *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
		return b.SetSettings(file, changes)
	}})
	return f, b
}

func settingsRefusalCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var refusal contract.Refusal
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
		t.Fatal(err)
	}
	return refusal.Error
}

func TestBrowserGeneralSettingsUseTheLiveProfile(t *testing.T) {
	f, b := newSettingsBrowserFixture(t)
	const native = `{"browser_policy":{"order":["native","isolated","user_chrome"],"automatic":{"native":true,"isolated":false,"user_chrome":false}}}`
	const isolated = `{"browser_policy":{"order":["isolated","native","user_chrome"],"automatic":{"native":true,"isolated":true,"user_chrome":false}}}`
	set := func(path, token, body string) *httptest.ResponseRecorder {
		return f.call(http.MethodPost, path, body, token)
	}
	if w := set("/v1/settings/browser", f.sender, isolated); w.Code != http.StatusConflict || settingsRefusalCodeOf(t, w) != "browser_setup_required" {
		t.Fatalf("general settings enabled an unconfigured profile: %d %s", w.Code, w.Body)
	}
	if w := set("/v1/settings/browser", f.sender, native); w.Code != http.StatusOK {
		t.Fatalf("save native policy: %d %s", w.Code, w.Body)
	}
	bridge, err := b.Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	info := browserbridge.HostInfo{Mode: "isolated", Version: "fixture"}
	probe, cancel := context.WithCancel(t.Context())
	cancel()
	bridge.Poll(probe, info)
	if w := set("/v1/settings/browser", f.sender, isolated); w.Code != http.StatusOK {
		t.Fatalf("save isolated policy: %d %s", w.Code, w.Body)
	}
	got := f.call(http.MethodGet, "/v1/settings/browser", "", f.sender)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"order":["isolated","native","user_chrome"]`) {
		t.Fatalf("general settings did not round-trip the policy: %d %s", got.Code, got.Body)
	}
	machineToken, err := f.gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7757/v1/settings/browser", strings.NewReader(native))
	req.Header.Set("X-Clawdline-Orchestrator", machineToken)
	req.Header.Set("Content-Type", "application/json")
	machine := httptest.NewRecorder()
	f.handler.ServeHTTP(machine, req)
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
	if w := set("/v1/settings", f.local, native); w.Code != http.StatusOK {
		t.Fatalf("save native policy: %d %s", w.Code, w.Body)
	}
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
func TestSettingsEveryWindowRow(t *testing.T) {
	f, b := newSettingsBrowserFixture(t)
	dir := f.stateDir

	// Enabling a Chrome row also requires its transport to be ready. This
	// settings round-trip fixture supplies readiness; native installation is
	// exercised by the separate real-profile integration test.
	probe, cancelProbe := context.WithCancel(t.Context())
	cancelProbe()
	bridge, err := b.Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	bridge.Poll(probe, browserbridge.HostInfo{Mode: "isolated", Version: "settings-fixture"})

	// One value per key, each inside what the file accepts.
	sent := map[string]any{}
	for _, key := range nextconfig.Settables {
		// What only the macOS shell acts on is refused by name elsewhere
		// (capabilities.go), and walked there by its own test.
		if (key.Name == "hotkey" || key.Name == "notch") && runtime.GOOS != "darwin" {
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
	rec := f.call(http.MethodPost, "/v1/settings", string(body), f.local)
	var refusal contract.Refusal
	_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
	if rec.Code != http.StatusOK {
		t.Fatalf("the whole window: %d %s %s", rec.Code, refusal.Error, rec.Body)
	}

	// Read it back off disk through the route, as the window does when it opens.
	rec = f.call(http.MethodGet, "/v1/settings", "", f.local)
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
	rec, snap, _ := settingsCall(t, f, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || len(snap.OnStateChange) != 2 || snap.OnStateChange[0] != "/usr/local/bin/tell me" {
		t.Fatalf("on_state_change: %d %v", rec.Code, snap.OnStateChange)
	}
	rec, _, refusal = settingsCall(t, f, http.MethodPost, "application/json",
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
	rec, snap, _ = settingsCall(t, f, http.MethodGet, "", "")
	if rec.Code != http.StatusOK || snap.OutputSize != nil || snap.Mascot == nil {
		t.Fatalf("a key of the wrong shape: %d %s", rec.Code, rec.Body)
	}
}
