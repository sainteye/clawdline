package projectassistant

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// SecretHandoffOfferKind marks a PermissionOffer that requests a one-time
// secret from the person in a Bot chat. The value never enters the offer,
// messages, receipts, audit logs, or model transcript.
const SecretHandoffOfferKind = "secret_handoff"

// SecretHandoffOperation identifies the dedicated person-to-Bot Secret Handoff route.
const SecretHandoffOperation Operation = "secret-handoff"

const (
	SecretHandoffActionSubmit  = "submit"
	SecretHandoffActionDecline = "decline"

	SecretHandoffStatusReceived  = "received"
	SecretHandoffStatusUsed      = "used"
	SecretHandoffStatusDeclined  = "declined"
	SecretHandoffStatusWithdrawn = "withdrawn"

	// SecretHandoffTTL matches internal/app.MaxSecretHandoffSeconds (15 minutes).
	SecretHandoffTTL = 15 * time.Minute
)

// SecretHandoffRequest holds only non-secret display metadata and lifecycle
// state on a PermissionOffer. It never holds the secret value or its length.
type SecretHandoffRequest struct {
	Title           string     `json:"title,omitempty"`
	Label           string     `json:"label"`
	Reason          string     `json:"reason"`
	RequestTurnID   string     `json:"request_turn_id,omitempty"`
	Status          string     `json:"status,omitempty"`
	UsedAt          *time.Time `json:"used_at,omitempty"`
	WithdrawnReason string     `json:"withdrawn_reason,omitempty"`
}

// RequestSecretInput is the request_secret MCP tool's input.
type RequestSecretInput struct {
	Title  string `json:"title,omitempty"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

// SecretHandoffAction is the non-secret metadata of a person's Secret Handoff
// submission or refusal. The secret value travels outside this struct so it is
// never serialized into receipts, digests, or diagnostic logs.
type SecretHandoffAction struct {
	Command Command `json:"command"`
	Fence   Fence   `json:"fence"`
	OfferID string  `json:"offer_id"`
	Action  string  `json:"action"`
}

// SecretHandoffOfferID derives a deterministic RFC 4122 UUID v5 for one Bot
// secret request in a turn, compatible with `clawdline secret run <uuid>`.
func SecretHandoffOfferID(turnID, label, reason string) string {
	sum := sha256.Sum256([]byte("bot-secret-handoff\x00" + strings.TrimSpace(turnID) + "\x00" + strings.TrimSpace(label) + "\x00" + strings.TrimSpace(reason)))
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// BotSecretScope keys one Bot conversation in the shared in-memory Secret
// Handoff store, disjoint from terminal Session conversation UUIDs.
func BotSecretScope(key BotKey, conversationID string) string {
	return "bot:" + key.MachineID + ":" + key.BotID + ":" + conversationID
}

// CheckRequestSecret validates a Bot's Secret Handoff request metadata.
func CheckRequestSecret(q RequestSecretInput) error {
	label := strings.TrimSpace(q.Label)
	if label == "" || !utf8.ValidString(label) || strings.ContainsAny(label, "\x00\x7f") {
		return fail(Invalid, "secret_handoff_label")
	}
	if len(label) > MaxDecisionReplyBytes {
		return fail(CapacityFull, "secret_handoff_label_bytes")
	}
	reason := strings.TrimSpace(q.Reason)
	if reason == "" || !utf8.ValidString(reason) || strings.ContainsAny(reason, "\x00\x7f") {
		return fail(Invalid, "secret_handoff_reason")
	}
	if len(reason) > MaxDecisionQuestionBytes {
		return fail(CapacityFull, "secret_handoff_reason_bytes")
	}
	title := strings.TrimSpace(q.Title)
	if title != "" {
		if !utf8.ValidString(title) || strings.ContainsAny(title, "\x00\x7f") {
			return fail(Invalid, "secret_handoff_title")
		}
		if len(title) > MaxDecisionReplyBytes {
			return fail(CapacityFull, "secret_handoff_title_bytes")
		}
	}
	return nil
}

// CheckSecretHandoffAction validates the non-secret submission/decline envelope.
func CheckSecretHandoffAction(a SecretHandoffAction) error {
	if strings.TrimSpace(a.OfferID) == "" {
		return fail(Invalid, "secret_handoff_offer")
	}
	if a.Action != SecretHandoffActionSubmit && a.Action != SecretHandoffActionDecline {
		return fail(Invalid, "secret_handoff_action")
	}
	return nil
}

// CheckSecretHandoffOffer verifies that a person may submit or decline this offer.
func CheckSecretHandoffOffer(offer PermissionOffer, action SecretHandoffAction, bot Bot, now time.Time) error {
	if offer.Kind != SecretHandoffOfferKind || offer.SecretHandoff == nil || action.OfferID != offer.ID {
		return fail(Invalid, "secret_handoff_offer")
	}
	if action.Fence.Key != offer.Fence.Key || bot.Key != offer.Fence.Key {
		return fail(ScopeDenied, "secret_handoff_key")
	}
	if offer.State != PermissionPending {
		return fail(StaleVersion, "secret_handoff_closed")
	}
	if !offer.ExpiresAt.IsZero() && !now.Before(offer.ExpiresAt) {
		return fail(Expired, "secret_handoff_expired")
	}
	if bot.Hidden {
		return fail(ScopeDenied, "secret_handoff_bot")
	}
	if offer.Fence.ConversationID != bot.ConversationID {
		return fail(StaleVersion, "secret_handoff_conversation")
	}
	return nil
}

// SecretHandoffTitle returns the human-visible card title, falling back to label.
func SecretHandoffTitle(r *SecretHandoffRequest) string {
	if r == nil {
		return ""
	}
	if t := strings.TrimSpace(r.Title); t != "" {
		return t
	}
	return strings.TrimSpace(r.Label)
}

// SecretHandoffPrompt builds the non-secret prompt that wakes the Bot after
// the person submits or declines a Secret Handoff card.
func SecretHandoffPrompt(offer PermissionOffer, action string) string {
	label := ""
	if offer.SecretHandoff != nil {
		label = strings.TrimSpace(offer.SecretHandoff.Label)
	}
	if action == SecretHandoffActionDecline {
		return fmt.Sprintf("The user declined your Secret Handoff request %s (%s). Do not ask for the value in chat; continue without it or explain what is blocked.", offer.ID, label)
	}
	return fmt.Sprintf("The user submitted your one-time Secret Handoff %s (%s). Use it once within 15 minutes via `clawdline secret run %s -- <command> [args...]` (it feeds the value on stdin and suppresses stdout/stderr). Never print, echo, or paste the value into chat or logs.", offer.ID, label, offer.ID)
}
