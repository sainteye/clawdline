package projectassistant

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MaxFailureDetailBytes caps the redacted provider error message retained on a
// turn failure for display in the Bot chat.
const MaxFailureDetailBytes = 512

// ErrorCode is stable across ports, HTTP, Cloud and scripted fixtures. Message
// copy belongs to the transport's localized catalog, not error string parsing.
type ErrorCode string

const (
	Invalid             ErrorCode = "pa_invalid"
	Disabled            ErrorCode = "pa_disabled"
	ReadOnly            ErrorCode = "pa_read_only"
	NotFound            ErrorCode = "pa_not_found"
	Offline             ErrorCode = "pa_offline"
	Unsupported         ErrorCode = "pa_unsupported"
	Unpaired            ErrorCode = "pa_unpaired"
	Revoked             ErrorCode = "pa_revoked"
	StaleGeneration     ErrorCode = "pa_stale_generation"
	StaleVersion        ErrorCode = "pa_stale_version"
	IdempotencyConflict ErrorCode = "pa_idempotency_conflict"
	CapacityFull        ErrorCode = "pa_capacity_full"
	OutcomeUnknown      ErrorCode = "pa_outcome_unknown"
	Expired             ErrorCode = "pa_expired"
	ScopeDenied         ErrorCode = "pa_scope_denied"
	ContextStale        ErrorCode = "pa_context_stale"
	WorkStillExecuting  ErrorCode = "pa_work_still_executing"
	CursorExpired       ErrorCode = "pa_cursor_expired"
	// Declined means the person answered a permission card with a refusal.
	// It is distinct from ScopeDenied, which no answer could have changed.
	Declined                         ErrorCode = "pa_declined"
	CLINotInstalled                  ErrorCode = "cli_not_installed"
	AdapterNotFound                  ErrorCode = "adapter_not_found"
	AdapterInventoryUnknown          ErrorCode = "adapter_inventory_unknown"
	ProviderVersionUnsupported       ErrorCode = "provider_version_unsupported"
	AuthRequired                     ErrorCode = "auth_required"
	AuthProbeUnknown                 ErrorCode = "auth_probe_unknown"
	AuthRejected                     ErrorCode = "auth_rejected"
	AuthUnavailableInIsolatedRuntime ErrorCode = "auth_unavailable_in_isolated_runtime"
	SandboxUnavailable               ErrorCode = "sandbox_unavailable"
	ReadOnlyUnverified               ErrorCode = "read_only_unverified"
	ScopeExpansionDenied             ErrorCode = "scope_expansion_denied"
	MemoryIsolationUnverified        ErrorCode = "memory_isolation_unverified"
	ResumeForbiddenAfterForget       ErrorCode = "resume_forbidden_after_forget"
	ResumeUnsupported                ErrorCode = "resume_unsupported"
	ExecutionEffectUnknown           ErrorCode = "execution_effect_unknown"
	EngineQuotaExhausted             ErrorCode = "engine_quota_exhausted"
	EngineRateLimited                ErrorCode = "engine_rate_limited"
)

type Failure struct {
	Code              ErrorCode `json:"code"`
	Field             string    `json:"field"`
	RetryAfterSeconds int64     `json:"retry_after_seconds"`
	// TaskID names a broker task already accepted when the rest of the
	// outcome is unknown, so the caller can follow it with work_status.
	TaskID string `json:"task_id,omitempty"`
	// Allowed lists, comma-separated, the values this machine accepts when
	// Field names an argument with a closed set, such as a dispatch agent or
	// effort. A string keeps Failure comparable.
	Allowed string `json:"allowed,omitempty"`
	// Detail carries a bounded, redacted provider-facing error summary (such
	// as a model refusal or API error message) for display in chat. It stays
	// out of Error() so internal logs keep fixed diagnostic labels.
	Detail string `json:"detail,omitempty"`
}

var (
	failureURLUserInfo      = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@:]+(?::[^\s/@]*)?@)`)
	failureAuthHeader       = regexp.MustCompile(`(?i)\b(authorization)\s*[:=]\s*(?:(?:bearer|basic|token)\s+)?(?:"[^"]*"|'[^']*'|[^\s"',;&}]+)`)
	failureBearerToken      = regexp.MustCompile(`(?i)\b(bearer|basic)\s+(?:"[^"]*"|'[^']*'|[^\s"',;&}]+)`)
	failureSecretAssignment = regexp.MustCompile(`(?i)(["']?[a-z0-9_.-]*(?:api[_-]?key|token|secret|password|passwd|credential)[a-z0-9_.-]*["']?\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s"',;&}]+)`)
	failureSecretPrefix     = regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{12,}|AIza[0-9A-Za-z_-]{20,}|gh[pousr]_[A-Za-z0-9]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})\b`)
	failureHomePath         = regexp.MustCompile(`(?:/Users/|/home/|C:\\Users\\)[^/\s\\]+`)
)

// SanitizeFailureDetail trims, redacts obvious credentials and local user
// directories, and bounds provider-facing error text to MaxFailureDetailBytes.
func SanitizeFailureDetail(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	cleaned = failureURLUserInfo.ReplaceAllString(cleaned, "$1[redacted]@")
	cleaned = failureAuthHeader.ReplaceAllString(cleaned, "$1=[redacted]")
	cleaned = failureBearerToken.ReplaceAllString(cleaned, "$1 [redacted]")
	cleaned = failureSecretAssignment.ReplaceAllString(cleaned, "$1[redacted]")
	cleaned = failureSecretPrefix.ReplaceAllString(cleaned, "[redacted]")
	cleaned = failureHomePath.ReplaceAllString(cleaned, "~")
	lines := strings.Split(cleaned, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			kept = append(kept, line)
		}
	}
	cleaned = strings.Join(kept, "\n")
	if len(cleaned) <= MaxFailureDetailBytes {
		return cleaned
	}
	const ellipsis = "…"
	budget := MaxFailureDetailBytes - len(ellipsis)
	end := 0
	for i := range cleaned {
		if i > budget {
			break
		}
		end = i
	}
	if end == 0 {
		for len(cleaned) > budget {
			_, size := utf8.DecodeLastRuneInString(cleaned)
			cleaned = cleaned[:len(cleaned)-size]
		}
		return strings.TrimSpace(cleaned) + ellipsis
	}
	return strings.TrimSpace(cleaned[:end]) + ellipsis
}

func (f *Failure) Error() string              { return string(f.Code) + ": " + f.Field }
func fail(code ErrorCode, field string) error { return &Failure{Code: code, Field: field} }

func Code(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var f *Failure
	if errors.As(err, &f) {
		return f.Code
	}
	return OutcomeUnknown
}

// NotSent keeps a typed refusal and turns any other error raised before a
// command committed anything into a retryable Offline refusal naming field.
// Only a caller that knows nothing was written may use it: after a commit
// or an external write, an untyped error stays OutcomeUnknown.
func NotSent(err error, field string) error {
	if err == nil {
		return nil
	}
	var f *Failure
	if errors.As(err, &f) {
		return err
	}
	return &Failure{Code: Offline, Field: field, RetryAfterSeconds: 1}
}
