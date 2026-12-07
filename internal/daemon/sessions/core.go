package sessions

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

func (s *sessionCore) Providers() *daemonports.SessionProviders { return s.providers }

func (s *sessionCore) UseProviders(providers *daemonports.SessionProviders) {
	s.providers = providers
}

func (s *sessionCore) freshReading(ctx context.Context) session.Inventory {
	if read := s.runtime.FreshReading; read != nil {
		return read(ctx)
	}
	if s.providers.ReadingSource() == nil && s.runtime.Reading != nil {
		return s.runtime.Reading(ctx)
	}
	return s.providers.FreshReading(ctx)
}

func (s *Service) Actions() app.Actions {
	return s.actionsWithPictures(s.ActionPictures())
}

func (s *sessionCore) actionsWithPictures(pictures app.Pictures) app.Actions {
	inventory := s.providers.Inventory()
	a := app.Actions{
		Inventory: *inventory, Reading: s.providers.ReadingSource(), Terminals: inventory.Terminals,
		Store: s.runtime.Store, Processes: terminal.ProcessCloser{}, Restore: s.restore, Archives: s.archive,
		Pictures: pictures, RemoteControl: s.providers.RemoteControl(),
	}
	if s.runtime.Core.Owed != nil {
		a.Owed = func(ctx context.Context) ([]task.Obligation, error) {
			return s.runtime.Core.Owed(ctx, s.reading(ctx).Sessions)
		}
	}
	if bind := s.runtime.Core.Antigravity; bind != nil {
		a.Antigravity, a.AntigravityPolicy = bind()
	}
	return a
}

func (s *sessionCore) PrepareStarter(inv session.Inventory) func(string) app.Starter {
	reading := s.startReadingFrom(inv)
	return func(cwd string) app.Starter {
		row := reading
		if cwd != "" {
			row.live = append(append([]string(nil), reading.live...), cwd)
		}
		return s.starter(row)
	}
}

func (s *sessionCore) WarmShells() *terminal.WarmShells {
	return s.warmShells
}

func (s *sessionCore) Products() daemonports.SessionProducts {
	p := s.lists()
	return daemonports.SessionProducts{
		Snapshot: p.snapshot, PeekSnapshot: p.sessions.Peek, SnapshotSince: p.sessions.Since,
		TaskList: p.taskList, PeekTasks: p.tasks.Peek, InvalidateTasks: p.tasks.Invalidate,
		Subscribe: p.subscribe, Unsubscribe: p.unsubscribe, StartConfirmed: p.startConfirmed,
	}
}

func (s *sessionCore) taskPage(ctx context.Context) (contract.TaskList, error) {
	if page := s.runtime.Core.TaskPage; page != nil {
		return page(ctx)
	}
	return contract.TaskList{}, daemonports.ErrSessionsUnavailable
}

func (s *sessionCore) projectIcons() *icon.Registry {
	if icons := s.runtime.Core.ProjectIcons; icons != nil {
		return icons()
	}
	return nil
}

func (s *sessionCore) projectHeavyWork(ctx context.Context, tasks []orchestrator.Record, unreadable []orchestrator.Unreadable, err error) daemonports.SessionHeavyWork {
	if project := s.runtime.Core.ProjectHeavyWork; project != nil {
		return project(ctx, tasks, unreadable, err)
	}
	return daemonports.SessionHeavyWork{CallbacksKnown: true}
}

func (s *sessionCore) promptSuggestion(item session.Session, turn string, now time.Time) *contract.PromptSuggestion {
	if observe := s.runtime.PromptSuggestion; observe != nil {
		return observe(item, turn, now)
	}
	return nil
}

func (s *sessionCore) promptSuggestionUsage() (int, int) {
	if usage := s.runtime.Core.PromptSuggestionUsage; usage != nil {
		return usage()
	}
	return 0, 0
}

func (s *sessionCore) recapUsage(running bool) int {
	if usage := s.runtime.Core.RecapUsage; usage != nil {
		return usage(running)
	}
	return 0
}

func (s *sessionCore) launchHoldCount() int {
	if usage := s.runtime.Core.LaunchHoldCount; usage != nil {
		return usage()
	}
	return 0
}

func (s *sessionCore) titleReading(age bool) capacity.Reading {
	if read := s.runtime.Core.TitleReading; read != nil {
		return read(age)
	}
	return capacity.Unmeasured("Session title ledger unavailable")
}

func (s *sessionCore) recordRootClosure(ctx context.Context, assignment string, closed session.Session, method string, forced bool) error {
	if record := s.runtime.Core.RecordRootClosure; record != nil {
		return record(ctx, assignment, closed, method, forced)
	}
	return nil
}

func (s *sessionCore) onTmuxOpened(id string) {
	s.providers.Inventory().Held.OpenedTmux(id)
	if hold := s.runtime.Core.HoldLaunch; hold != nil {
		hold(id)
	}
}

// ScreenSessions supplies the broker's tab placement from the last list,
// or from the shared inventory when the list has not been read lately.
func (s *sessionCore) ScreenSessions(ctx context.Context) []ownrecords.OnScreen {
	if held := s.lastScreen.Load(); held != nil && time.Since(held.at) < screenMaxAge {
		return held.rows
	}
	return s.rememberScreen(s.reading(ctx).Sessions)
}

const screenMaxAge = 10 * time.Second

type screenReading struct {
	at   time.Time
	rows []ownrecords.OnScreen
}

func (s *sessionCore) rememberScreen(items []session.Session) []ownrecords.OnScreen {
	rows := daemonports.OnScreenSessions(items)
	s.lastScreen.Store(&screenReading{at: time.Now(), rows: rows})
	return rows
}

func (s *sessionCore) withOwnSessionTitles(snapshot ownrecords.Snapshot, at time.Time) ownrecords.Snapshot {
	if titles := s.runtime.Core.WithOwnSessionTitles; titles != nil {
		return titles(snapshot, at)
	}
	return snapshot
}
