package projectassistant

import (
	"context"
	"encoding/json"
)

// ComputerTools is optional and entirely bound by the current Host turn. The
// Host derives the actor, Bot, turn fence and policy; no argument names them.
type ComputerTools interface {
	ComputerStatus(context.Context) (ComputerStatus, error)
	ComputerCall(context.Context, ComputerCall) (ComputerResult, error)
	ComputerRequestTakeover(context.Context, ComputerTakeoverRequest) (ComputerTakeoverResult, error)
}

// ComputerCall is one tool of the closed computer catalog with its JSON
// arguments, unchanged.
type ComputerCall struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args,omitempty"`
}

// ComputerResult is the driver's answer under the lock epoch it ran in.
type ComputerResult struct {
	Result    json.RawMessage `json:"result,omitempty"`
	Image     []byte          `json:"-"`
	Width     int             `json:"width,omitempty"`
	Height    int             `json:"height,omitempty"`
	LockEpoch uint64          `json:"lock_epoch"`
}

// ComputerStatus is what this Bot may know about computer control.
type ComputerStatus struct {
	Enabled           bool     `json:"enabled"`
	BotEnabled        bool     `json:"bot_enabled"`
	Driver            string   `json:"driver"`
	Stopped           bool     `json:"stopped"`
	PersonControlling bool     `json:"person_controlling"`
	Holder            string   `json:"holder,omitempty"`
	HolderIsSelf      bool     `json:"holder_is_self"`
	AppPolicy         string   `json:"app_policy"`
	AllowedApps       []string `json:"allowed_apps"`
	AllApps           bool     `json:"all_apps"`
}

// ComputerTakeoverRequest asks the person to take over. Reason is shown to
// them and must hold no secret.
type ComputerTakeoverRequest struct {
	Reason string `json:"reason"`
	App    string `json:"app,omitempty"`
}

// ComputerTakeoverResult says whether a lock was released and the person told.
type ComputerTakeoverResult struct {
	Released bool `json:"released"`
	Notified bool `json:"notified"`
}

// ComputerFailure keeps the bridge's typed refusal across the MCP boundary.
type ComputerFailure struct {
	Code              string `json:"code"`
	Message           string `json:"message,omitempty"`
	HolderName        string `json:"holder_name,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

func (f *ComputerFailure) Error() string { return f.Code }
