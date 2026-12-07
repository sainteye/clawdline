package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// Store returns the shared store so modules can use the same durable state and receipts.
func (s *Server) Store() *store.Store { return s.store }

// ServeSessions serves the Session list for a trusted in-process reader.
func (s *Server) ServeSessions(w http.ResponseWriter, r *http.Request) { s.sessions(w, r) }

// ServeTranscript serves transcript pages for a trusted in-process reader.
func (s *Server) ServeTranscript(w http.ResponseWriter, r *http.Request) { s.transcriptRoute(w, r) }

// FindSession resolves a live Session.
func (s *Server) FindSession(ctx context.Context, id string) (session.Session, error) {
	return s.actions().Find(ctx, id)
}

// FindSessionForRead resolves a Session through the shared read path.
func (s *Server) FindSessionForRead(ctx context.Context, id string) (session.Session, error) {
	return s.actions().FindForRead(ctx, id)
}

// ReadTaskRecord returns the broker's record for a task.
func (s *Server) ReadTaskRecord(ctx context.Context, id string) (orchestrator.Record, error) {
	record, _, err := s.broker.Record(ctx, id)
	return record, err
}

// FindTodoConversation resolves a Session's to-do owner through the read path.
func (s *Server) FindTodoConversation(ctx context.Context, id string) (string, error) {
	return s.sessionTodoConversation(ctx, id, true)
}

// WorkSystem returns the shared work application service.
func (s *Server) WorkSystem() *app.WorkSystemV2 { return s.workV2() }

// SessionRecaps returns the shared book of Session recaps.
func (s *Server) SessionRecaps() interface {
	On() bool
	Now(context.Context, session.Session) (*contract.SessionRecap, bool, error)
} {
	return s.recaps
}

// ProjectPaths lists paths from the same place catalog as the project picker.
func (s *Server) ProjectPaths(limit int) []string {
	readers := s.projectReaders()
	if readers == nil || readers.places == nil {
		return nil
	}
	places := readers.places.List(nil, limit)
	paths := make([]string, 0, len(places))
	for _, place := range places {
		paths = append(paths, place.Path)
	}
	return paths
}

// Version is this build as `clawdline version` prints it.
func (s *Server) Version() string { return s.version }

// ListedPlaces lists the Project catalog the squad picker reads.
func (s *Server) ListedPlaces(ctx context.Context) []projects.Place { return s.squadListedPlaces(ctx) }

// OpenRootAssignment opens (or replays) a Root assignment through the broker.
func (s *Server) OpenRootAssignment(ctx context.Context, key string, req orchestrator.RootAssignmentRequest) (orchestrator.RootAssignment, bool, error) {
	return s.broker.OpenRootAssignment(ctx, key, req)
}

// UpdateCheckerFactory is the hosted BUILD.json checker factory WithUpdateChecker supplied.
func (s *Server) UpdateCheckerFactory() UpdateCheckerFactory {
	if s.ext == nil {
		return nil
	}
	return s.ext.updateCheckerFactory
}

func (s *Server) LiveSession(ctx context.Context, conversation string) (session.Session, error) {
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveSession(ctx, conversation)
}

func (s *Server) computerBridge() *computerbridge.Bridge {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Bridge()
	}
	return nil
}

func (s *Server) computerDriver() computer.Driver {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Driver()
	}
	return nil
}

func (s *Server) BrowserBroker() *orchestrator.Broker { return s.broker }

func (s *Server) setBrowserAwareSettings(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if svc := s.browserService(); svc != nil {
		return svc.SetSettings(f, changes)
	}
	return f.Set(changes)
}

func (s *Server) forgetClosedBrowser(conversation string) {
	if svc := s.browserService(); svc != nil {
		svc.ForgetClosedSession(conversation)
	}
}

// ProjectRegistrySnapshot is the registered Project list and its hidden directories.
type ProjectRegistrySnapshot = projectRegistrySnapshot

var (
	// ErrAmbiguousRegisteredProject indicates colliding registered launch IDs.
	ErrAmbiguousRegisteredProject = errAmbiguousRegisteredProject
	// ErrInvalidRegisteredLabel indicates a registered Project with an unreadable label.
	ErrInvalidRegisteredLabel = errInvalidRegisteredLabel
)

// ProjectCatalogChoices projects the shared Session and Bot project picker contract.
func ProjectCatalogChoices(registry ProjectRegistrySnapshot, recent []projects.Place) []contract.RegisteredProjectChoice {
	return projectCatalogChoices(registry, recent)
}

// ValidProjectLabel reports whether a label can be returned in the project catalogue.
func ValidProjectLabel(label string) bool { return validProjectLabel(label) }

// ProjectIcons returns the shared project icon registry.
func (s *Server) ProjectIcons() *icon.Registry { return s.icons }

// ArtifactThumbnails returns the shared artifact thumbnail cache.
func (s *Server) ArtifactThumbnails() *artifacts.ThumbnailCache { return s.thumbs }

// ProjectMemory returns the shared project memory store.
func (s *Server) ProjectMemory() *memory.Store { return s.memoryStore() }

// FreshReading takes a current reading for a caller making a Session admission decision.
func (s *Server) FreshReading(ctx context.Context) session.Inventory { return s.freshReading(ctx) }

// RecentProjectPlaces returns the same known directories as the Session picker.
func (s *Server) RecentProjectPlaces(ctx context.Context) []projects.Place {
	return s.recentProjectPlaces(ctx)
}

// SquadCatalog returns the shared skill and role inventory.
func (s *Server) SquadCatalog(ctx context.Context) (squad.Catalog, error) { return s.squadCatalog(ctx) }

// OwnedAgent reports whether the daemon has a live host for assistant.
func (s *Server) OwnedAgent(assistant session.Assistant) bool { return s.ownedHost(assistant) != nil }

// ModelOffered checks the machine's current model catalogue.
func (s *Server) ModelOffered(agent, model string) (bool, []string) {
	return s.modelOffered(agent, model)
}

// ReleaseStatus returns the local release updater's current observation.
func (s *Server) ReleaseStatus() contract.UpdateStatus {
	if updater := s.ReleaseUpdater(); updater != nil {
		return updater.Status()
	}
	return contract.UpdateStatus{}
}

// CountCloudRoutineHook attributes a verified Cloud delivery to the same
// diagnostic route row as a directly received webhook.
func (s *Server) CountCloudRoutineHook(w http.ResponseWriter, r *http.Request, handle http.Handler) {
	key := routeKey(r.Method, "/hooks/routines/", r.URL.EscapedPath())
	s.routeStatsTable().countRoute(key, callerCloud, w, r, handle)
}

// BrowserRuntime returns the browser service connected to this daemon.
func (s *Server) BrowserRuntime() BrowserService { return s.browserService() }

// ComputerRuntime returns the computer service connected to this daemon.
func (s *Server) ComputerRuntime() ComputerService {
	if s.ext != nil {
		return s.ext.computer
	}
	return nil
}

// QuotaReader returns the daemon's configured provider quota reader.
func (s *Server) QuotaReader() *limits.Reader { return s.quotaReader() }

// TurnReports returns the configured reader and maintenance port.
func (s *Server) TurnReports() TurnReportPort { return s.turnReports }

// ProjectRegistry returns the shared registry used by the Session picker.
func (s *Server) ProjectRegistry() *projects.PlaceRegistry { return s.projectReaders().registry }
