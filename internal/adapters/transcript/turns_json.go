package transcript

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// ---------- Terminal text ----------

// plain removes terminal controls: CSI and OSC sequences whole, other escapes
// with the character after them, and C0 controls other than newline and tab.
// An unterminated sequence consumes the rest rather than leaking its payload.
func plain(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	dirty := false
	for i := 0; i < len(text); i++ {
		if c := text[i]; c == 0x1b || (c < 0x20 && c != '\n' && c != '\t') {
			dirty = true
			break
		}
	}
	if !dirty {
		return text
	}
	runes := []rune(text)
	var out strings.Builder
	for i := 0; i < len(runes); {
		r := runes[i]
		if r == 0x1b {
			if i+1 >= len(runes) {
				break
			}
			switch runes[i+1] {
			case '[':
				j := i + 2
				for j < len(runes) && !(runes[j] >= '@' && runes[j] <= '~') {
					j++
				}
				i = min(j+1, len(runes))
			case ']':
				j := i + 2
				for j < len(runes) {
					if runes[j] == 0x07 {
						j++
						break
					}
					if runes[j] == 0x1b && j+1 < len(runes) && runes[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			default:
				i += 2
			}
			continue
		}
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f) {
			out.WriteRune(r)
		}
		i++
	}
	return out.String()
}

// ---------- JSON, read the way the Swift app reads it ----------

// object is one JSON object with its values left raw. A field is read only
// when it has the type asked for, as `as? String` reads it there: a record
// with an unexpected type in one field is not thrown away whole.
type object map[string]json.RawMessage

func decodeObject(b []byte) (object, bool) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' {
		return nil, false
	}
	var o object
	if json.Unmarshal(b, &o) != nil {
		return nil, false
	}
	return o, true
}

func rawObject(raw json.RawMessage) (object, bool) { return decodeObject(raw) }

func rawString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func isArray(raw json.RawMessage) bool { return len(raw) > 0 && raw[0] == '[' }

func rawArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	if !isArray(raw) {
		return nil, false
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil, false
	}
	return list, true
}

// rawObjects is a list whose every element is an object, as
// `as? [[String: Any]]` requires; one element of another type fails it.
func rawObjects(raw json.RawMessage) ([]object, bool) {
	list, ok := rawArray(raw)
	if !ok {
		return nil, false
	}
	out := make([]object, 0, len(list))
	for _, item := range list {
		o, ok := rawObject(item)
		if !ok {
			return nil, false
		}
		out = append(out, o)
	}
	return out, true
}

func (o object) str(key string) (string, bool) { return rawString(o[key]) }

func (o object) strPtr(key string) *string {
	if s, ok := o.str(key); ok {
		return &s
	}
	return nil
}

// clean is a string field trimmed, or "" when it is not a string.
func (o object) clean(key string) string {
	s, _ := o.str(key)
	return strings.TrimSpace(s)
}

func (o object) object(key string) (object, bool) { return rawObject(o[key]) }

func (o object) objects(key string) ([]object, bool) { return rawObjects(o[key]) }

func (o object) boolean(key string) (bool, bool) {
	switch string(o[key]) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// integer is a JSON number with no fractional part, and never a boolean.
func (o object) integer(key string) (int64, bool) {
	raw := o[key]
	if len(raw) == 0 || !(raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9')) {
		return 0, false
	}
	if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return n, true
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || f != float64(int64(f)) {
		return 0, false
	}
	return int64(f), true
}

// truncated is a number field as `NSNumber.int64Value` reads it: towards
// zero, and 0 when the field is absent or not a number.
func (o object) truncated(key string) int64 {
	raw := o[key]
	if len(raw) == 0 || !(raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9')) {
		return 0
	}
	if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return n
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return 0
	}
	return int64(f)
}

// time is an ISO 8601 timestamp with fractional seconds, as Unix seconds, or
// 0. The Swift app's formatter requires the fraction, so this does too.
func (o object) time(key string) int64 {
	s, ok := o.str(key)
	if !ok || len(s) < 20 || s[19] != '.' {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// encodeJSON writes a value the way the Swift app's serializer does with
// `.withoutEscapingSlashes`: no HTML escaping, no trailing newline.
func encodeJSON(v any) (string, bool) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "", false
	}
	return strings.TrimSuffix(buf.String(), "\n"), true
}
