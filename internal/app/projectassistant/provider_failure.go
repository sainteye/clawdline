package projectassistant

import (
	"context"
	"errors"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// executionFailureField keeps only diagnostic categories owned by the host.
// Neither a native error narrative nor an arbitrary adapter field is public copy.
// This metadata never proves no effects and never authorizes a prompt replay.
func executionFailureField(cause error) string {
	// Close has its own deadline. It must not be described as a deadline
	// for running the prompt, even when cleanup follows another error.
	var cleanup *ownedCleanupFailure
	if errors.As(cause, &cleanup) {
		if errors.Is(cleanup, context.DeadlineExceeded) {
			return "owned_cleanup_timeout"
		}
		return "owned_cleanup"
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		return "prompt_timeout"
	}
	if errors.Is(cause, context.Canceled) {
		return "prompt_stopped"
	}
	var native *pa.Failure
	if errors.As(cause, &native) {
		switch native.Field {
		case "grok_cli", "grok_login", "grok_auth_mode_unsupported", "grok_account_restricted",
			"gemini_cli", "gemini_login", "gemini_settings",
			"connector_credential",
			compactNotReported, compactNoSession, "native_compaction", RestartField:
			return native.Field
		}
	}
	var provider *ProviderFailure
	if errors.As(cause, &provider) {
		switch provider.Reason {
		case ProviderUsageExhausted, ProviderOutOfCredits, ProviderRateLimited,
			ProviderOverloaded, ProviderSignedOut, ProviderModelMissing:
			return "provider_" + string(provider.Reason)
		}
	}
	var failure *pa.Failure
	if errors.As(cause, &failure) {
		// Capacity fields already identify the registered local boundary.
		if failure.Code == pa.CapacityFull && failure.Field != "" {
			return failure.Field
		}
		// Context checks are local and name the fact that moved; native
		// adapters never produce this code.
		if failure.Code == pa.ContextStale && failure.Field != "" {
			return failure.Field
		}
		if failure.Code == pa.Invalid {
			switch failure.Field {
			case "update", "tool_content", "tool_terminal_id":
				return "native_update"
			}
		}
		switch failure.Field {
		case "acp_eof", "prompt_stopped", "prompt_refusal", "acknowledged", "prompt_result", "prompt_max_tokens", "prompt_max_turn_requests", "owned_cleanup":
			return failure.Field
		}
	}
	return "execution"
}

// executionFailureDetail returns a bounded, redacted provider-facing error
// message for display in the Bot chat, or empty when none was observed.
func executionFailureDetail(cause error) string {
	if cause == nil {
		return ""
	}
	var refusal *PromptRefusalFailure
	if errors.As(cause, &refusal) && refusal.Detail != "" {
		return pa.SanitizeFailureDetail(refusal.Detail)
	}
	var provider *ProviderFailure
	if errors.As(cause, &provider) && provider.Detail != "" {
		return pa.SanitizeFailureDetail(provider.Detail)
	}
	var failure *pa.Failure
	if errors.As(cause, &failure) && failure.Detail != "" {
		return pa.SanitizeFailureDetail(failure.Detail)
	}
	return ""
}

// ProviderFailureReason describes an allowlisted native error category. It is
// diagnostic metadata, never evidence that a prompt had no effects or may replay.
type ProviderFailureReason string

const (
	ProviderUsageExhausted ProviderFailureReason = "usage_limit"
	ProviderOutOfCredits   ProviderFailureReason = "out_of_credits"
	ProviderRateLimited    ProviderFailureReason = "rate_limited"
	ProviderOverloaded     ProviderFailureReason = "overloaded"
	ProviderSignedOut      ProviderFailureReason = "signed_out"
	ProviderModelMissing   ProviderFailureReason = "model_missing"
)

// ProviderFailure preserves the original domain failure through errors.As and
// pa.Code. Only normalized metadata belongs here; native messages and data must
// not escape the adapter into projections, persistence or logs. An empty Reason
// means the RPC error has no recognized classification. Unknown effect and
// cleanup failures retain their existing authority regardless of this metadata.
type ProviderFailure struct {
	Reason  ProviderFailureReason
	RPCCode int
	ResetAt *time.Time
	// Detail is a bounded, redacted provider error message for display to the
	// person in Bot chat. It stays out of Error() so internal logs keep fixed
	// diagnostic labels.
	Detail string
	Cause  error
}

func (f *ProviderFailure) Error() string { return f.Cause.Error() }
func (f *ProviderFailure) Unwrap() error { return f.Cause }

// TerminalQuotaFailure is the native adapter's typed terminal quota rejection
// for the current prompt. The engine must still rule out observed activity
// and close the owned session before another Agent can receive the input.
type TerminalQuotaFailure struct {
	Failure  *ProviderFailure
	NoOutput bool
}

func (f *TerminalQuotaFailure) Error() string { return f.Failure.Error() }
func (f *TerminalQuotaFailure) Unwrap() error { return f.Failure }

// PromptLimitFailure is a terminal provider refusal on the current prompt.
// NoOutput describes adapter observations; the runtime checks host tool
// activity, steering and cleanup before settling the execution.
type PromptLimitFailure struct {
	Failure  *ProviderFailure
	NoOutput bool
}

func (f *PromptLimitFailure) Error() string { return f.Failure.Error() }
func (f *PromptLimitFailure) Unwrap() error { return f.Failure }

// PromptServiceFailure is a terminal retryable service error on the current
// prompt (such as an unreachable provider or server error reported via AIR).
// NoOutput describes adapter observations; the runtime checks host tool
// activity, steering and cleanup before settling the turn as failed instead
// of unknown. It never sets an engine quota limit or authorizes replay.
type PromptServiceFailure struct {
	Failure  *ProviderFailure
	NoOutput bool
}

func (f *PromptServiceFailure) Error() string { return f.Failure.Error() }
func (f *PromptServiceFailure) Unwrap() error { return f.Failure }

// PromptRefusalFailure is a model/safety refusal (stopReason == "refusal").
// NoEffect reports that the adapter observed no tool call or session error
// before the refusal; the runtime still checks host activity, steering and
// cleanup before settling the turn as failed instead of unknown.
type PromptRefusalFailure struct {
	Detail   string
	NoEffect bool
	Cause    error
}

func (f *PromptRefusalFailure) Error() string { return f.Cause.Error() }
func (f *PromptRefusalFailure) Unwrap() error { return f.Cause }

func (f *ProviderFailure) LimitCode() pa.ErrorCode {
	switch f.Reason {
	case ProviderUsageExhausted, ProviderOutOfCredits:
		return pa.EngineQuotaExhausted
	case ProviderRateLimited:
		return pa.EngineRateLimited
	default:
		return ""
	}
}

func promptLimit(cause error) (*ProviderFailure, bool) {
	var terminal *PromptLimitFailure
	if errors.As(cause, &terminal) {
		return terminal.Failure, terminal.NoOutput
	}
	var quota *TerminalQuotaFailure
	if errors.As(cause, &quota) {
		return quota.Failure, quota.NoOutput
	}
	return nil, false
}

func promptService(cause error) (*ProviderFailure, bool) {
	var service *PromptServiceFailure
	if errors.As(cause, &service) {
		return service.Failure, service.NoOutput
	}
	return nil, false
}

func promptRefusal(cause error) (*PromptRefusalFailure, bool) {
	var refusal *PromptRefusalFailure
	if errors.As(cause, &refusal) {
		return refusal, refusal.NoEffect
	}
	return nil, false
}

// PreSendRefusal is a provider's authoritative guarantee that Open refused
// before any prompt or external action. It must return a cleanup handle too.
// Native adapters do not construct this until separately qualified. A typed
// ProviderFailure, including usage_limit, does not implement this guarantee.
type PreSendRefusal struct{ Failure *ProviderFailure }

func (f *PreSendRefusal) Error() string { return f.Failure.Error() }
func (f *PreSendRefusal) Unwrap() error { return f.Failure }

// OpenNotStarted is a trusted host fact: the native session did not start,
// and any process and registrations are closed. It releases the execution
// slot without authorizing fallback or replay.
type OpenNotStarted struct{ Cause error }

func (f *OpenNotStarted) Error() string { return f.Cause.Error() }
func (f *OpenNotStarted) Unwrap() error { return f.Cause }
