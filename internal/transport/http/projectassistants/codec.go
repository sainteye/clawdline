package projectassistants

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// BodyTooLargeField is the failure field returned when a request body exceeds its bound.
const BodyTooLargeField = "body"

// Failure constructs a typed *pa.Failure.
func Failure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

// WireFailure converts a domain failure into its contract wire form.
func WireFailure(value pa.Failure) contract.ProjectAssistantFailure {
	return contract.ProjectAssistantFailure{
		Code:              contract.ProjectAssistantErrorCode(value.Code),
		Field:             value.Field,
		RetryAfterSeconds: value.RetryAfterSeconds,
	}
}

// DecodeLimit strictly decodes one bounded JSON object body into T, rejecting
// invalid UTF-8, trailing tokens, unknown fields, duplicate keys, null values,
// and missing required contract keys.
func DecodeLimit[T any](w http.ResponseWriter, r *http.Request, limit int64) (T, error) {
	var value T
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return value, Failure(pa.CapacityFull, BodyTooLargeField)
		}
		return value, Failure(pa.Invalid, "body")
	}
	if !utf8.Valid(raw) {
		return value, Failure(pa.Invalid, "body")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&value); err != nil {
		return value, Failure(pa.Invalid, "body")
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return value, Failure(pa.Invalid, "body")
	}
	normalized, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	input, err := strictJSONObject(json.NewDecoder(bytes.NewReader(raw)))
	if err != nil {
		return value, err
	}
	var expected any
	if err = json.Unmarshal(normalized, &expected); err != nil {
		return value, err
	}
	switch any(value).(type) {
	case contract.ProjectAssistantCreateRequest, contract.ProjectAssistantEditRequest, contract.ProjectAssistantTeamSettingsRequest:
		inObject, _ := input.(map[string]any)
		outObject, _ := expected.(map[string]any)
		inSettings, _ := inObject["settings"].(map[string]any)
		outSettings, _ := outObject["settings"].(map[string]any)
		if agents, ok := inSettings["fallback_agents"].([]any); ok && len(agents) == 0 && outSettings != nil {
			outSettings["fallback_agents"] = []any{}
		}
		if steps, ok := inSettings["fallback_steps"].([]any); ok && len(steps) == 0 && outSettings != nil {
			outSettings["fallback_steps"] = []any{}
		}
		if tools, ok := inSettings["tools"].([]any); ok && len(tools) == 0 && outSettings != nil {
			outSettings["tools"] = []any{}
		}
	case contract.ProjectAssistantSendRequest:
		inObject, _ := input.(map[string]any)
		_, hasText := inObject["text"]
		if v := any(value).(contract.ProjectAssistantSendRequest); !hasText && (v.Compact || v.CallStarted || v.ResumeTurnID != "") {
			outObject, _ := expected.(map[string]any)
			delete(outObject, "text")
		}
	case contract.ProjectAssistantGroupSendRequest:
		inObject, _ := input.(map[string]any)
		_, hasText := inObject["text"]
		if v := any(value).(contract.ProjectAssistantGroupSendRequest); !hasText && len(v.Images) > 0 {
			outObject, _ := expected.(map[string]any)
			delete(outObject, "text")
		}
	}
	if _, object := input.(map[string]any); !object || !strictJSONShape(input, expected) {
		return value, Failure(pa.Invalid, "body")
	}
	return value, nil
}

// strictJSONObject retains duplicate-key evidence before maps could discard it.
func strictJSONObject(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil || token == nil {
		return nil, Failure(pa.Invalid, "body")
	}
	if delimiter, ok := token.(json.Delim); ok {
		switch delimiter {
		case '{':
			object := map[string]any{}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, Failure(pa.Invalid, "body")
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, Failure(pa.Invalid, "body")
				}
				if _, exists := object[key]; exists {
					return nil, Failure(pa.Invalid, "body")
				}
				object[key], err = strictJSONObject(decoder)
				if err != nil {
					return nil, err
				}
			}
			if _, err = decoder.Token(); err != nil {
				return nil, Failure(pa.Invalid, "body")
			}
			return object, nil
		case '[':
			array := []any{}
			for decoder.More() {
				item, err := strictJSONObject(decoder)
				if err != nil {
					return nil, err
				}
				array = append(array, item)
			}
			if _, err = decoder.Token(); err != nil {
				return nil, Failure(pa.Invalid, "body")
			}
			return array, nil
		}
		return nil, Failure(pa.Invalid, "body")
	}
	return token, nil
}

func strictJSONShape(input, expected any) bool {
	switch value := input.(type) {
	case map[string]any:
		other, ok := expected.(map[string]any)
		if !ok || len(value) != len(other) {
			return false
		}
		for key, item := range value {
			target, exists := other[key]
			if !exists || !strictJSONShape(item, target) {
				return false
			}
		}
	case []any:
		other, ok := expected.([]any)
		if !ok || len(value) != len(other) {
			return false
		}
		for i := range value {
			if !strictJSONShape(value[i], other[i]) {
				return false
			}
		}
	}
	return input != nil && expected != nil
}

// WriteFailure maps err to its Bot contract HTTP status and JSON error envelope.
func WriteFailure(w http.ResponseWriter, err error, markRefusal func(http.ResponseWriter, string, string)) {
	failure := pa.Failure{Code: pa.Code(err)}
	var typed *pa.Failure
	if errors.As(err, &typed) {
		failure = *typed
	}
	status := http.StatusServiceUnavailable
	switch failure.Code {
	case pa.Invalid:
		status = http.StatusBadRequest
	case pa.Disabled, pa.ReadOnly, pa.Unpaired, pa.Revoked, pa.ScopeDenied, pa.ScopeExpansionDenied:
		status = http.StatusForbidden
	case pa.NotFound:
		status = http.StatusNotFound
	case pa.StaleGeneration, pa.StaleVersion, pa.IdempotencyConflict, pa.ContextStale:
		status = http.StatusConflict
	case pa.Expired, pa.CursorExpired:
		status = http.StatusGone
	case pa.CapacityFull:
		status = http.StatusTooManyRequests
	case pa.Unsupported, pa.ProviderVersionUnsupported, pa.ResumeUnsupported:
		status = http.StatusNotImplemented
	case pa.OutcomeUnknown, pa.ExecutionEffectUnknown:
		status = http.StatusInternalServerError
	}
	if failure.Code == pa.CapacityFull && failure.Field == BodyTooLargeField {
		status = http.StatusRequestEntityTooLarge
	}
	if failure.Code == pa.CapacityFull && failure.RetryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(failure.RetryAfterSeconds, 10))
	}
	if markRefusal != nil {
		markRefusal(w, string(failure.Code), failure.Field)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contract.ProjectAssistantErrorResponse{
		ContractVersion: pa.ContractVersion,
		Error:           WireFailure(failure),
	})
}

func WireBotKey(value pa.BotKey) contract.ProjectAssistantBotKey {
	var out contract.ProjectAssistantBotKey
	out.MachineID = value.MachineID
	out.BotID = value.BotID
	return out
}

func WireAppearance(value pa.Appearance) contract.ProjectAssistantAppearance {
	var out contract.ProjectAssistantAppearance
	out.Shape = contract.ProjectAssistantShape(value.Shape)
	out.Color = value.Color
	return out
}
