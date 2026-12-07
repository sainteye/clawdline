package model

import (
	"strings"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AssistantOwner contains only public provenance. It grants no execution or
// Board authority. The credential is deliberately absent from Record and Brief.
type AssistantOwner struct {
	Fence                pa.Fence                   `json:"fence"`
	BotName              string                     `json:"bot_name,omitempty"`
	BotAppearance        pa.Appearance              `json:"bot_appearance,omitzero"`
	TurnID               string                     `json:"turn_id"`
	Command              pa.Command                 `json:"command"`
	RequestHash          string                     `json:"request_hash"`
	TargetProject        pa.ProjectScope            `json:"target_project,omitzero"`
	Persona              string                     `json:"persona,omitempty"`
	ContinueOnCompletion bool                       `json:"continue_on_completion,omitempty"`
	AutoClose            *bool                      `json:"auto_close,omitempty"`
	PeerDispatch         pa.PeerDispatchAttribution `json:"peer_dispatch,omitzero"`
	PeerOrigin           bool                       `json:"peer_origin,omitempty"`
}

func (o *AssistantOwner) IsPeerOrigin() bool {
	if o == nil {
		return false
	}
	return o.PeerOrigin || o.PeerDispatch != (pa.PeerDispatchAttribution{}) ||
		strings.HasPrefix(o.TurnID, "peer-dispatch-") ||
		(o.Command.Key.BotID != "" && o.Command.Key != o.Fence.Key)
}

// AssistantReview is admitted once, with a new Bot child. The current round
// awaits the dispatcher when that same round already has a collected result.
type AssistantReview struct {
	Round           int       `json:"round"`
	ReportedAt      time.Time `json:"reported_at,omitzero"`
	RoundStartedAt  time.Time `json:"round_started_at,omitzero"`
	EndReason       string    `json:"end_reason,omitempty"`
	Pending         string    `json:"pending,omitempty"`
	DeliveryUnknown bool      `json:"delivery_unknown,omitempty"`
}

type WorkerReminderConditions uint8

const (
	WorkerUnreportedIdle WorkerReminderConditions = 1 << iota
	WorkerUnreportedStuck
	WorkerUnreportedDeliveryUnknown
	WorkerUnreportedEarlyIdle
)

type WorkerReminders struct {
	Round      int                      `json:"round"`
	Conditions WorkerReminderConditions `json:"conditions"`
}
