package brokerstate

import (
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type OpenedSession = model.OpenedSession

var UuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// --- handoffs -----------------------------------------------------------------
// Handoff states, the Swift app's (Orchestrator.swift:1127-1131).
const (
	HandoffOpening     = "opening"
	HandoffDelivered   = "delivered"
	HandoffSpawnFailed = "spawn_failed"
)

// Handoff is one handoff as this broker keeps it.
type Handoff struct {
	ID          string `json:"handoff_id"`
	State       string `json:"state"`
	ProjectDir  string `json:"project_dir"`
	Dir         string `json:"dir"`
	Title       string `json:"title,omitempty"`
	FromSession string `json:"from_session"`
	// BoardItems is the open work owned by the sender in this Project when the
	// handoff was opened. Later assignments are not part of this handoff.
	BoardItems    []string              `json:"board_items,omitempty"`
	SessionBoards *HandoffSessionBoards `json:"session_boards,omitempty"`
	// BoardTransferredAt is set with the ownership writes, once the receiver
	// has a conversation id and has begun reading the handoff.
	BoardTransferredAt int64          `json:"board_transferred_at,omitempty"`
	FromTerm           string         `json:"from_terminal,omitempty"`
	Plain              bool           `json:"coordinator_plain_handoff"`
	Assistant          string         `json:"assistant"`
	Model              string         `json:"model,omitempty"`
	CreatedAt          int64          `json:"created"`
	Opened             *OpenedSession `json:"opened,omitempty"`
	// TypeAttemptedAt is recorded before the line is typed, and is the reason
	// it is never typed twice. DeliveredAt is when it was typed into a
	// composer: typed, not read — the receipt that it was read is the
	// receiver's first turn, which the session list shows.
	TypeAttemptedAt int64  `json:"type_attempted_at,omitempty"`
	DeliveredAt     int64  `json:"delivered_at,omitempty"`
	Failure         string `json:"failure,omitempty"`
	// Receipt is what the sender was told, once.
	Receipt string `json:"receipt,omitempty"`
	// Milestone is a handoff whose package passed CheckMilestoneSummary.
	Milestone bool `json:"milestone,omitempty"`
	// Carried is the sender's child tasks obligations.md named: running,
	// unacknowledged or owed a landing. They stay the sender's.
	Carried []string `json:"carried_tasks,omitempty"`
	// Receiver is the receiving Session's conversation, once it has one.
	Receiver string `json:"receiver_session,omitempty"`
	// PackageRemovedAt is when the package directory was removed, 24 hours
	// after the handoff ended (handoff_retention.go). Its files are gone.
	PackageRemovedAt int64 `json:"package_removed_at,omitempty"`
}

// Handoff limits, the Swift app's (OrchestratorHandoffSender.swift:42-98).
const (
	HandoffTitleLimit = 200
	HandoffFromLimit  = 200
	// handoffListLimit is the most rows one read of the list answers.
	HandoffListLimit = 200
)

func DecodeHandoff(o ledger.Opened) (Handoff, error) {
	var h Handoff
	if err := json.Unmarshal(o.Record, &h); err != nil {
		return Handoff{}, RefuseWith(http.StatusConflict, "handoff_unreadable",
			"A handoff with this id is stored and cannot be read; nothing was changed.",
			map[string]any{"handoff_id": o.ID, "cause": err.Error()})
	}
	return h, nil
}

const (
	AssignmentAccepted       = model.AssignmentAccepted
	AssignmentTerminalOpened = model.AssignmentTerminalOpened
	AssignmentBriefed        = model.AssignmentBriefed
	AssignmentFailed         = model.AssignmentFailed
	AssignmentAwaitingDialog = model.AssignmentAwaitingDialog
)

type Assignment = model.Assignment

// RootAssignmentRequest is the closed body.
type RootAssignmentRequest struct {
	RequestID       string     `json:"request_id"`
	Assistant       string     `json:"assistant"`
	Model           string     `json:"model"`
	ReasoningEffort string     `json:"reasoning_effort,omitempty"`
	ProjectDir      string     `json:"project_dir"`
	Label           string     `json:"label"`
	Assignment      Assignment `json:"assignment"`
	// Persona is the built-in persona the Feature Root is launched as, empty
	// for none. Omitted from the JSON when empty, so the digest of a request
	// without one is the digest it had before the field existed.
	Persona string `json:"persona,omitempty"`
	// Handoff, when set, is a takeover of an in-flight Board item: the broker
	// writes a handoff pack beside ASSIGNMENT.md and the brief points to it.
	// It is in-process only, so neither the wire contract nor the digest of a
	// request changes.
	Handoff *HandoffInput `json:"-"`
	// BotOwner names the Bot that opened this Root through dispatch_work
	// mode "root" (DispatchAssistantRoot). It is ownership provenance, not
	// parentage: the Root is still nobody's child. Omitted when empty, so
	// the digest of every other request is unchanged.
	BotOwner *RootBotOwner `json:"bot_owner,omitempty"`

	AssistantActor     *pa.AssistantExecutionActor `json:"-"`
	ReturnOnAcceptance bool                        `json:"-"`
}

type RootAssignment = model.RootAssignment

type RootAssignmentClosure = model.RootAssignmentClosure

type RootCleanupEligibility = model.RootCleanupEligibility

// The assignment's limits, the Swift app's (Orchestrator.swift:3398-3466).
const (
	AssignmentFieldLimit = 8192
	AssignmentTotalLimit = 32768
	AssignmentLabelLimit = 200
	AssignmentListLimit  = 200
)

// EffectAssistantRootDelivered tells the Bot that opened a Root that the Root
// reported delivery with `clawdline session report`.
const EffectAssistantRootDelivered = botsvc.EffectAssistantRootDelivered

// EffectAssistantRootClosed tells the Bot that opened a Root that the Root
// closed without reporting delivery so its WorkLink stops counting as running.
const EffectAssistantRootClosed = "bot.root.closed"

// EffectAssistantRootReconciled refreshes WorkLink projections (including any
// non-owner mirrored links) when an already-delivered Bot-opened Root closes,
// without sending a closure notice or waking another review turn.
const EffectAssistantRootReconciled = "bot.root.reconciled"
