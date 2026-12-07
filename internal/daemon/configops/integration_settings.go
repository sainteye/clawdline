package configops

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// integrationSettingsRoute exposes only machine-wide opt-ins. A partial write
// cannot modify another integration or unrelated machine settings.
func (s *Service) integrationSettingsRoute(w http.ResponseWriter, r *http.Request) {
	f := s.settingsFile()
	read := func() (map[string]any, error) {
		values, err := f.Read()
		if err != nil {
			return nil, err
		}
		profile, err := nextconfig.WorkflowProfile(values)
		if err != nil {
			return nil, err
		}
		codegraph, _ := values.Bool("codegraph_enabled")
		images, _ := values.Bool("space_saving_images")
		tools, _ := values.Bool("tool_library_suggestions_enabled")
		return map[string]any{"workflow_profile": profile, "workflow_skills_enabled": profile == "superpowers", "codegraph_enabled": codegraph, "space_saving_images": images, "tool_library_suggestions_enabled": tools}, nil
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost:
		if contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || contentType != "application/json" {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "An integration settings write is application/json.")
			return
		}
		var body map[string]json.RawMessage
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsRequestBodyLimit))
		if decoder.Decode(&body) != nil || body == nil || decoder.Decode(new(any)) != io.EOF {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "That body is not an integration settings change.")
			return
		}
		changes := make(map[string]any, len(body))
		for name, raw := range body {
			if name != "workflow_skills_enabled" && name != "codegraph_enabled" && name != "workflow_profile" && name != "space_saving_images" && name != "tool_library_suggestions_enabled" {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Not an integration setting key: "+name)
				return
			}
			var value any
			if json.Unmarshal(raw, &value) != nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "An integration setting must be a boolean.")
				return
			}
			if name == "workflow_profile" {
				id, ok := value.(string)
				if !ok || (id != "clawdline" && id != "superpowers" && id != "poteto") {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_workflow_profile", "Choose clawdline, superpowers or poteto.")
					return
				}
				changes[name] = id
				continue
			}
			on, ok := value.(bool)
			if !ok {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "An integration setting must be a boolean.")
				return
			}
			changes[name] = on
		}
		if _, profile := changes["workflow_profile"]; profile {
			if _, legacy := changes["workflow_skills_enabled"]; legacy {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "conflicting_workflow_settings", "Send either workflow_profile or the legacy opt-in, not both.")
				return
			}
			changes["workflow_skills_enabled"] = changes["workflow_profile"] == "superpowers"
		} else if legacy, ok := changes["workflow_skills_enabled"].(bool); ok {
			changes["workflow_profile"] = "clawdline"
			if legacy {
				changes["workflow_profile"] = "superpowers"
			}
		}
		if len(changes) != 0 {
			if _, err := f.Set(changes); err != nil {
				daemonports.WriteSettingsFailure(w, f, err)
				return
			}
		}
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
		return
	}
	answer, err := read()
	if err != nil {
		daemonports.WriteSettingsFailure(w, f, err)
		return
	}
	httptransport.WriteJSON(w, answer)
}
