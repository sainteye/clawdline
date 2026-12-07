// Package sessions owns the daemon's terminal HTTP routes, live screens and
// conversation restore and archive records.
package sessions

import (
	"context"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Runtime is the Session and broker surface supplied by the composition root.
type Runtime = httptransport.SessionRuntime

type Options struct {
	StateDir     string
	TerminalHost ports.OwnedTerminals
	// TurnReports reads the turn status reports that `clawdline report` stores.
	TurnReports httptransport.TurnReportPort
}

type Service struct {
	dir     string
	host    ports.OwnedTerminals
	reports httptransport.TurnReportPort
	runtime Runtime
	term    terminalState
	done    context.Context
	stop    context.CancelFunc
	screens *app.Screens
	restore *app.SessionRestore
	archive *app.SessionArchive
}

func New(opts Options) *Service {
	ctx, stop := context.WithCancel(context.Background())
	return &Service{dir: opts.StateDir, host: opts.TerminalHost, reports: opts.TurnReports, done: ctx, stop: stop}
}

// BindRuntime supplies the daemon's shared dependencies before serving requests.
func (s *Service) BindRuntime(runtime Runtime) {
	s.runtime = runtime
	// The retained FIFOs identify panes whose pipes belong to this daemon.
	screenDir := filepath.Join(s.dir, "screens")
	s.screens = app.NewScreens(runtime.TerminalHosts, terminal.NewPaneSignal(screenDir, terminal.NewTmux()), runtime.PublishScreen)
	s.restore = s.newSessionRestore()
	s.archive = s.newSessionArchive()
}

func (s *Service) Screens() *app.Screens { return s.screens }

func (s *Service) Records() (*app.SessionRestore, *app.SessionArchive) { return s.restore, s.archive }

func (s *Service) Close() error {
	s.stop()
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
		return 0
	}
	return s.runtime.WarmShellCount()
}

func (s *Service) installedRoles(ctx context.Context) func(string) bool {
	if s.runtime.InstalledRoles == nil {
		return nil
	}
	return s.runtime.InstalledRoles(ctx)
}

func (s *Service) reading(ctx context.Context) session.Inventory {
	if s.runtime.Reading == nil {
		return session.Inventory{}
	}
	return s.runtime.Reading(ctx)
}
