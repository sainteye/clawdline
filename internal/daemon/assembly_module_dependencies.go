package daemon

import (
	"context"
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// Store returns the shared store so modules can use the same durable state and receipts.
func (part *productAssembly) Store() *store.Store { s := part.server; return s.store }

// ServeSessions serves the Session list for a trusted in-process reader.
func (part *productAssembly) ServeSessions(w http.ResponseWriter, r *http.Request) {
	s := part.server
	s.sessions(w, r)
}

// FindSession resolves a live Session.
func (part *productAssembly) FindSession(ctx context.Context, id string) (session.Session, error) {
	s := part.server
	return s.actions().Find(ctx, id)
}

// FindSessionForRead resolves a Session through the shared read path.
func (part *productAssembly) FindSessionForRead(ctx context.Context, id string) (session.Session, error) {
	s := part.server
	return s.actions().FindForRead(ctx, id)
}

// ReadTaskRecord returns the broker's record for a task.
func (part *productAssembly) ReadTaskRecord(ctx context.Context, id string) (orchestrator.Record, error) {
	s := part.server
	record, _, err := s.broker.Record(ctx, id)
	return record, err
}

// ProjectPaths lists paths from the same place catalog as the project picker.
func (part *productAssembly) ProjectPaths(limit int) []string {
	s := part.server
	places := s.listProjectPlaces(nil, limit)
	paths := make([]string, 0, len(places))
	for _, place := range places {
		paths = append(paths, place.Path)
	}
	return paths
}

// ListedPlaces lists the Project catalog the squad picker reads.
func (part *productAssembly) ListedPlaces(ctx context.Context) []projects.Place {
	s := part.server
	return s.squadListedPlaces(ctx)
}

// OpenRootAssignment opens (or replays) a Root assignment through the broker.
func (part *productAssembly) OpenRootAssignment(ctx context.Context, key string, req orchestrator.RootAssignmentRequest) (orchestrator.RootAssignment, bool, error) {
	s := part.server
	return s.broker.OpenRootAssignment(ctx, key, req)
}

// UpdateCheckerFactory is the hosted BUILD.json checker factory WithUpdateChecker supplied.
func (part *productAssembly) UpdateCheckerFactory() daemonports.UpdateCheckerFactory {
	s := part.server
	if s.ext == nil {
		return nil
	}
	return s.ext.updateCheckerFactory
}

func (part *productAssembly) LiveSession(ctx context.Context, conversation string) (session.Session, error) {
	s := part.server
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveSession(ctx, conversation)
}

func (part *productAssembly) computerBridge() *computerbridge.Bridge {
	s := part.server
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Bridge()
	}
	return nil
}

func (part *productAssembly) computerDriver() computer.Driver {
	s := part.server
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Driver()
	}
	return nil
}

func (part *productAssembly) BrowserBroker() *orchestrator.Broker { s := part.server; return s.broker }

func (part *productAssembly) setBrowserAwareSettings(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	s := part.server
	if svc := s.browserService(); svc != nil {
		return svc.SetSettings(f, changes)
	}
	return f.Set(changes)
}

func (part *productAssembly) forgetClosedBrowser(conversation string) {
	s := part.server
	if svc := s.browserService(); svc != nil {
		svc.ForgetClosedSession(conversation)
	}
}

// ProjectIcons returns the shared project icon registry.
func (part *productAssembly) ProjectIcons() *icon.Registry {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.Icons()
	}
	return nil
}

// ProjectMemory returns the shared project memory store.
func (part *productAssembly) ProjectMemory() *memory.Store { s := part.server; return s.memoryStore() }

// RecentProjectPlaces returns the same known directories as the Session picker.
func (part *productAssembly) RecentProjectPlaces(ctx context.Context) []projects.Place {
	s := part.server
	return s.listProjectPlaces(s.liveDirectories(ctx), 40)
}

// SquadCatalog returns the shared skill and role inventory.
func (part *productAssembly) SquadCatalog(ctx context.Context) (squad.Catalog, error) {
	s := part.server
	return s.squadCatalog(ctx)
}

// OwnedAgent reports whether the daemon has a live host for assistant.
func (part *productAssembly) OwnedAgent(assistant session.Assistant) bool {
	s := part.server
	return s.ownedHost(assistant) != nil
}

// ModelOffered checks the machine's current model catalogue.
func (part *productAssembly) ModelOffered(agent, model string) (bool, []string) {
	s := part.server
	return s.modelOffered(agent, model)
}

// ReleaseStatus returns the local release updater's current observation.
func (part *productAssembly) ReleaseStatus() contract.UpdateStatus {
	s := part.server
	if updater := s.ReleaseUpdater(); updater != nil {
		return updater.Status()
	}
	return contract.UpdateStatus{}
}

// BrowserRuntime returns the browser service connected to this daemon.
func (part *productAssembly) BrowserRuntime() daemonports.BrowserService {
	s := part.server
	return s.browserService()
}

// ComputerRuntime returns the computer service connected to this daemon.
func (part *productAssembly) ComputerRuntime() daemonports.ComputerService {
	s := part.server
	if s.ext != nil {
		return s.ext.computer
	}
	return nil
}

// QuotaReader returns the daemon's configured provider quota reader.
func (part *productAssembly) QuotaReader() *limits.Reader { s := part.server; return s.quotaReader() }

// ProjectRegistry returns the shared registry used by the Session picker.
func (part *productAssembly) ProjectRegistry() *projects.PlaceRegistry {
	s := part.server
	if svc := s.projectsOps(); svc != nil {
		return svc.ProjectRegistry()
	}
	return nil
}
