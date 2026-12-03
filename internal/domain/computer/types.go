package computer

import (
	"errors"
	"time"
)

func asRefusal(err error, out **RefusalError) bool { return errors.As(err, out) }

// ActorKind is who drives the computer on the agent side.
type ActorKind string

const (
	ActorSession ActorKind = "session"
	ActorBot     ActorKind = "bot"
)

// Actor is one agent caller. TurnFence and Incarnation let liveness tell a
// finished turn or a restarted Bot from the one that took the lock.
type Actor struct {
	Kind        ActorKind `json:"kind"`
	ID          string    `json:"id"`
	DisplayName string    `json:"display_name,omitempty"`
	TurnFence   uint64    `json:"turn_fence,omitempty"`
	Incarnation string    `json:"incarnation,omitempty"`
}

// Valid reports whether the actor names a known kind and an id.
func (a Actor) Valid() bool {
	return (a.Kind == ActorSession || a.Kind == ActorBot) && a.ID != ""
}

// Same reports whether two actors are the same caller in the same turn.
func (a Actor) Same(b Actor) bool {
	return a.Kind == b.Kind && a.ID == b.ID && a.TurnFence == b.TurnFence && a.Incarnation == b.Incarnation
}

// Name is what a refusal shows as the holder.
func (a Actor) Name() string {
	if a.DisplayName != "" {
		return a.DisplayName
	}
	return string(a.Kind) + " " + a.ID
}

// HumanControl is a person who took the computer over from one panel.
type HumanControl struct {
	DeviceID         string    `json:"device_id"`
	PanelID          string    `json:"panel_id"`
	ControlEpoch     uint64    `json:"control_epoch"`
	ControllingSince time.Time `json:"controlling_since"`
	LeaseExpiresAt   time.Time `json:"lease_expires_at"`
}

// AppPolicyMode is how the global app policy reads AllowedApps.
type AppPolicyMode string

const (
	AppPolicyAllowlist AppPolicyMode = "allowlist"
	AppPolicyAllApps   AppPolicyMode = "all_apps"
)

// DriverKind selects which underlying local automation engine handles calls.
type DriverKind string

const (
	DriverAgentDesktop DriverKind = "agent_desktop"
	DriverCua          DriverKind = "cua_driver"
)

// Effective resolves an omitted driver setting to the default engine.
func (d DriverKind) Effective() DriverKind {
	if d == "" {
		return DriverAgentDesktop
	}
	return d
}

// Valid reports whether d is empty (default) or a known driver engine.
func (d DriverKind) Valid() bool {
	return d == "" || d == DriverAgentDesktop || d == DriverCua
}

// Settings is what the person granted. The zero value is off: disabled, an
// allowlist with nothing on it, no foreground delivery.
type Settings struct {
	Enabled         bool          `json:"enabled"`
	Stopped         bool          `json:"stopped"`
	Driver          DriverKind    `json:"driver,omitempty"`
	AppPolicyMode   AppPolicyMode `json:"app_policy_mode"`
	AllowedApps     []string      `json:"allowed_apps"`
	AllowForeground bool          `json:"allow_foreground"`
	GrantExpiresAt  *time.Time    `json:"grant_expires_at,omitempty"`
	UpdatedAt       time.Time     `json:"updated_at"`
}

// DefaultSettings is the off state a fresh install starts in.
func DefaultSettings() Settings {
	return Settings{Driver: DriverAgentDesktop, AppPolicyMode: AppPolicyAllowlist, AllowedApps: []string{}}
}

// BotPolicy is one Bot's own grant. A non-empty AllowedApps intersects the
// global allowlist, or in all_apps mode restricts the Bot to its own list.
type BotPolicy struct {
	Enabled     bool     `json:"enabled"`
	AllowedApps []string `json:"allowed_apps"`
}

// ApprovalDecision is the person's answer to a pending approval request.
type ApprovalDecision string

const (
	// ApproveOnce approves the current lock holder until its lock ends.
	ApproveOnce ApprovalDecision = "once"
	// ApproveFifteenMinutes approves the holder and every agent for fifteen minutes.
	ApproveFifteenMinutes ApprovalDecision = "15m"
	// ApprovalDeny refuses the waiting call and releases the lock.
	ApprovalDeny ApprovalDecision = "deny"
)

// ApprovalRequest is an agent action waiting for the person's approval.
type ApprovalRequest struct {
	ID        string    `json:"id"`
	ActorKind ActorKind `json:"actor_kind"`
	ActorID   string    `json:"actor_id"`
	ActorName string    `json:"actor_name"`
	Tool      string    `json:"tool"`
	App       string    `json:"app,omitempty"`
	WindowID  string    `json:"window_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// LastViewMeta describes the latest picture an agent call captured, without
// the picture itself.
type LastViewMeta struct {
	Seq        uint64    `json:"seq"`
	CapturedAt time.Time `json:"captured_at"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	Op         string    `json:"op"`
	App        string    `json:"app,omitempty"`
	ActorName  string    `json:"actor_name"`
}
