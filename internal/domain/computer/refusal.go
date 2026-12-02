// Package computer is the shared contract of Clawdline's computer control:
// the refusal codes every caller branches on, who may act, the settings a
// person grants, the closed tool catalog and the narrow driver ports. It reads
// no file, clock or environment.
package computer

import "fmt"

// RefusalCode is the stable code a caller branches on. Codes are wire values.
type RefusalCode string

const (
	CodeDisabled              RefusalCode = "computer_disabled"
	CodeStopped               RefusalCode = "computer_stopped"
	CodePersonControlling     RefusalCode = "computer_person_controlling"
	CodeBusy                  RefusalCode = "computer_busy"
	CodeQueueFull             RefusalCode = "computer_queue_full"
	CodeToolNotAllowed        RefusalCode = "computer_tool_not_allowed"
	CodeAppNotAllowed         RefusalCode = "computer_app_not_allowed"
	CodeForegroundNotAllowed  RefusalCode = "computer_foreground_not_allowed"
	CodeGrantExpired          RefusalCode = "computer_grant_expired"
	CodeTargetStale           RefusalCode = "computer_target_stale"
	CodeTargetUnverified      RefusalCode = "computer_target_unverified"
	CodeDriverMissing         RefusalCode = "computer_driver_missing"
	CodeDriverIntegrityFailed RefusalCode = "computer_driver_integrity_failed"
	CodeDriverQuarantined     RefusalCode = "computer_driver_quarantined"
	CodeDriverUnavailable     RefusalCode = "computer_driver_unavailable"
	CodePlatformUnsupported   RefusalCode = "computer_platform_unsupported"
	CodeTimeout               RefusalCode = "computer_timeout"
	CodeBadRequest            RefusalCode = "computer_bad_request"
	CodeResultTooLarge        RefusalCode = "computer_result_too_large"
	CodeAuditUnavailable      RefusalCode = "computer_audit_unavailable"
	CodeStateWriteFailed      RefusalCode = "computer_state_write_failed"
	CodeLocalActionRequired   RefusalCode = "computer_local_action_required"
	CodeEpochMismatch         RefusalCode = "computer_epoch_mismatch"
	CodeApprovalDenied        RefusalCode = "computer_approval_denied"
	CodeApprovalTimeout       RefusalCode = "computer_approval_timeout"
	CodeScreenLocked          RefusalCode = "computer_screen_locked"
)

// AllRefusalCodes is every code, in declaration order.
var AllRefusalCodes = []RefusalCode{
	CodeDisabled, CodeStopped, CodePersonControlling, CodeBusy, CodeQueueFull,
	CodeToolNotAllowed, CodeAppNotAllowed, CodeForegroundNotAllowed, CodeGrantExpired,
	CodeTargetStale, CodeTargetUnverified, CodeDriverMissing, CodeDriverIntegrityFailed,
	CodeDriverQuarantined, CodeDriverUnavailable, CodePlatformUnsupported, CodeTimeout,
	CodeBadRequest, CodeResultTooLarge, CodeAuditUnavailable, CodeStateWriteFailed,
	CodeLocalActionRequired, CodeEpochMismatch, CodeApprovalDenied, CodeApprovalTimeout,
	CodeScreenLocked,
}

// RefusalError is a typed refusal. Message is safe to show; it never carries
// typed text, key values or secrets.
type RefusalError struct {
	Code              RefusalCode `json:"code"`
	Message           string      `json:"message"`
	HolderName        string      `json:"holder_name,omitempty"`
	RetryAfterSeconds int         `json:"retry_after_seconds,omitempty"`
	Detail            string      `json:"detail,omitempty"`
}

func (e *RefusalError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Code, e.Message, e.Detail)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Refuse builds a RefusalError.
func Refuse(code RefusalCode, message string) *RefusalError {
	return &RefusalError{Code: code, Message: message}
}

// CodeOf is the refusal code of err, and "" when err is not a RefusalError.
func CodeOf(err error) RefusalCode {
	var r *RefusalError
	if asRefusal(err, &r) {
		return r.Code
	}
	return ""
}
