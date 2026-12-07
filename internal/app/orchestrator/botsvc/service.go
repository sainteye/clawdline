package botsvc

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Service owns source-host attachment, Bot admission, chat presence, and
// callback liveness. The zero value has no host wiring and fails closed.
// R is the Broker's durable child record passed to its closeability audit.
type Service[R any] struct {
	AssistantAuthority *AssistantAuthority
	AssistantBridge    AssistantBridge
	DiscoveryHandoff   func(context.Context, work.DiscoveryHandoff) (string, error)
	assistantHostMu    sync.Mutex
	assistantHost      atomic.Pointer[assistantHostWiring]
	BotHost            BotLifecycleHost[R]
	// CallbackDaemonEnv captures the accepting daemon's fixed installation
	// target. Caller-provided environment never overrides it.
	CallbackDaemonEnv   func() map[string]string
	assistantMu         sync.Mutex
	botPermissionReader atomic.Pointer[permissionReader]
	BotPresence         ChatPresence
	callbacks           callbackRuns
}

type permissionReader func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error)

// LockAdmission serializes Bot capacity and shared claim checks through durable
// task creation. The returned unlock function is safe to call more than once.
func (s *Service[R]) LockAdmission() func() {
	s.assistantMu.Lock()
	return sync.OnceFunc(s.assistantMu.Unlock)
}

// AttachBotPermission installs the first non-nil late-bound permission reader.
func (s *Service[R]) AttachBotPermission(fn func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error)) {
	if fn != nil {
		reader := permissionReader(fn)
		s.botPermissionReader.CompareAndSwap(nil, &reader)
	}
}

func (s *Service[R]) permissionReader() permissionReader {
	if fn := s.botPermissionReader.Load(); fn != nil {
		return *fn
	}
	return nil
}

// ChatPresence is the live-console presence used to defer a Bot decision push.
type ChatPresence interface {
	Report(bot, conversation string, viewing bool, at time.Time)
	Viewing(bot, conversation string, at time.Time) bool
	Count() int
}

// ReportViewing records the active console's observation if presence is wired.
func (s *Service[R]) ReportViewing(bot, conversation string, viewing bool, at time.Time) {
	if s.BotPresence != nil {
		s.BotPresence.Report(bot, conversation, viewing, at)
	}
}

// ViewingCount reports the number of remembered chats for capacity diagnostics.
func (s *Service[R]) ViewingCount() int {
	if s.BotPresence == nil {
		return 0
	}
	return s.BotPresence.Count()
}
