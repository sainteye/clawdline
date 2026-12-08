package projectassistant

import (
	"context"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type RuntimeOptions struct {
	DiscoveryCheck  func(context.Context, pa.Turn) error
	LeadQuotaNear   func(pa.Bot, time.Time) bool
	NetworkCheck    func(context.Context, pa.Turn) error
	NativeHistory   NativeMaintenanceHistory
	Repository      Repository
	Handoffs        HandoffRepository
	Memory          Memory
	WorkBridge      WorkBridge
	ProjectResolver ProjectResolver
	Provider        Provider
	Clock           func() time.Time
	ID              func() string
	// Authorize must read current source access, never a cached client claim.
	Authorize func(context.Context, pa.BotKey) (pa.FeatureState, pa.SourceStatus, error)
	Limits    RuntimeLimits
	// Attachments reads a message's stored pictures for its prompt.
	Attachments AttachmentReader
	Inputs      InputReader
	// Rooms gates group members' room turns; without it a room submission
	// is unsupported. Its repository must implement RoomRepository.
	Rooms RoomGate
	// SharedMemory returns the machine's shared memory section for a Bot,
	// already filtered by its Project and its own switch; empty adds nothing.
	SharedMemory func(context.Context, pa.Bot) string
	// ReplyLanguage reads the current setting at the native prompt boundary.
	ReplyLanguage func() string
	// Charter reads the Bot's Project team charter for every prompt and notes
	// which version each sent prompt carried. Nil delivers no charter.
	Charter CharterSource
}

func (r *Engine) replyLanguage() string {
	if r.o.ReplyLanguage != nil {
		return r.o.ReplyLanguage()
	}
	return ""
}
