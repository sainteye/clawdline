package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ExecutionRefusal is a stable machine-side admission answer. Callers must
// branch on Code, never on the human-facing wording of an HTTP response.
type ExecutionRefusal struct{ Code string }

func (e *ExecutionRefusal) Error() string { return e.Code }

// ProtocolOwnedConversation is a row this daemon's own protocol Host lists by
// its exact ID and conversation. That pair names the execution even while the
// private native process is stopped, so a missing PID or kernel start is not
// missing identity for it.
func ProtocolOwnedConversation(item session.Session) bool {
	return item.Backend == session.BackendOwned && item.Binding == session.BindingProtocol &&
		(item.Assistant == session.AssistantAntigravity || item.Assistant == session.AssistantGrok) && item.ConversationID != ""
}

// executionPinned says whether a close can be pinned to the execution that was
// audited: a kernel start for a process row, or the protocol-owned pair.
func executionPinned(item session.Session) bool {
	return !item.ExpectedStart.IsZero() || ProtocolOwnedConversation(item)
}

func ExecutionFingerprintFromIdentity(item session.Session, live ownrecords.Live) string {
	// A durable protocol-owned conversation is the target, even while its
	// private native process is stopped. The Host alone restores its exact ID
	// before a pipe write. Keeping this identity across reconnects also lets a
	// paired device read saved history without starting the provider.
	if ProtocolOwnedConversation(item) {
		return fmt.Sprintf("acp:%s:%s", item.ID, item.ConversationID)
	}
	if item.PID <= 0 || live.ProcessStart.IsZero() || !item.IsAssistant() {
		return ""
	}
	// The kernel's process start keeps an old PID from naming a new process.
	// A conversation id is deliberately excluded: binding can be discovered
	// later without changing the already observed execution.
	return fmt.Sprintf("%s:%d:%d", item.Assistant, item.PID, live.ProcessStart.UnixNano())
}

func executionFingerprint(item session.Session, live ownrecords.Live) string {
	return ExecutionFingerprintFromIdentity(item, live)
}

func currentExecution(item session.Session, inv session.Inventory) bool {
	if item.Observation.Freshness != "" {
		return item.Observation.Freshness == session.FreshnessCurrent
	}
	return sourceCompleteRow(inv, item)
}

// CurrentExecution reports whether the inventory confirms this Session row.
func CurrentExecution(item session.Session, inv session.Inventory) bool {
	return currentExecution(item, inv)
}

// agentCloseAudit is everything the close looked at, as the agent reads it.
type WorkCloseAudit struct {
	TerminalID string                 `json:"terminal_id"`
	State      string                 `json:"state"`
	Version    string                 `json:"version"`
	Reasons    []contract.CloseReason `json:"reasons"`
	// Authority is self for the caller's own Session, agent for any other.
	Authority      string          `json:"authority"`
	RootAssignment string          `json:"-"`
	Target         session.Session `json:"-"`
}

type agentCloseAudit = WorkCloseAudit

// CallbackShellPrefix identifies a broker callback in the Session shell list.
const CallbackShellPrefix = "callback-"

// Bounds shared with the capacity registry and Session lifecycle service.
const (
	maxScheduledCloses                   = 16
	maxScheduledClosesPerTerminal        = 1
	maxScheduledCloseWait                = 15 * time.Minute
	LaunchHoldSecondsLimit               = 20
	MaxLaunchHoldRows                    = 64
	ExecutionMemoLimit                   = store.ExecutionRecordsLimit
	sessionDeliveryRequestBodyBytesLimit = 1 << 20
	SessionLifecycleTranscriptBudget     = transcriptBudget
)

func ScheduledCloseCapacity() int         { return maxScheduledCloses }
func ScheduledCloseWindow() time.Duration { return maxScheduledCloseWait }
func SessionDeliveryBodyBytes() int64     { return sessionDeliveryRequestBodyBytesLimit }
func WorkCloseAmendmentBodyBytes() int64  { return keyBodyLimit }

func WriteLifecycleCloseRefusal(w http.ResponseWriter, code, detail string, reasons []contract.CloseReason) {
	key := fixedRefusalKey(detail)
	markFixedRefusalKey(w, key)
	markRefusalCode(w, code)
	markRefusalRule(w, key)
	WriteJSONStatus(w, http.StatusConflict, closeRefusalWire(code, detail, reasons))
}

func WriteLifecycleRootCloseReceiptRefusal(w http.ResponseWriter) { writeRootCloseReceiptRefusal(w) }

func SessionLifecycleRecordNote(err error) string { return recordNote(err) }

func BoundedSessionLifecycleTranscriptRows(entries []contract.TranscriptEntry, source []transcript.Entry) ([]contract.TranscriptEntry, int) {
	return boundedTranscriptRows(entries, source)
}

// receiptSuperseded compares durable events, not the terminal's current
// activity. A run belongs to this conversation and assistant; a resumed
// conversation may have used another terminal before its current receipt.
func receiptSuperseded(in rowInput, receipt *contract.WorkDisposition) (bool, bool) {
	if in.latestRunErr != nil || in.latestDeliveryErr != nil {
		return false, false
	}
	if in.latestRun.Seq == 0 || receipt == nil || receipt.Scope != "session" {
		return false, true
	}
	var run struct {
		Session   string `json:"session_id"`
		Assistant string `json:"assistant"`
		At        int64  `json:"at"`
	}
	if json.Unmarshal(in.latestRun.Payload, &run) != nil || run.Session != in.live.ConversationID ||
		run.Assistant != in.live.Assistant {
		return false, false
	}
	// The current daemon writes both facts into one event ledger. Its sequence
	// distinguishes the order even when both timestamps share a second. A
	// retired Swift receipt has no sequence; only a strictly later time wins.
	if in.latestDelivery.Seq != 0 {
		var delivered struct {
			Conversation string `json:"conversation"`
			Assistant    string `json:"assistant"`
			At           int64  `json:"at"`
		}
		if json.Unmarshal(in.latestDelivery.Payload, &delivered) != nil {
			return false, false
		}
		if delivered.Conversation == in.live.ConversationID && delivered.Assistant == in.live.Assistant &&
			delivered.At == receipt.ReceiptAt {
			return in.latestRun.Seq > in.latestDelivery.Seq, true
		}
	}
	return run.At > receipt.ReceiptAt, true
}

func completionTaskSecret(r *http.Request) string {
	if secret := taskSecret(r); secret != "" {
		return secret
	}
	var body struct {
		Secret string `json:"secret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body.Secret
}
