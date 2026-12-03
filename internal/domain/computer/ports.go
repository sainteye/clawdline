package computer

import (
	"context"
	"encoding/json"
)

// CallRequest is one dispatch to the driver. Session is injected by the
// bridge; a caller never supplies it.
type CallRequest struct {
	Tool    string                     `json:"tool"`
	Args    map[string]json.RawMessage `json:"args"`
	Session string                     `json:"session"`
	// PID is the process the bridge bound the target to (from the window or
	// snapshot an element_token or window_id names); 0 when nothing was bound.
	// The driver adapter forwards it to tools that address a process.
	PID int `json:"pid,omitempty"`
	// WindowID is the window the bridge bound the target to (from window_id,
	// capture_id, or element_token's snapshot); empty when unbound.
	WindowID string `json:"window_id,omitempty"`
	// LockEpoch is the bridge lock epoch (for agent calls) or control epoch
	// (for person takeover calls) under which this request was admitted.
	LockEpoch uint64 `json:"lock_epoch,omitempty"`
	// Person is true when the call originated from the person's live takeover
	// panel rather than an autonomous agent.
	Person bool `json:"person,omitempty"`
}

// CallResponse is the driver's answer. Result is the tool's JSON; Image is an
// optional captured picture.
type CallResponse struct {
	Result json.RawMessage `json:"result,omitempty"`
	Image  []byte          `json:"image,omitempty"`
	Width  int             `json:"width,omitempty"`
	Height int             `json:"height,omitempty"`
}

// DriverState is what the driver process is doing.
type DriverState string

const (
	DriverRunning DriverState = "running"
	DriverStopped DriverState = "stopped"
	DriverMissing DriverState = "missing"
)

// DriverStatus is the driver's own report. Generation changes on every start.
type DriverStatus struct {
	Kind       DriverKind  `json:"kind,omitempty"`
	State      DriverState `json:"state"`
	Generation uint64      `json:"generation"`
	Detail     string      `json:"detail,omitempty"`
}

// Driver is the narrow port to the platform driver. A Call that returns a
// *RefusalError was known not to deliver; any other error leaves delivery
// unknown.
type Driver interface {
	ListTools(ctx context.Context) ([]string, error)
	Call(ctx context.Context, req CallRequest) (CallResponse, error)
	Close() error
	QuarantineKill(ctx context.Context) error
	Status(ctx context.Context) DriverStatus
}

// LivenessChecker says whether the actor's turn, Session or Bot still runs.
type LivenessChecker interface {
	IsLive(actor Actor) bool
}

// SecretTargetCheck is what a verifier must confirm before a secret is typed:
// the bound field is a secure field of the expected app and still focused.
type SecretTargetCheck struct {
	Actor          Actor  `json:"actor"`
	AppCanonicalID string `json:"app_canonical_id"`
	WindowID       string `json:"window_id"`
	SnapshotID     string `json:"snapshot_id"`
	ElementToken   string `json:"element_token"`
	PID            int    `json:"pid"`
}

// SecretFieldVerifier confirms a secret input target.
type SecretFieldVerifier interface {
	VerifySecretTarget(ctx context.Context, check SecretTargetCheck) error
}

// FailClosedSecretVerifier is the default: no platform proof, no secret.
type FailClosedSecretVerifier struct{}

// VerifySecretTarget always refuses computer_target_unverified.
func (FailClosedSecretVerifier) VerifySecretTarget(context.Context, SecretTargetCheck) error {
	return Refuse(CodeTargetUnverified, "this platform cannot verify a secure input field")
}

// Wire shapes the driver returns for the listing and capture tools; the
// bridge reads them to bind and filter targets.
type AppInfo struct {
	AppID     string `json:"app_id"`
	Name      string `json:"name"`
	PID       int    `json:"pid"`
	StartTime int64  `json:"start_time"`
}

type WindowInfo struct {
	WindowID  string `json:"window_id"`
	AppID     string `json:"app_id"`
	PID       int    `json:"pid"`
	StartTime int64  `json:"start_time"`
	Title     string `json:"title,omitempty"`
}

type AppList struct {
	Apps []AppInfo `json:"apps"`
}

type WindowList struct {
	Windows []WindowInfo `json:"windows"`
}

type WindowState struct {
	SnapshotID string          `json:"snapshot_id"`
	CaptureID  string          `json:"capture_id"`
	WindowID   string          `json:"window_id"`
	PID        int             `json:"pid,omitempty"`
	Elements   json.RawMessage `json:"elements,omitempty"`
}
