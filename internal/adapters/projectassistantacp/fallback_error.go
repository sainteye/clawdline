package projectassistantacp

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// providerFailure keeps ACP's code, allowlisted category, and a bounded
// redacted Detail for chat display while keeping Error() free of native text.
// Like Codync's rpc_error/codex_kind, the first string field wins before
// validation; an invalid errorKind cannot fall through to category.
func providerFailure(agent pa.Agent, r *rpcError) *app.ProviderFailure {
	var data struct {
		ErrorKind      *string         `json:"errorKind"`
		Category       *string         `json:"category"`
		CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
		Details        string          `json:"details"`
	}
	// A malformed details field must not discard valid classification metadata.
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(r.Data, &fields)
	if json.Unmarshal(fields["errorKind"], &data.ErrorKind) != nil {
		data.ErrorKind = nil
	}
	if json.Unmarshal(fields["category"], &data.Category) != nil {
		data.Category = nil
	}
	_ = json.Unmarshal(fields["details"], &data.Details)
	data.CodexErrorInfo = fields["codexErrorInfo"]
	kind := ""
	switch {
	case data.ErrorKind != nil:
		kind = *data.ErrorKind
	case data.Category != nil:
		kind = *data.Category
	default:
		kind = codexErrorKind(data.CodexErrorInfo)
	}
	if !validErrorKind(kind) {
		kind = ""
	}
	// Upstream checks the message and details, including string-valued data.
	// This text is inspected only inside a genuine RPC error, never chat output.
	if data.Details == "" {
		_ = json.Unmarshal(r.Data, &data.Details)
	}
	reason := providerReason(r.Code, kind, r.Message+" "+data.Details)
	if specific := providerLimitReason(agent, r, fields, kind, data.Details); specific != "" {
		reason = specific
	}
	f := &app.ProviderFailure{
		Reason:  reason,
		RPCCode: r.Code,
		Detail:  providerErrorDetail(r.Message, data.Details, fields),
		Cause:   refusal(pa.Unsupported, "rpc_"+strconv.Itoa(r.Code)),
	}
	if f.LimitCode() != "" {
		f.ResetAt = limitResetAt(fields)
		if agent == pa.Codex && f.ResetAt == nil {
			var message string
			_ = json.Unmarshal(fields["message"], &message)
			f.ResetAt = codexResetTime(time.Now(), message)
		}
	}
	return f
}

func providerErrorDetail(rpcMessage, details string, fields map[string]json.RawMessage) string {
	var fieldMessage string
	_ = json.Unmarshal(fields["message"], &fieldMessage)
	for _, candidate := range []string{fieldMessage, details, rpcMessage} {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || strings.EqualFold(trimmed, "internal error") {
			continue
		}
		return pa.SanitizeFailureDetail(trimmed)
	}
	return pa.SanitizeFailureDetail(rpcMessage)
}

func providerLimitReason(agent pa.Agent, r *rpcError, fields map[string]json.RawMessage, kind, details string) app.ProviderFailureReason {
	if r.Code != -32603 && r.Code != -32003 && r.Code != 429 {
		return ""
	}
	var message string
	var status int
	_ = json.Unmarshal(fields["message"], &message)
	_ = json.Unmarshal(fields["http_status"], &status)
	switch agent {
	case pa.Grok:
		// Grok forwards a flattened backend code, sometimes inside data.message.
		if strings.Contains(details, "subscription:free-usage-exhausted") || strings.Contains(message, "subscription:free-usage-exhausted") {
			return app.ProviderUsageExhausted
		}
		if r.Code == -32003 {
			return app.ProviderRateLimited
		}
	case pa.Gemini:
		if kind == "quota_exhausted" || strings.HasPrefix(r.Message, "QUOTA_EXHAUSTED:") || strings.HasPrefix(message, "QUOTA_EXHAUSTED:") || strings.HasPrefix(details, "QUOTA_EXHAUSTED:") {
			return app.ProviderUsageExhausted
		}
		if status == 429 || r.Code == 429 || strings.HasPrefix(r.Message, "API error: 429") || strings.HasPrefix(details, "API error: 429") || strings.HasPrefix(message, "API error: 429") {
			return app.ProviderRateLimited
		}
	case pa.Codex:
		if kind == "http_connection_failed" || kind == "response_stream_connection_failed" || kind == "response_too_many_failed_attempts" {
			return codexHTTPRateLimit(fields["codexErrorInfo"], status)
		}
	}
	return ""
}

func codexHTTPRateLimit(raw json.RawMessage, status int) app.ProviderFailureReason {
	var variants map[string]struct {
		Status int `json:"httpStatusCode"`
	}
	_ = json.Unmarshal(raw, &variants)
	for _, name := range []string{"httpConnectionFailed", "responseStreamConnectionFailed", "responseTooManyFailedAttempts"} {
		if variants[name].Status == 429 || status == 429 {
			return app.ProviderRateLimited
		}
	}
	return ""
}

func limitResetAt(fields map[string]json.RawMessage) *time.Time {
	var seconds int64
	if json.Unmarshal(fields["resetsAt"], &seconds) == nil && seconds > 0 && seconds < time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).Unix() {
		at := time.Unix(seconds, 0).UTC()
		return &at
	}
	var at time.Time
	if json.Unmarshal(fields["reset_time"], &at) == nil && !at.IsZero() {
		at = at.UTC()
		return &at
	}
	return nil
}

var codexRetryDate = regexp.MustCompile(`^([A-Z][a-z]{2} [0-9]{1,2})(?:st|nd|rd|th)(, [0-9]{4} [0-9]{1,2}:[0-9]{2} [AP]M)$`)

// Codex formats a same-day retry in the native process's local time zone.
// The longer form includes an ordinal day and the year.
func codexResetTime(now time.Time, title string) *time.Time {
	lower := strings.ToLower(title)
	offset := strings.LastIndex(lower, "try again at ")
	if offset < 0 {
		return nil
	}
	value := strings.TrimSuffix(strings.TrimSpace(title[offset+len("try again at "):]), ".")
	layout := "Jan 2, 2006 3:04 PM"
	if date := codexRetryDate.FindStringSubmatch(value); date != nil {
		value = date[1] + date[2]
	} else {
		value = now.Format("Jan 2, 2006 ") + value
	}
	at, err := time.ParseInLocation(layout, value, now.Location())
	if err != nil {
		return nil
	}
	at = at.UTC()
	return &at
}

// AIR describes terminal limit failures separately from ordinary model text.
// Its actions distinguish account quota, temporary rate limits and context caps.
func airPromptFailure(agent pa.Agent, raw json.RawMessage, stopReason string, output bool) error {
	var response struct {
		Usage struct {
			OutputTokens *int64 `json:"outputTokens"`
		} `json:"usage"`
		Meta struct {
			JetBrains struct {
				AIR struct {
					Version int             `json:"version"`
					Failure json.RawMessage `json:"sessionFailure"`
				} `json:"air"`
			} `json:"jetbrains"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
	air := response.Meta.JetBrains.AIR
	if len(air.Failure) == 0 {
		return nil
	}
	var failure struct {
		ID       string    `json:"id"`
		Revision int64     `json:"revision"`
		Category string    `json:"category"`
		Title    string    `json:"title"`
		Severity string    `json:"severity"`
		Actions  *[]string `json:"actions"`
	}
	if err := json.Unmarshal(air.Failure, &failure); err != nil || air.Version != 1 ||
		failure.ID == "" || failure.Revision <= 0 || failure.Severity != "error" || failure.Actions == nil {
		return refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
	noOutput := stopReason == "end_turn" && !output
	if tokens := response.Usage.OutputTokens; tokens != nil && *tokens != 0 {
		noOutput = false
	}
	if failure.Category == "service" {
		if agent == pa.ClaudeCode && slices.Equal(*failure.Actions, []string{"retry"}) {
			if response.Usage.OutputTokens == nil {
				noOutput = false
			}
			service := &app.ProviderFailure{Reason: app.ProviderOverloaded, Cause: refusal(pa.Unsupported, "prompt_service")}
			return &app.PromptServiceFailure{Failure: service, NoOutput: noOutput}
		}
		return refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
	if failure.Category != "limit" {
		return refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
	limit := &app.ProviderFailure{Reason: app.ProviderUsageExhausted, Cause: refusal(pa.Unsupported, "prompt_limit")}
	if agent == pa.Codex {
		limit.ResetAt = codexResetTime(time.Now(), failure.Title)
	}
	switch {
	case len(*failure.Actions) == 0:
		if agent == pa.ClaudeCode && response.Usage.OutputTokens != nil {
			return &app.TerminalQuotaFailure{Failure: limit, NoOutput: noOutput}
		}
		return &app.PromptLimitFailure{Failure: limit, NoOutput: noOutput}
	case slices.Equal(*failure.Actions, []string{"retry"}):
		limit.Reason = app.ProviderRateLimited
		return &app.PromptLimitFailure{Failure: limit, NoOutput: noOutput}
	default:
		return refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
}

func validErrorKind(kind string) bool {
	if kind == "" || len(kind) > capacity.MaximumBotErrorKindBytes {
		return false
	}
	for _, b := range []byte(kind) {
		if b != '_' && (b < 'a' || b > 'z') {
			return false
		}
	}
	return true
}

func codexErrorKind(info json.RawMessage) string {
	var name string
	if json.Unmarshal(info, &name) != nil {
		var object map[string]json.RawMessage
		if json.Unmarshal(info, &object) != nil || len(object) == 0 {
			return ""
		}
		// serde_json's default map is ordered by key.
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		name = keys[0]
	}
	if len(name) > capacity.MaximumBotErrorKindBytes {
		return ""
	}
	var kind strings.Builder
	for _, b := range []byte(name) {
		if b >= 'A' && b <= 'Z' {
			kind.WriteByte('_')
			b += 'a' - 'A'
		}
		kind.WriteByte(b)
	}
	return kind.String()
}

func providerReason(code int, kind, message string) app.ProviderFailureReason {
	if code == -32000 { // ACP AUTH_REQUIRED.
		return app.ProviderSignedOut
	}
	switch kind {
	case "usage_limit_exceeded":
		return app.ProviderUsageExhausted
	case "rate_limit", "billing_error", "account_on_hold":
		// Claude's SDK reports plan limits under billing/rate categories.
		for _, text := range []string{"You've hit your", "You've reached your", "You're out of usage credits", "Your org is out of usage", "Your seat type doesn't include usage credits", "Your seat type doesn't include usage", "Your usage allocation has been disabled by your admin", "Your group's usage limit is set to $0", "requires usage credits", "You're out of extra usage", "Your seat type doesn't include extra usage", "usage limit"} {
			if strings.Contains(message, text) {
				return app.ProviderUsageExhausted
			}
		}
		if kind == "rate_limit" {
			return app.ProviderRateLimited
		}
		return app.ProviderOutOfCredits
	case "rate_limit_exceeded":
		return app.ProviderRateLimited
	case "overloaded", "server_error", "server_overloaded", "internal_server_error", "response_too_many_failed_attempts":
		return app.ProviderOverloaded
	case "authentication_failed", "oauth_org_not_allowed", "unauthorized", "auth":
		return app.ProviderSignedOut
	case "model_not_found":
		return app.ProviderModelMissing
	}
	// Deliberately stricter than upstream's uncategorized message fallback:
	// arbitrary/invalid categories cannot become quota errors by quoting text.
	return ""
}
