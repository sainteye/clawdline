// Package antigravity owns the daemon's Antigravity and Grok session runtimes.
package antigravity

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Runtime supplies the Project and Session authorities the providers share.
type Runtime struct {
	Store             *store.Store
	RegisteredProject func(context.Context, string) bool
	Memory            func(string) string
	Language          func(string) string
	Title             func(context.Context, session.Session)
	GeminiQuota       func(*contract.SessionLimits, error)
}

// Service owns provider lifecycle, the managed hook bridge and both owned hosts.
type Service struct {
	cfg       config.Config
	settings  *nextconfig.File
	runtime   Runtime
	terminals []ports.TerminalHost
	identity  *transcript.Host
	antigravityState
	lifecycleMu sync.Mutex
	stop        func()
}

// New constructs an inactive provider service for this daemon state directory.
func New(cfg config.Config, settings *nextconfig.File) *Service {
	return &Service{cfg: cfg, settings: settings}
}

// BindRuntime supplies live dependencies before provider startup.
func (s *Service) BindRuntime(runtime Runtime) {
	s.runtime = runtime
}

// BindTerminals wires the adapters before the shared inventory starts reading.
func (s *Service) BindTerminals(processes *process.PS, identity *transcript.Host, hosts []ports.TerminalHost) {
	s.terminals, s.identity = hosts, identity
	s.wireAntigravity(processes)
}

// Terminal adapts both owned hosts to the shared terminal inventory.
func (s *Service) Terminal() ports.TerminalHost { return ownedAntigravityTerminal{s} }

// Bindings returns the active managed bridge, if one has been published.
func (s *Service) Bindings() ports.AntigravityBindings {
	if b := s.antigravityBridge.Load(); b != nil {
		return b
	}
	return nil
}

// Start follows the dependency order for publishing managed policy.
func (s *Service) Start(ctx context.Context) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.stop != nil {
		return
	}
	projects, err := s.StartAntigravityProjectConsent(ctx)
	if err != nil {
		log.Print("antigravity: antigravity_project_consent_unavailable")
	}
	launches, err := s.StartAntigravityLaunchStore(ctx)
	if err != nil {
		log.Print("antigravity: antigravity_context_unavailable")
	}
	hooks, err := s.StartAntigravity(ctx, s.ManagedAntigravityOptions())
	if err != nil {
		var typed *antigravity.BridgeError
		if errors.As(err, &typed) {
			log.Printf("antigravity: %s", typed.Code)
		} else {
			log.Print("antigravity: antigravity_runtime_failed")
		}
	}
	agy, err := s.StartAntigravitySessions(ctx)
	if err != nil {
		log.Print("antigravity: owned_session_start_failed")
	}
	grok, err := s.StartGrokSessions(ctx)
	if err != nil {
		log.Print("grok: owned_session_start_failed")
	}
	s.stop = func() {
		for _, stop := range []func(){grok, agy, hooks, launches, projects} {
			if stop != nil {
				stop()
			}
		}
	}
}

// Close joins the hook callbacks before closing their owners.
func (s *Service) Close() error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	return nil
}

// MaintainHistory periodically compacts large historical tool outputs in
// long-inactive Antigravity and Grok conversations while keeping user/assistant
// messages and entry ordinals intact.
func (s *Service) MaintainHistory(ctx context.Context) {
	if s.cfg.Dir == "" {
		return
	}
	wait := time.NewTimer(2 * time.Minute)
	defer wait.Stop()
	select {
	case <-ctx.Done():
		return
	case <-wait.C:
	}
	run := func() {
		retention := time.Duration(store.DoneEffectRetentionSecondsLimit) * time.Second
		batch := store.RetentionPruneBatchLimit
		started := time.Now()
		var total antigravitysession.HistoryCompactionReport
		for _, h := range s.OwnedHosts() {
			if h == nil {
				continue
			}
			for {
				if ctx.Err() != nil || time.Since(started) >= usagestore.BotProcessOpenBudgetLimit {
					break
				}
				rep, err := h.CompactInactiveToolOutputs(ctx, time.Now(), retention, batch)
				total.Conversations += rep.Conversations
				total.Entries += rep.Entries
				total.SavedBytes += rep.SavedBytes
				if err != nil {
					log.Printf("antigravity history compaction failed: %v", err)
					break
				}
				if rep.Entries == 0 {
					break
				}
			}
		}
		if total.Entries > 0 {
			log.Printf("antigravity history compaction: conversations=%d entries=%d saved_bytes=%d took=%s",
				total.Conversations, total.Entries, total.SavedBytes, time.Since(started).Round(time.Millisecond))
		}
	}
	run()
	ticker := time.NewTicker(store.ReferenceImageSweepIntervalLimit)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
