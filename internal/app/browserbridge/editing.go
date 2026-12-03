package browserbridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
)

const (
	ElementAmbiguous Refusal = "browser_element_ambiguous"
	FieldUnavailable Refusal = "browser_field_unavailable"
	NoSelection      Refusal = "browser_no_selection"
	SelectionTooBig  Refusal = "browser_selection_too_large"
	EditRejected     Refusal = "browser_edit_rejected"
)

// Editing keys work inside the web editor and never use the computer clipboard.
var editingKeys = map[string]string{
	"selectall": "SelectAll", "a": "SelectAll",
	"clear": "Clear",
	"copy":  "Copy", "c": "Copy",
	"cut": "Cut", "x": "Cut",
	"paste": "Paste", "v": "Paste",
	"undo": "Undo", "z": "Undo",
	"redo": "Redo", "shift+z": "Redo", "y": "Redo",
}

func editingKey(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	key = strings.ReplaceAll(key, "⌘", "cmd+")
	key = strings.ReplaceAll(key, "⇧", "shift+")
	key = strings.ReplaceAll(key, " ", "")
	if !strings.Contains(key, "+") {
		// A bare letter still follows the old unknown-key behavior.
		switch key {
		case "selectall", "clear", "copy", "cut", "paste", "undo", "redo":
			return editingKeys[key]
		}
		return ""
	}
	key, leadShift := strings.CutPrefix(key, "shift+")
	modifier, rest, found := strings.Cut(key, "+")
	if !found {
		return ""
	}
	switch modifier {
	case "cmd", "command", "meta", "ctrl", "control", "controlormeta":
		rest, tailShift := strings.CutPrefix(rest, "shift+")
		if leadShift || tailShift {
			rest = "shift+" + rest
		}
		switch rest {
		case "a", "c", "x", "v", "z", "shift+z", "y":
			return editingKeys[rest]
		}
	}
	return ""
}

func extensionEditing(op string, args json.RawMessage) bool {
	switch op {
	case "fill", "copy", "cut", "paste", "select", "check", "upload", "wait":
		return true
	case "key":
		var key struct {
			Key string `json:"key"`
		}
		return json.Unmarshal(args, &key) == nil && editingKey(key.Key) != ""
	}
	return false
}

func editingArgs(op string, raw json.RawMessage) (json.RawMessage, error) {
	var a struct {
		Tab     int     `json:"tab,omitempty"`
		Key     string  `json:"key,omitempty"`
		Label   string  `json:"label,omitempty"`
		Within  string  `json:"within,omitempty"`
		Text    *string `json:"text,omitempty"`
		Option  string  `json:"option,omitempty"`
		Checked *bool   `json:"checked,omitempty"`
		Name    string  `json:"name,omitempty"`
		MIME    string  `json:"mime,omitempty"`
		Data    *string `json:"data,omitempty"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 0 && dec.Decode(&a) != nil {
		return nil, BadRequest
	}
	if a.Tab < 0 {
		return nil, badArg("tab", "use a positive tab number")
	}
	if a.Label != "" && strings.TrimSpace(a.Label) == "" {
		return nil, badArg("label", "give a visible field label")
	}
	if a.Within != "" && (strings.TrimSpace(a.Within) == "" || (a.Label == "" && op != "wait")) {
		return nil, badArg("within", "also give a field label")
	}
	labelRequired := false
	operation := op
	if op == "key" {
		a.Key = editingKey(a.Key)
		operation = strings.ToLower(a.Key)
	}
	switch operation {
	case "fill":
		if a.Text == nil {
			return nil, badArg("text", "give the replacement explicitly; an empty string clears the field")
		}
	case "clear":
		empty := ""
		a.Text = &empty
	case "paste":
		if a.Text == nil || *a.Text == "" {
			return nil, badArg("text", "give the text to paste")
		}
	case "select":
		labelRequired = true
		if strings.TrimSpace(a.Option) == "" {
			return nil, badArg("option", "give the visible option label")
		}
	case "check":
		labelRequired = true
		if a.Checked == nil {
			return nil, badArg("checked", "give true or false")
		}
	case "wait":
		hasLabel := strings.TrimSpace(a.Label) != ""
		hasText := a.Text != nil && strings.TrimSpace(*a.Text) != ""
		if hasLabel == hasText {
			return nil, badArg("label", "give either the element label or visible text to wait for")
		}
	case "upload":
		labelRequired = true
		if strings.TrimSpace(a.Name) == "" || strings.ContainsAny(a.Name, "/\\\x00\r\n") || a.Name == "." || a.Name == ".." {
			return nil, badArg("name", "give a filename without a directory")
		}
		if a.Data == nil {
			return nil, badArg("data", "give the user-specified file bytes as base64")
		}
		if _, err := base64.StdEncoding.DecodeString(*a.Data); err != nil {
			return nil, badArg("data", "give valid base64")
		}
	}
	if labelRequired && strings.TrimSpace(a.Label) == "" {
		return nil, badArg("label", "give the exact field label")
	}
	out, err := json.Marshal(a)
	if err != nil || len(out) > MaxArgBytes {
		return nil, BadRequest
	}
	return out, nil
}

// checkedAgentArgs is what the extension receives: a click with a label or a
// CSS-pixel point, a viewport preset or size. A refusal names the field.
func checkedAgentArgs(op string, args json.RawMessage) (json.RawMessage, error) {
	if extensionEditing(op, args) {
		return editingArgs(op, args)
	}
	switch op {
	case "click":
		return agentClick(args)
	case "viewport":
		return agentViewport(args)
	}
	return args, nil
}

// extensionFailure turns the extension's failure text into the typed refusal
// it names, or an ExtensionError carrying the text.
func extensionFailure(op, message string) error {
	switch Refusal(message) {
	case Closing, Disabled, Stopped, PersonControlling, TimedOut, StateWriteFailed, SecretInputFailed, NoTab, QueueFull, Cancelled, SetupRequired, ExtensionReloadRequired, OtherSessionsTab, NotFound, ElementAmbiguous, FieldUnavailable, NoSelection, SelectionTooBig, EditRejected:
		return Refusal(message)
	}
	if strings.HasPrefix(message, string(OtherDebugger)) {
		return OtherDebugger
	}
	if op == "click" {
		if missing := clickNotFound(message); missing != nil {
			return missing
		}
	}
	return &ExtensionError{Message: message}
}

// A page can echo a secret into any error string. Only closed refusal codes
// are safe to retain for a sensitive operation.
func secretSafeError(raw string) string {
	switch Refusal(raw) {
	case Disabled, WrongMode, Closing, HostMissing, Stopped, PersonControlling, OtherSessionsTab, QueueFull, TimedOut, BadRequest, NoTab, OtherDebugger, StateWriteFailed, SecretInputFailed, Cancelled, SetupRequired, ExtensionReloadRequired, NotFound, ElementAmbiguous, FieldUnavailable, NoSelection, SelectionTooBig, EditRejected:
		return raw
	}
	return string(SecretInputFailed)
}

type agentCommandArgs struct {
	Tab    int    `json:"tab"`
	URL    string `json:"url"`
	Text   string `json:"text"`
	Secret bool   `json:"secret"`
}

// The daemon also protects results from an older or stale worker.
func protectBrowserResult(result Result, private bool) Result {
	result.Password = result.Password || private
	if result.Password {
		result.URL, result.Target, result.Thumb = "", "", ""
		if result.OK {
			result.Error = ""
		} else {
			result.Error = secretSafeError(result.Error)
		}
	}
	return result
}

func (b *Bridge) recordAgentResult(conversation, op string, tab int, args agentCommandArgs, result Result, err error, person, private bool) {
	if result.URL == "" {
		result.URL = args.URL
	}
	if err != nil && result.Error == "" {
		result.Error = err.Error()
	}
	if private {
		result = protectBrowserResult(result, true)
	}
	if args.Secret || !result.OK {
		result.Password = true
		result.Thumb = ""
	}
	b.recordAs(conversation, op, tab, args.Text, result, person)
}
