package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// settingsFiles holds one settings file per state directory, so every request
// for the same file waits on the same lock. A test server with a directory of
// its own gets a file of its own.
var settingsFiles sync.Map // dir -> *nextconfig.File

// settingsRequestBodyLimit bounds both the full local settings write and the
// two-key route carried to Cloud. The latter has the same bound before and
// after transport (internal/app/cloudops.defaultModelsCloudBodyLimit).
const settingsRequestBodyLimit = capacity.DefaultModelsBodyBytes

// settingsFile is this daemon's own config.json. The retired Swift app's
// directory is refused, spelled as the fixed path that app always used.
func (s *Server) settingsFile() *nextconfig.File { return SettingsFile(s.cfg.Dir) }

// SettingsFile returns the shared settings reader and writer for a state directory.
func SettingsFile(dir string) *nextconfig.File {
	if f, ok := settingsFiles.Load(dir); ok {
		return f.(*nextconfig.File)
	}
	f, _ := settingsFiles.LoadOrStore(dir, nextconfig.Open(dir, swiftDirs()...))
	return f.(*nextconfig.File)
}

// ValidateSettingsChanges validates settings with the shared file contract.
func ValidateSettingsChanges(w http.ResponseWriter, body map[string]json.RawMessage) (map[string]any, bool) {
	changes, refusal := settingsChanges(body)
	if refusal != nil {
		writeRawRefusal(w, http.StatusBadRequest, refusal.code, refusal.message)
		return nil, false
	}
	return changes, true
}

type settingsRefusal struct{ code, message string }

// settingsChanges turns a request body into the keys to write.
//
// A key the file does not set is refused rather than carried through, which is
// the schema's `additionalProperties: false` and also the only thing standing
// between this route and a page writing `status_dir`. A key whose value is null
// is left as it is, which is what the schema says a null means.
func settingsChanges(body map[string]json.RawMessage) (map[string]any, *settingsRefusal) {
	changes := map[string]any{}
	for name, raw := range body {
		// The built-in Cloudflare tunnel was removed; its keys are named in
		// the refusal rather than called unknown, so a script that still
		// writes them learns where remote access went.
		if nextconfig.RetiredCloudflareKey(name) {
			return nil, &settingsRefusal{"retired_setting", name + ": the built-in Cloudflare tunnel was removed; " +
				"reach this machine through Tailscale Serve (tailscale_hostname) or Clawdline Cloud"}
		}
		// The settings page's "Got it" under the retirement notice: the old
		// keys leave the file, and the notice with them.
		if name == "cloudflare_tunnel_retired" {
			if string(raw) != "false" {
				return nil, &settingsRefusal{"bad_request", "cloudflare_tunnel_retired is only ever written false, to dismiss the notice"}
			}
			for _, key := range nextconfig.RetiredCloudflareKeys {
				changes[key] = nextconfig.Remove
			}
			continue
		}
		if name == "browser_policy" {
			policy, err := nextconfig.DecodeBrowserPolicy(raw)
			if err != nil {
				return nil, &settingsRefusal{"browser_bad_request", "The browser policy must list each browser once and give each one an automatic-selection switch."}
			}
			changes[name] = policy
			continue
		}
		key, known := nextconfig.SettableByName(name)
		if !known {
			return nil, &settingsRefusal{"bad_request", "not a key this app sets: " + name}
		}
		if string(raw) == "null" {
			if name == "project_assistants_enabled" {
				return nil, &settingsRefusal{"bad_request", "project_assistants_enabled requires a boolean"}
			}
			continue
		}
		value, ok := settingsValue(key, raw)
		if !ok || !key.Allows(value) {
			return nil, &settingsRefusal{settingsRefusalCode(key), settingsRefusalMessage(key, raw)}
		}
		changes[name] = value
	}
	return changes, nil
}

// settingsValue decodes one value in the shape its key holds.
func settingsValue(key nextconfig.Settable, raw json.RawMessage) (any, bool) {
	switch key.Kind {
	case "string":
		var s string
		return s, json.Unmarshal(raw, &s) == nil
	case "bool":
		var b bool
		return b, json.Unmarshal(raw, &b) == nil
	case "strings":
		var list []string
		return list, json.Unmarshal(raw, &list) == nil && list != nil
	case "number":
		var f float64
		return f, json.Unmarshal(raw, &f) == nil
	case "int":
		var i int64
		// A JSON number with a fraction is not an integer, and `json` would
		// take 1.5 for 1 without saying so.
		if err := json.Unmarshal(raw, &i); err != nil {
			return nil, false
		}
		var f float64
		if json.Unmarshal(raw, &f) == nil && f != float64(i) {
			return nil, false
		}
		return i, true
	}
	return nil, false
}

func settingsRefusalCode(key nextconfig.Settable) string {
	if key.Refusal != "" {
		return key.Refusal
	}
	return "invalid_" + key.Name
}

func settingsRefusalMessage(key nextconfig.Settable, raw json.RawMessage) string {
	said := string(raw)
	if len(said) > 120 {
		said = said[:120] + "…"
	}
	if key.Because != "" {
		return key.Name + ": " + key.Because + ", not " + said
	}
	switch key.Kind {
	case "bool":
		return key.Name + ": true or false, not " + said
	case "number", "int":
		return key.Name + ": a number this file accepts, not " + said
	}
	return key.Name + ": not a value this file accepts"
}

// settingsSnapshotKeys is the set of file keys the snapshot carries, so a hand
// edit that happens to have written `path` into the file cannot set the answer's
// own `path`.
var settingsSnapshotKeys = func() map[string]bool {
	out := map[string]bool{"on_state_change": true, "browser_policy": true}
	for _, key := range nextconfig.Settables {
		out[key.Name] = true
	}
	return out
}()

// SettingsSnapshot fills the generated answer from the file.
//
// By the json tag rather than field by field, so the answer cannot fall behind
// the schema it was generated from: a key added to `settings.schema.json` and
// to `Settables` is carried here the moment the types are regenerated. A value
// whose JSON is the wrong shape for its field is left out, which is what the
// schema's null means — the file says something this app does not read.
func SettingsSnapshot(f *nextconfig.File, v nextconfig.Values) contract.SettingsSnapshot {
	out := contract.SettingsSnapshot{Exists: v.Exists, Path: f.Path()}
	value := reflect.ValueOf(&out).Elem()
	fields := value.Type()
	for i := 0; i < fields.NumField(); i++ {
		name := strings.Split(fields.Field(i).Tag.Get("json"), ",")[0]
		if !settingsSnapshotKeys[name] {
			continue
		}
		raw, ok := v.Raw[name]
		if name == "browser_policy" {
			if policy, err := v.BrowserPolicy(); err == nil {
				raw, _ = json.Marshal(policy)
				ok = true
			}
		}
		if name == "project_assistants_enabled" {
			raw, _ = json.Marshal(v.ProjectAssistantsEnabled())
			ok = true
		}
		if name == "browser_mode" {
			raw, _ = json.Marshal(v.BrowserMode())
			ok = true
		}
		if name == "browser_enabled" {
			if _, explicit := v.Raw["browser_mode"]; explicit {
				on, _ := v.Bool(name)
				raw, _ = json.Marshal(on)
				ok = true
			}
		}
		if !ok {
			continue
		}
		field := value.Field(i)
		if err := json.Unmarshal(raw, field.Addr().Interface()); err != nil {
			// A half-decoded slice is worse than an absent one.
			field.SetZero()
		}
	}
	// A file from before the built-in Cloudflare tunnel was removed still
	// holds its configuration. It starts nothing; the flag lets the settings
	// page say why, once.
	out.CloudflareTunnelRetired = nextconfig.CloudflareTunnelRetired(v)
	return out
}

// writeSettingsFailure names which of the failures this was. A file somebody
// broke by hand is theirs to fix and says where it is; the rest are this
// daemon's.
func writeSettingsFailure(w http.ResponseWriter, f *nextconfig.File, err error) {
	WriteSettingsFailure(w, f, err)
}

// WriteBrowserSetupRequired reports a browser that must complete its connection setup.
func WriteBrowserSetupRequired(w http.ResponseWriter) {
	writeRefusal(w, http.StatusConflict, string(browserbridge.SetupRequired), "This browser's extension setup is not confirmed. Set it up from Settings, Chrome.")
}

// WriteSettingsFailure reports a settings validation or persistence failure.
func WriteSettingsFailure(w http.ResponseWriter, f *nextconfig.File, err error) {
	if errors.Is(err, browserbridge.SetupRequired) {
		WriteBrowserSetupRequired(w)
		return
	}
	if errors.Is(err, nextconfig.ErrBrowserMode) || errors.Is(err, nextconfig.ErrBrowserPolicy) {
		writeRefusal(w, http.StatusBadRequest, "browser_bad_request", "Choose a valid browser policy without mixing ordered selection and legacy mode settings.")
		return
	}

	switch {
	case errors.Is(err, nextconfig.ErrNotObject):
		writeRawRefusal(w, http.StatusConflict, "settings_file_invalid", f.Path()+" is not a JSON object; it was left as it is")
	case errors.Is(err, nextconfig.ErrForeignDir):
		writeRawRefusal(w, http.StatusInternalServerError, "settings_dir_refused", err.Error())
	default:
		writeRawRefusal(w, http.StatusInternalServerError, "settings_unavailable", err.Error())
	}
}

// applyITermScan requires explicit consent even for existing installations.
// The old scan key only controls polling after integration has been enabled.
func applyITermScan(v nextconfig.Values) {
	enabled, _ := v.Bool("iterm_integration")
	terminal.SetITermIntegration(enabled)
	on, ok := v.Bool("iterm_scan")
	terminal.SetITermScan(!ok || on)
}

// ApplyITermScan applies the same consent and scan switches as daemon startup.
func ApplyITermScan(v nextconfig.Values) { applyITermScan(v) }
