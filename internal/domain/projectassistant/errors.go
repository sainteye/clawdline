package projectassistant

import "errors"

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
