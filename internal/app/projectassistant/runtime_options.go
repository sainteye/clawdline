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
	Commands        CommandReader
	Repository      Repository
	RestartHistory  RestartHistoryReader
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

func replyLanguage(o RuntimeOptions) string {
	if o.ReplyLanguage != nil {
		return o.ReplyLanguage()
	}
	return ""
}

type backgroundChannelKey struct{}

func backgroundSlotReady(ctx context.Context, repo Repository, key pa.BotKey) bool {
	r, ok := repo.(interface {
		BackgroundSlotWaiting(context.Context, pa.BotKey) (bool, error)
	})
	if !ok {
		return true
	}
	waiting, err := r.BackgroundSlotWaiting(ctx, key)
	return err == nil && !waiting
}

type backgroundOwnership interface {
	BackgroundOwner(context.Context, pa.BotKey) (pa.BotKey, error)
}

// Only conversation operations can resolve a private worker. A worker inherits
// the owner's current human access, never authority from its identifier.
func backgroundChannel(ctx context.Context, s *Service, key pa.BotKey) (context.Context, bool, error) {
	repo, ok := s.opts.Repository.(backgroundOwnership)
	if !ok {
		return ctx, false, nil
	}
	owner, err := repo.BackgroundOwner(ctx, key)
	if err != nil || owner.BotID == "" {
		return ctx, false, err
	}
	return context.WithValue(ctx, backgroundChannelKey{}, key), true, nil
}
