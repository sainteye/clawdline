package schedulewebhook

import (
	"encoding/json"
	"errors"
)

// ErrBindingConflict is a hook or a schedule that is already bound elsewhere.
var ErrBindingConflict = errors.New("binding_conflict")

// ErrCloudUpgradeRequired is a Cloud that predates `binding_purpose` refusing
// to register an investigation hook rather than accepting it as an ordinary
// trigger.
var ErrCloudUpgradeRequired = errors.New("the control plane does not yet accept an investigation binding purpose")

// CloudAPIError is the typed refusal returned by the Cloud control plane.
type CloudAPIError interface {
	error
	HTTPStatus() int
	ErrorCode() string
	ErrorMessage() string
}

// BindRecord is what one bind request id has already been answered with.
type BindRecord struct {
	Fresh, Pending, Conflict bool
	Status                   int
	Code                     string
	Body                     []byte
}

// DeliveryRecord is the daemon's crash journal for one Cloud delivery.
// PendingReceipt is already-encoded JSON so a retry resends exactly the same
// version and bytes after a restart.
type DeliveryRecord struct {
	Investigation            *InvestigationRef    `json:"investigation,omitempty"`
	InvestigationBundle      json.RawMessage      `json:"investigation_bundle,omitempty"`
	InvestigationReport      *InvestigationReport `json:"investigation_report,omitempty"`
	Version                  int                  `json:"clawdline_schedule_webhook_delivery"`
	DeliveryID               string               `json:"delivery_id"`
	DeliveryDigest           string               `json:"delivery_digest"`
	HookID                   string               `json:"hook_id"`
	HookGeneration           int                  `json:"hook_generation"`
	ScheduleID               string               `json:"schedule_id,omitempty"`
	PreflightOutcome         string               `json:"preflight_outcome,omitempty"`
	State                    string               `json:"state"`
	TaskID                   string               `json:"task_id,omitempty"`
	LastReceiptVersion       int                  `json:"last_receipt_version"`
	CloudAcknowledgedThrough int                  `json:"cloud_acknowledged_through"`
	LeaseToken               string               `json:"lease_token"`
	LeaseRevision            int                  `json:"lease_revision"`
	PendingReceipt           json.RawMessage      `json:"pending_receipt,omitempty"`
	RetryAt                  int64                `json:"retry_at,omitempty"`
	CreatedAt                int64                `json:"created_at"`
	UpdatedAt                int64                `json:"updated_at"`
	TerminalAt               int64                `json:"terminal_at,omitempty"`
}
