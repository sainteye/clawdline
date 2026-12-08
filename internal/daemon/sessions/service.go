// Package sessions serves live Sessions, conversation records, media and Playbooks.
package sessions

import (
	"context"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime is the Session and broker surface supplied by the composition root.
type Runtime = daemonports.SessionRuntime

type Options struct {
	StateDir     string
	TerminalHost ports.OwnedTerminals
	// TurnReports reads the turn status reports that `clawdline report` stores.
	TurnReports daemonports.TurnReportPort
}

type Service struct {
	sessionCore
	artifactRoutes      artifactRoutes
	snippetRoutes       snippetRoutes
	host                ports.OwnedTerminals
	reports             daemonports.TurnReportPort
	term                terminalState
	transcriptBaselines transcriptBaselines
	facts               *transcript.RecordFacts
	pictures            pictures
	thumbs              *artifacts.ThumbnailCache
}

type artifactRoutes struct {
	*sessionCore
	pictures *pictures
	thumbs   *artifacts.ThumbnailCache
}

// sessionCore owns the shared live inventory, list products and launch state.
type sessionCore struct {
	dir     string
	runtime Runtime
	done    context.Context
	stop    context.CancelFunc
	screens *app.Screens
	restore *app.SessionRestore
	archive *app.SessionArchive

	providers     *daemonports.SessionProviders
	liveContext   *liveContext
	lastScreen    atomic.Pointer[screenReading]
	listsOnce     sync.Once
	listsProducer *listProducer
	signInChecks  signInCheckCache
	turns         workingClock
	warmShells    *terminal.WarmShells
}

func New(opts Options) *Service {
	ctx, stop := context.WithCancel(context.Background())
	svc := &Service{
		sessionCore: sessionCore{dir: opts.StateDir, done: ctx, stop: stop, liveContext: newLiveContext(), providers: &daemonports.SessionProviders{}},
		host:        opts.TerminalHost, reports: opts.TurnReports,
		facts: transcript.NewRecordFacts(), pictures: newPictures(opts.StateDir),
		thumbs: artifacts.NewThumbnailCache(int(httptransport.CapacityLimit(capacity.CacheImageThumbs))),
	}
	svc.artifactRoutes = artifactRoutes{sessionCore: &svc.sessionCore, pictures: &svc.pictures, thumbs: svc.thumbs}
	svc.snippetRoutes = snippetRoutes{runtime: &svc.runtime}
	svc.warmShells = svc.newWarmShells()
	return svc
}

// BindRuntime supplies the daemon's shared dependencies before serving requests.
func (s *Service) BindRuntime(runtime Runtime) {
	if runtime.Key == nil {
		runtime.Key = func(ctx context.Context, id, key, expect string) (session.Session, error) {
			return s.Actions().Key(ctx, id, key, expect)
		}
	}
	if runtime.SubmitTyped == nil {
		runtime.SubmitTyped = func(ctx context.Context, id, text string) (session.Session, error) {
			return s.Actions().SubmitTyped(ctx, id, text)
		}
	}
	if runtime.PrepareStarter == nil {
		runtime.PrepareStarter = s.PrepareStarter
	}
	if runtime.Media.WireMenu == nil {
		runtime.Media.WireMenu = func(item session.Session) any { return wireMenu(item) }
	}
	s.runtime = runtime
	// The retained FIFOs identify panes whose pipes belong to this daemon.
	screenDir := filepath.Join(s.dir, "screens")
	s.screens = app.NewScreens(runtime.TerminalHosts, terminal.NewPaneSignal(screenDir, terminal.NewTmux()), runtime.PublishScreen)
	s.restore = s.newSessionRestore()
	s.archive = s.newSessionArchive()
	if source := s.providers.ReadingSource(); source != nil && s.restore != nil {
		source.Observe(s.restore.Observe)
	}
}

func (s *sessionCore) Screens() *app.Screens { return s.screens }

func (s *sessionCore) Records() (*app.SessionRestore, *app.SessionArchive) {
	return s.restore, s.archive
}

func (s *Service) Close() error {
	s.stop()
	s.lists().stop()
	if s.screens != nil {
		s.screens.Stop()
	}
	return nil
}

func (s *Service) authority() *auth.Authority {
	if s.runtime.Authority == nil {
		return nil
	}
	return s.runtime.Authority()
}

func (s *Service) cloudTerminalLine() httptransport.CloudTerminalLine {
	if s.runtime.CloudTerminalLine == nil {
		return nil
	}
	return s.runtime.CloudTerminalLine()
}

func (s *Service) warmShellCount() int {
	if s.runtime.WarmShellCount == nil {
		return s.WarmShells().Count()
	}
	return s.runtime.WarmShellCount()
}

func (s *Service) installedRoles(ctx context.Context) func(string) bool {
	if s.runtime.InstalledRoles == nil {
		return nil
	}
	return s.runtime.InstalledRoles(ctx)
}

func (s *sessionCore) reading(ctx context.Context) session.Inventory {
	if s.runtime.Reading != nil {
		return s.runtime.Reading(ctx)
	}
	return s.providers.Reading(ctx)
}

func (s *sessionCore) recordPath(item session.Session) string {
	if s.runtime.Media.RecordPath != nil {
		return s.runtime.Media.RecordPath(item)
	}
	return ""
}

func (s *Service) executionMachine() string {
	if s.runtime.Media.ExecutionMachine != nil {
		return s.runtime.Media.ExecutionMachine()
	}
	return ""
}

func (s *sessionCore) ownedHost(assistant session.Assistant) daemonports.SessionOwnedHistory {
	if s.runtime.Media.OwnedHistory != nil {
		return s.runtime.Media.OwnedHistory(assistant)
	}
	return nil
}

func (s *sessionCore) admitPinnedTarget(w http.ResponseWriter, r *http.Request, id string) bool {
	if s.runtime.Media.AdmitPinnedTarget != nil {
		return s.runtime.Media.AdmitPinnedTarget(w, r, id)
	}
	if r.Header.Get("X-Clawdline-Target-Machine") != "" || r.Header.Get("X-Clawdline-Execution-Generation") != "" {
		refuseExecutionCheckUnavailable(w)
		return false
	}
	return true
}

func refuseExecutionCheckUnavailable(w http.ResponseWriter) {
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "execution_check_unavailable", "The selected Session execution could not be confirmed on this machine.")
}
