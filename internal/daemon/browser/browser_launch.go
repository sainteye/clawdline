package browser

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The console's browser setup guide (web/console/src/session/BrowserSetup.tsx),
// which Cloud carries as chrome-setup and chrome-launch, so a phone can set up
// browser use without a terminal.
//
//   - GET  /v1/browser/setup    whether a Chromium was found and where, the profile, whether the extension is connected
//   - POST /v1/browser/launch   start Clawdline's own Chromium (internal/adapters/browserlaunch)

// findChromium is the Chromium the daemon would start; a test replaces it.
var findChromium = func() string { return browserlaunch.FindChromium("", os.Getenv) }

func (s *Service) browserSetupRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if !mayReadBrowser(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may read.")
		return
	}
	chromium := findChromium()
	profile := ""
	running := false
	if s.cfg.Dir != "" {
		profile = browserlaunch.ProfileDir(s.cfg.Dir)
		running = browserlaunch.Running(s.cfg.Dir)
	}
	for key, values := range r.URL.Query() {
		if key != "browser_mode" || len(values) != 1 || values[0] == "" {
			writeBrowserError(w, browserbridge.BadRequest)
			return
		}
	}
	mode := r.URL.Query().Get("browser_mode")
	if mode == "" {
		mode = s.browserMode()
	}
	if mode != "native" && mode != "isolated" && mode != "user_chrome" {
		writeBrowserError(w, browserbridge.BadRequest)
		return
	}
	selected := mode
	if selected == "native" {
		selected = "isolated"
	}
	policy, err := s.Policy()
	if err != nil {
		writeBrowserError(w, browserbridge.StateWriteFailed)
		return
	}
	_, _, profiles := s.Profiles().SelectedStatus("", policy)
	if selected != "isolated" {
		profile = ""
		running = false
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "mode": mode, "chromium_found": chromium != "", "chromium": chromium, "profile": profile, "running": running, "connected": profiles[selected].Ready, "profiles": profiles, "enabled": policy.Automatic[selected], "notify_new_site": s.browserSetting("browser_notify_new_site"), "install_command": browserlaunch.InstallCommand})
}

func (s *Service) browserLaunchRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	// The body says nothing; an empty one and `{}` are both a press.
	raw, err := io.ReadAll(io.LimitReader(r.Body, capacity.DefaultModelsBodyBytes+1))
	if body := strings.TrimSpace(string(raw)); err != nil || (body != "" && body != "{}") {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "The browser request is not valid JSON for this route.")
		return
	}
	if httptransport.MachineAuthed(r) || !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only a person's device that may send can open Clawdline's Chrome.")
		return
	}

	if s.cfg.Dir == "" {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "browser_launch_failed", "Clawdline's Chrome could not be started on this machine.")
		return
	}
	started, err := browserlaunch.Launch(browserlaunch.Options{Dir: s.cfg.Dir, Port: s.cfg.Port, Browser: findChromium()})
	if errors.Is(err, browserlaunch.ErrChromiumMissing) {
		httptransport.WriteRefusal(w, http.StatusConflict, "browser_chromium_missing", "No Chromium was found on this machine. Install one with: npx playwright install chromium")
		return
	}
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "browser_launch_failed", "Clawdline's Chrome could not be started: "+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "pid": started.PID, "browser": started.Browser, "profile": started.Profile,
		"extension_id": started.ExtensionID, "install_command": browserlaunch.InstallCommand})
}

// browserPrepareRoute writes only Clawdline-owned files after an explicit
// press by a sending device. It never registers a host or opens Chrome.
func (s *Service) browserPrepareRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	if httptransport.MachineAuthed(r) || !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only a person's device that may send can prepare the extension.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, capacity.DefaultModelsBodyBytes+1))
	if body := strings.TrimSpace(string(raw)); err != nil || (body != "" && body != "{}") {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "The browser request is not valid JSON for this route.")
		return
	}

	receipt, err := browserlaunch.PrepareUserChrome(s.cfg.Dir)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "browser_prepare_failed", "The extension files could not be prepared.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, receipt)
}

// userChromeDirectory finds the person's usual Chrome user-data directory;
// tests replace it.
var userChromeDirectory = browserlaunch.UserChromeDir

// browserConnectRoute registers the native host for the person's usual
// Chrome with the stable folder's extension ID, after the person presses
// Connect in the setup guide. It is the guide's form of
// `clawdline browser install-host --mode user_chrome`: the press is the
// person's consent, an agent's machine token is refused, and Clawdline Cloud
// does not carry it (the folder is loaded on the computer anyway).
func (s *Service) browserConnectRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	if httptransport.MachineAuthed(r) || !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only a person's device that may send can connect Chrome.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, capacity.DefaultModelsBodyBytes+1))
	if body := strings.TrimSpace(string(raw)); err != nil || (body != "" && body != "{}") {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "The browser request is not valid JSON for this route.")
		return
	}
	if s.cfg.Dir == "" || s.cfg.Port <= 0 {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "browser_connect_failed", "Chrome could not be connected on this machine.")
		return
	}
	prepared, err := browserlaunch.PrepareUserChrome(s.cfg.Dir)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "browser_prepare_failed", "The extension files could not be prepared.")
		return
	}
	chromeDir, err := userChromeDirectory()
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "browser_connect_failed", "Chrome could not be connected on this machine.")
		return
	}
	exe, err := browserlaunch.LauncherBinary(s.cfg.Dir)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "browser_connect_failed", "Chrome could not be connected on this machine.")
		return
	}
	if _, err := browserlaunch.InstallHostForMode(s.cfg.Dir, s.cfg.Port, exe, prepared.ExtensionID, chromeDir, "user_chrome"); err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "browser_connect_failed", "Chrome could not be connected on this machine.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "extension_id": prepared.ExtensionID})
}
