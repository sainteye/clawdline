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
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// Store returns the shared store so modules can use the same durable state and receipts.
func Store(s *Server) *store.Store { return s.store }

// ServeSessions serves the Session list for a trusted in-process reader.
func ServeSessions(s *Server, w http.ResponseWriter, r *http.Request) {
	serveSessionList(s, w, r)
}

// FindSession resolves a live Session.
func FindSession(s *Server, ctx context.Context, id string) (session.Session, error) {
	return actions(s).Find(ctx, id)
}

// FindSessionForRead resolves a Session through the shared read path.
func FindSessionForRead(s *Server, ctx context.Context, id string) (session.Session, error) {
	return actions(s).FindForRead(ctx, id)
}

// ReadTaskRecord returns the broker's record for a task.
func ReadTaskRecord(s *Server, ctx context.Context, id string) (brokerstate.Record, error) {
	record, _, err := s.broker.Record(ctx, id)
	return record, err
}

// ProjectPaths lists paths from the same place catalog as the project picker.
func ProjectPaths(s *Server, limit int) []string {
	places := listProjectPlaces(s, nil, limit)
	paths := make([]string, 0, len(places))
	for _, place := range places {
		paths = append(paths, place.Path)
	}
	return paths
}

// ListedPlaces lists the Project catalog the squad picker reads.
func ListedPlaces(s *Server, ctx context.Context) []projects.Place {
	return squadListedPlaces(s, ctx)
}

// OpenRootAssignment opens (or replays) a Root assignment through the broker.
func OpenRootAssignment(s *Server, ctx context.Context, key string, req brokerstate.RootAssignmentRequest) (orchmodel.RootAssignment, bool, error) {
	return s.broker.OpenRootAssignment(ctx, key, req)
}

// UpdateCheckerFactory is the hosted BUILD.json checker factory WithUpdateChecker supplied.
func UpdateCheckerFactory(s *Server) daemonports.UpdateCheckerFactory {
	if s.ext == nil {
		return nil
	}
	return s.ext.updateCheckerFactory
}

func LiveSession(s *Server, ctx context.Context, conversation string) (session.Session, error) {
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveSession(ctx, conversation)
}

func setBrowserAwareSettings(s *Server, f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if svc := browserService(s); svc != nil {
		return svc.SetSettings(f, changes)
	}
	return f.Set(changes)
}

func forgetClosedBrowser(s *Server, conversation string) {
	if svc := browserService(s); svc != nil {
		svc.ForgetClosedSession(conversation)
	}
}

// ProjectIcons returns the shared project icon registry.
func ProjectIcons(s *Server) *icon.Registry {
	if svc := projectsOps(s); svc != nil {
		return svc.Icons()
	}
	return nil
}

// ProjectMemory returns the shared project memory store.
func ProjectMemory(s *Server) *memory.Store { return memoryStore(s) }

// RecentProjectPlaces returns the same known directories as the Session picker.
func RecentProjectPlaces(s *Server, ctx context.Context) []projects.Place {
	return listProjectPlaces(s, liveDirectories(s, ctx), 40)
}

// SquadCatalog returns the shared skill and role inventory.
func SquadCatalog(s *Server, ctx context.Context) (squad.Catalog, error) {
	return squadCatalog(s, ctx)
}

// OwnedAgent reports whether the daemon has a live host for assistant.
func OwnedAgent(s *Server, assistant session.Assistant) bool {
	return ownedHost(s, assistant) != nil
}

// ModelOffered checks the machine's current model catalogue.
func ModelOffered(s *Server, agent, model string) (bool, []string) {
	return modelOffered(s, agent, model)
}

// ReleaseStatus returns the local release updater's current observation.
func ReleaseStatus(s *Server) contract.UpdateStatus {
	if updater := ReleaseUpdater(s); updater != nil {
		return updater.Status()
	}
	return contract.UpdateStatus{}
}

// BrowserRuntime returns the browser service connected to this daemon.
func BrowserRuntime(s *Server) daemonports.BrowserService {
	return browserService(s)
}

// ComputerRuntime returns the computer service connected to this daemon.
func ComputerRuntime(s *Server) daemonports.ComputerService {
	if s.ext != nil {
		return s.ext.computer
	}
	return nil
}

// QuotaReader returns the daemon's configured provider quota reader.
func QuotaReader(s *Server) *limits.Reader { return quotaReader(s) }

// ProjectRegistry returns the shared registry used by the Session picker.
func ProjectRegistry(s *Server) *projects.PlaceRegistry {
	if svc := projectsOps(s); svc != nil {
		return svc.ProjectRegistry()
	}
	return nil
}
