package configops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

const promptSuggestionSetting = "prompt_suggestions"

// A paired browser may change these machine settings through the daemon's own
// console. Native-only input bar controls and the global keyboard grab stay on
// the shell's local-token route.
var browserSettings = map[string]bool{
	"language": true, "terminal": true,
	"mascot": true, "notch": true, "keep_running_in_background": true, "voice_language": true,
	"voice_polish": true, "voice_polish_assistant": true, "voice_polish_level": true,
	"voice_vocabulary": true, "voice_vocabulary_projects": true,
	"codex_auto_name": true, "auto_name_assistant": true, promptSuggestionSetting: true,
	"remote": true, "tailscale_hostname": true, "cloudflare_tunnel_retired": true,
	"push_on_delivery": true, "push_on_fanout": true,
	"smart_notifications": true, "push_on_deploy": true,
	"push_on_model_capacity": true, "push_on_waiting": true, "push_on_board_decision": true, "push_on_board_done": true, "push_on_bot_done": true,
	"push_on_schedule_failure": true, "push_on_capacity": true, "push_on_dead_letter": true,
	"push_on_app_release_success": true, "push_on_cloud_release_success": true,
	"push_on_release_failure":   true,
	"orchestrator_agent_notify": true, "orchestrator_enabled": true,
	"orchestrator_max_children": true, "orchestrator_permission": true,
	"orchestrator_notify_root": true, "orchestrator_child_linger": true,
	"bot_work_continuation":      true,
	"claude_auto_compact_window": true, "iterm_scan": true, "iterm_integration": true, "session_auto_discovery": true, "gemini_step_explanations": true, "session_todo_auto_take": true, "grok_full_permission": true, "codex_permission_mode": true, "warm_shells": true, "bot_decision_items": true,
	"setup_mode": true, "setup_completed_at": true, "setup_app_device": true, "setup_skipped": true,
	// The browser setup guide (web/console/src/session/BrowserSetup.tsx).
	"browser_policy": true, "browser_mode": true, "browser_enabled": true, "browser_notify_new_site": true, "browser_open_tab_limit": true,
}

// settingsRoute reads or changes this app's settings file.
//
// A write must say it is JSON. That is not pedantry: a form on any web page can
// post plain text to a loopback port without asking, but it cannot send
// `application/json` without the browser first asking this daemon, which does
// not answer yes. The hotkey is a global keyboard grab; it is not something a
// page elsewhere gets to set.
//
// Validate each key against the shared file contract so the HTTP and native
// settings accept the same values.
func (s *Service) settingsRoute(w http.ResponseWriter, r *http.Request) {
	f := s.settingsFile()
	browser := httptransport.RoutePath(r) == "/v1/settings/browser"
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		v, err := f.Read()
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, settingsSnapshot(f, v))
	case http.MethodPost:
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
				"a settings write is application/json")
			return
		}
		body, decodeErr := decodeSettingsObject(w, r)
		if decodeErr != nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a settings change")
			return
		}
		changes, ok := daemonports.ValidateSettingsChanges(w, body)
		if !ok {
			return
		}
		if browser {
			for name, value := range changes {
				// Dismissing the Cloudflare notice removes the retired
				// keys; the browser asked for cloudflare_tunnel_retired.
				if value == nextconfig.Remove {
					continue
				}
				if !browserSettings[name] {
					httptransport.WriteRawRefusal(w, http.StatusForbidden, "browser_setting_unavailable",
						"This setting is not available in the browser: "+name)
					return
				}
			}
		}
		// A key that turns on what this machine has no way to do is refused
		// by name, not stored for nothing to act on (capabilities.go, W7).
		if check := s.runtime.CheckPlatformSettings; check != nil {
			if err := check(r.Context(), changes); err != nil {
				httptransport.WriteRawRefusal(w, http.StatusNotImplemented, "capability_unavailable", err.Error())
				return
			}
		}
		var (
			v   nextconfig.Values
			err error
		)
		// Nothing to change is a read, not a write: the file is not touched and
		// its modification time does not move.
		if len(changes) == 0 {
			v, err = f.Read()
		} else {
			v, err = s.setMachineSettings(r.Context(), f, changes)
		}
		if err != nil {
			if _, changed := changes["project_assistants_enabled"]; changed {
				pahttp.WriteFailure(w, err, httptransport.MarkRefusal)
				return
			}
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		s.applyPromptSuggestionSetting(changes)
		// The Tailscale address follows `remote` and its own name from this
		// very write, so turning either off refuses the next request.
		if update := s.runtime.UpdateTailscale; update != nil && tailscaleSettingChanged(changes) {
			update(v)
		}
		_, scanChanged := changes["iterm_scan"]
		_, integrationChanged := changes["iterm_integration"]
		if scanChanged || integrationChanged {
			daemonports.ApplyITermScan(v)
		}
		httptransport.WriteJSON(w, settingsSnapshot(f, v))
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

// tailscaleSettingChanged is whether a write touched what the gate admits the
// Tailscale address on.
func tailscaleSettingChanged(changes map[string]any) bool {
	_, remote := changes["remote"]
	_, name := changes["tailscale_hostname"]
	return remote || name
}

func decodeSettingsObject(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsRequestBodyLimit))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errors.New("settings require an object")
	}
	body := map[string]json.RawMessage{}
	for dec.More() {
		token, err = dec.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return nil, errors.New("settings require keys")
		}
		if _, duplicate := body[name]; duplicate {
			return nil, errors.New("duplicate setting")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		body[name] = value
	}
	if _, err = dec.Token(); err != nil {
		return nil, err
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, errors.New("trailing settings value")
	}
	return body, nil
}

type settingsSnapshotWire struct {
	contract.SettingsSnapshot
	PlanningGate bool `json:"planning_gate"`
	VerifyGate   bool `json:"verify_gate"`
}

func settingsSnapshot(f *nextconfig.File, v nextconfig.Values) settingsSnapshotWire {
	gates := v.WorkGates()
	return settingsSnapshotWire{SettingsSnapshot: daemonports.SettingsSnapshot(f, v), PlanningGate: gates.Planning, VerifyGate: gates.Verify}
}

func (s *Service) setMachineSettings(ctx context.Context, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if set := s.runtime.SetMachineSettings; set != nil {
		return set(ctx, f, changes)
	}
	if _, changed := changes["project_assistants_enabled"]; changed {
		return nextconfig.Values{}, &pa.Failure{Code: pa.Unsupported, Field: "project_assistants_enabled"}
	}
	return f.Set(changes)
}

func (s *Service) applyPromptSuggestionSetting(changes map[string]any) {
	if _, changed := changes[promptSuggestionSetting]; changed && s.runtime.ReloadPromptSuggestions != nil {
		s.runtime.ReloadPromptSuggestions()
	}
}

// ApplyWorkflowSettings updates the live operations affected by a workflow write.
func (s *Service) ApplyWorkflowSettings(changes map[string]any, values nextconfig.Values) {
	s.applyPromptSuggestionSetting(changes)
	if _, changed := changes["iterm_integration"]; changed {
		daemonports.ApplyITermScan(values)
	}
	_, changed := changes["warm_shells"]
	clear := s.runtime.ClearWarmShells
	if !changed || values.WarmShells() || clear == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		clear(ctx)
	}()
}
