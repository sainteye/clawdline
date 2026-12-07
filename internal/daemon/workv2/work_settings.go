package workv2

import (
	"encoding/json"
	"mime"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const promptSuggestionSetting = "prompt_suggestions"

// workGateSettingsRoute is the narrow settings surface carried to every
// console. It deliberately exposes only the two defaults a future successful
// Board assignment captures, never the hotkey, remote host, shell, or another
// machine setting.
func (s *workCore) workGateSettingsRoute(w http.ResponseWriter, r *http.Request) {
	f := s.settingsFile()
	read := func() (contract.WorkGateSettingsSnapshot, error) {
		v, err := f.Read()
		if err != nil {
			return contract.WorkGateSettingsSnapshot{}, err
		}
		gates := v.WorkGates()
		return contract.WorkGateSettingsSnapshot{PlanningGate: gates.Planning, VerifyGate: gates.Verify}, nil
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		answer, err := read()
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, answer)
	case http.MethodPost:
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
				"a work gate settings write is application/json")
			return
		}
		var body map[string]json.RawMessage
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, daemonports.SettingsRequestBodyLimit))
		if err := dec.Decode(&body); err != nil || body == nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a work gate settings change")
			return
		}
		for name := range body {
			if name != "planning_gate" && name != "verify_gate" {
				httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request", "not a work gate setting key: "+name)
				return
			}
		}
		changes, ok := daemonports.ValidateSettingsChanges(w, body)
		if !ok {
			return
		}
		var err error
		if len(changes) == 0 {
			_, err = f.Read()
		} else {
			_, err = f.Set(changes)
		}
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		answer, err := read()
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, answer)
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

// workflowSettingsRoute exposes workflow defaults, discovery, and new-Session settings.
func (s *workCore) workflowSettingsRoute(w http.ResponseWriter, r *http.Request) {
	f := s.settingsFile()
	read := func() (contract.WorkflowSettingsSnapshot, error) {
		v, err := f.Read()
		if err != nil {
			return contract.WorkflowSettingsSnapshot{}, err
		}

		integration, _ := v.Bool("iterm_integration")
		promptSuggestions, _ := v.Bool(promptSuggestionSetting)
		autoTake := v.SessionTodoAutoTake()
		grokFull := v.GrokFullPermission()
		codexPermission := v.CodexSessionPermission()
		warmShells := v.WarmShells()
		botDecisionItems := v.BotDecisionItems()
		choice, _ := v.String("terminal")
		terminalChoice := string(projects.ParseTerminalChoice(choice))
		return contract.WorkflowSettingsSnapshot{
			Terminal:               &terminalChoice,
			ItermIntegration:       &integration,
			PromptSuggestions:      &promptSuggestions,
			DispatchFullPermission: v.DispatchPermission() == "full",
			SessionAutoDiscovery:   v.SessionAutoDiscovery(),
			GeminiStepExplanations: v.GeminiStepExplanations(),
			SessionTodoAutoTake:    &autoTake,
			GrokFullPermission:     &grokFull,
			CodexPermissionMode:    &codexPermission,
			WarmShells:             &warmShells,
			BotDecisionItems:       &botDecisionItems,
		}, nil
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		answer, err := read()
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, answer)
	case http.MethodPost:
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
				"a workflow settings write is application/json")
			return
		}
		var body map[string]json.RawMessage
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, daemonports.SettingsRequestBodyLimit))
		if err := dec.Decode(&body); err != nil || body == nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a workflow settings change")
			return
		}
		for name := range body {
			if name != "dispatch_full_permission" && name != "session_auto_discovery" && name != "iterm_integration" && name != "gemini_step_explanations" && name != "session_todo_auto_take" && name != "grok_full_permission" && name != "codex_permission_mode" && name != "terminal" && name != "warm_shells" && name != "bot_decision_items" && name != promptSuggestionSetting {
				httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request", "not a workflow setting key: "+name)
				return
			}
		}
		if raw, exists := body["dispatch_full_permission"]; exists {
			if string(raw) != "null" {
				var on bool
				if err := json.Unmarshal(raw, &on); err != nil {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "dispatch_full_permission must be a boolean")
					return
				}
				mode := "ask"
				if on {
					mode = "full"
				}
				body["orchestrator_permission"], _ = json.Marshal(mode)
			}
			delete(body, "dispatch_full_permission")
		}
		changes, ok := daemonports.ValidateSettingsChanges(w, body)
		if !ok {
			return
		}
		var err error
		var values nextconfig.Values
		if len(changes) == 0 {
			values, err = f.Read()
		} else {
			values, err = f.Set(changes)
		}
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		if s.runtime.WorkflowSettingsChanged != nil {
			s.runtime.WorkflowSettingsChanged(changes, values)
		}
		answer, err := read()
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, answer)
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}
