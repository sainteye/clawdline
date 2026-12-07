package http

import (
	"context"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/githubissues"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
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

// GitHubConnection returns this machine's shared GitHub authorization.
func (s *Server) GitHubConnection() *githubissues.Connection { return s.githubIntegration() }
