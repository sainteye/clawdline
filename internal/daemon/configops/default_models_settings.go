package configops

import (
	"encoding/json"
	"mime"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/openrouter"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// defaultModelsRoute is the narrow settings surface carried to a paired Cloud
// console. It deliberately does not reuse settingsRoute's GET response: a
// phone choosing the defaults for new Sessions has no reason to receive the
// hotkey, remote hostname, shell or any other machine setting.
func (s *Service) defaultModelsRoute(w http.ResponseWriter, r *http.Request) {
	f := s.settingsFile()
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		v, err := f.Read()
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, s.defaultModelsSnapshot(f, v))
	case http.MethodPost:
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type",
				"a default model write is application/json")
			return
		}
		var body map[string]json.RawMessage
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsRequestBodyLimit))
		if err := dec.Decode(&body); err != nil || body == nil {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a default model change")
			return
		}
		if raw, present := body["openrouter_key"]; present {
			var key *string
			if len(body) != 1 || json.Unmarshal(raw, &key) != nil || key == nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Send the OpenRouter key separately.")
				return
			}
			if err := openrouter.Save(s.stateDir, *key); err != nil {
				if err == openrouter.ErrInvalid {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Invalid OpenRouter API key.")
				} else {
					httptransport.WriteRefusal(w, http.StatusInternalServerError, "settings_unwritable", "Could not save the OpenRouter key.")
				}
				return
			}
			delete(body, "openrouter_key")
		}
		for name := range body {
			if name != "codex_default_model" && name != "claude_default_model" && name != "codex_default_effort" && name != "antigravity_default_model" && name != "antigravity_default_effort" {
				httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request", "not a default model key: "+name)
				return
			}
		}
		changes, ok := daemonports.ValidateSettingsChanges(w, body)
		if !ok {
			return
		}
		// A new default the agent's own list does not offer would fail every
		// dispatch that uses it; refuse it here, naming what is offered. The
		// value already saved is not rechecked, so other defaults stay editable.
		if model, ok := changes["antigravity_default_model"].(string); ok && model != "" && model != savedDefaultModel(f, "antigravity_default_model") {
			if offered, available := s.ModelOffered(projects.AssistantAntigravity, model); !offered {
				httptransport.WriteRawRefusal(w, http.StatusUnprocessableEntity, "model_not_offered",
					"Antigravity does not offer "+model+"; available: "+strings.Join(available, ", "))
				return
			}
		}
		var (
			v   nextconfig.Values
			err error
		)
		if len(changes) == 0 {
			v, err = f.Read()
		} else {
			v, err = f.Set(changes)
		}
		if err != nil {
			daemonports.WriteSettingsFailure(w, f, err)
			return
		}
		httptransport.WriteJSON(w, s.defaultModelsSnapshot(f, v))
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

func savedDefaultModel(f *nextconfig.File, key string) string {
	v, err := f.Read()
	if err != nil {
		return ""
	}
	model, _ := v.String(key)
	return model
}

type defaultModelsAnswer struct {
	OpenRouterConfigured bool                            `json:"openrouter_configured"`
	Antigravity          *string                         `json:"antigravity_default_model"`
	AntigravityEffort    *string                         `json:"antigravity_default_effort"`
	CodexEffort          *string                         `json:"codex_default_effort"`
	Codex                *string                         `json:"codex_default_model"`
	Claude               *string                         `json:"claude_default_model"`
	Models               map[string][]defaultModelOption `json:"models"`
}

type defaultModelOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// The lists are the model catalog's (model_catalog.go), so this picker and
// every other screen offer the same models for one agent.
func (s *Service) defaultModelsSnapshot(f *nextconfig.File, v nextconfig.Values) defaultModelsAnswer {
	snapshot := daemonports.SettingsSnapshot(f, v)
	models := map[string][]defaultModelOption{"codex": {}, "claude": {}, "antigravity": {}}
	for _, assistant := range []string{"codex", "claude", "antigravity"} {
		catalog, _ := s.ReadModelCatalog(assistant)
		for _, model := range catalog.Models {
			models[assistant] = append(models[assistant], defaultModelOption{Value: model.Value, Label: model.Name})
		}
	}
	// No installed native model-list source: an empty catalog means unknown.
	var nativeModel, nativeEffort *string
	if model, ok := v.String("antigravity_default_model"); ok && nextconfig.ValidDefaultModel(model) {
		nativeModel = &model
	}
	if effort, ok := v.String("antigravity_default_effort"); ok {
		nativeEffort = &effort
	}
	return defaultModelsAnswer{
		OpenRouterConfigured: openrouter.Ready(s.stateDir),
		Antigravity:          nativeModel, AntigravityEffort: nativeEffort,
		Codex: snapshot.CodexDefaultModel, CodexEffort: snapshot.CodexDefaultEffort, Claude: snapshot.ClaudeDefaultModel, Models: models,
	}
}
