// Package sessionfeatures owns the Session planner, suggestions, titles, recaps,
// message boards, pauses and waiting and rotation projections.
package sessionfeatures

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type Runtime = daemonports.SessionFeaturesRuntime

type Options struct {
	StateDir      string
	RecapMode     func() string
	PlanIntent    func(context.Context, string, []planner.Place, []string) (contract.IntentDraft, error)
	NameSession   func(context.Context, string, string) (string, error)
	SuggestPrompt func(context.Context, string, string, time.Duration) (string, error)
}

// Service owns the feature state for one daemon.
type Service struct {
	dir     string
	runtime Runtime

	intentState
	promptSuggestions *promptSuggestions
	recaps            *recapBook
	// waitTargetsSeen tracks the largest wait list before truncation.
	waitTargetsSeen atomic.Int64
	waitingOnce     sync.Once
	waitingWatcher  *app.Waiting
}

func New(opts Options) *Service {
	s := &Service{dir: opts.StateDir}
	local := planner.New()
	local.Timeout = time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds)) * time.Second
	s.planIntent, s.nameSession, s.draftRole = local.Draft, local.Name, local.DraftRole
	s.promptSuggestions = s.newPromptSuggestions(local)
	if opts.PlanIntent != nil {
		s.planIntent = opts.PlanIntent
	}
	if opts.NameSession != nil {
		s.nameSession = opts.NameSession
	}
	if opts.SuggestPrompt != nil {
		s.promptSuggestions.model = opts.SuggestPrompt
	}
	recap := planner.New()
	recap.Timeout = maxSessionRecapDuration
	s.recaps = newRecapBook(s.dir, recap.Recap, opts.RecapMode, func(item session.Session) string {
		return s.recordPath(item)
	})
	s.recaps.language = s.productLanguage
	return s
}

// BindRuntime supplies the shared live producers before starting workers or serving requests.
func (s *Service) BindRuntime(runtime Runtime) {
	s.runtime = runtime
	s.ReloadPromptSuggestions()
}

func (s *Service) Recaps() *recapBook { return s.recaps }

func (s *Service) settingsFile() *nextconfig.File { return daemonports.SettingsFile(s.dir) }

func (s *Service) productLanguage() string { return daemonports.ProductLanguage(s.dir) }

// The admission mutex protects the queue depth. The second mutex serializes
// model turns across planning, title and role suggestions.
type intentState struct {
	planIntent          func(context.Context, string, []planner.Place, []string) (contract.IntentDraft, error)
	nameSession         func(context.Context, string, string) (string, error)
	draftRole           func(context.Context, string, string) (planner.RoleDraft, error)
	firstSessionRequest func(session.Session) (string, error)
	sessionTailRead     func(session.Session) (transcript.Page, error)
	intentContext       func(context.Context) ([]planner.Place, []string)
	intentMu            sync.Mutex
	intentRun           sync.Mutex
	intentQueued        int
}

func (s *Service) ownedHost(assistant session.Assistant) daemonports.SessionNamingHost {
	if s.runtime.OwnedHost == nil {
		return nil
	}
	return s.runtime.OwnedHost(assistant)
}

func (s *Service) recordPath(item session.Session) string {
	if s.runtime.RecordPath == nil {
		return ""
	}
	return s.runtime.RecordPath(item)
}
