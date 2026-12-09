package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type listSessionReader struct{ daemonports.SessionProducts }

func (r listSessionReader) peek() (daemonports.SessionsSnapshot, bool) { return r.PeekSnapshot() }

func (r listSessionReader) since(at time.Time) (daemonports.SessionsSnapshot, error) {
	return r.SnapshotSince(at)
}

type listTaskReader struct{ daemonports.SessionProducts }

func (r listTaskReader) peek() (contract.TaskList, bool) { return r.PeekTasks() }

func (r listTaskReader) invalidate() { r.InvalidateTasks() }

type listProducer struct {
	daemonports.SessionProducts
	sessions listSessionReader
	tasks    listTaskReader
}

func (p listProducer) snapshot() daemonports.SessionsSnapshot { return p.Snapshot() }

func (p listProducer) subscribe() (int, <-chan struct{}) { return p.Subscribe() }

func (p listProducer) unsubscribe(id int) { p.Unsubscribe(id) }

func (p listProducer) startConfirmed(id string) func() { return p.StartConfirmed(id) }

func (a *sessionAssembly) lists() listProducer {
	p := a.products()
	return listProducer{SessionProducts: p, sessions: listSessionReader{p}, tasks: listTaskReader{p}}
}

func (a *sessionAssembly) products() daemonports.SessionProducts {
	if svc := a.service(); svc != nil {
		return svc.Products()
	}
	return daemonports.SessionProducts{
		Snapshot: func() daemonports.SessionsSnapshot {
			return daemonports.SessionsSnapshot{Sessions: []daemonports.SessionRowWire{}}
		},
		PeekSnapshot: func() (daemonports.SessionsSnapshot, bool) { return daemonports.SessionsSnapshot{}, false },
		SnapshotSince: func(time.Time) (daemonports.SessionsSnapshot, error) {
			return daemonports.SessionsSnapshot{}, daemonports.ErrSessionsUnavailable
		},
		TaskList:        func() (contract.TaskList, error) { return contract.TaskList{}, daemonports.ErrSessionsUnavailable },
		PeekTasks:       func() (contract.TaskList, bool) { return contract.TaskList{}, false },
		InvalidateTasks: func() {},
		Subscribe:       func() (int, <-chan struct{}) { return 0, nil },
		Unsubscribe:     func(int) {},
		StartConfirmed:  func(string) func() { return nil },
	}
}

func (s *Server) CloudSessions(ctx context.Context) ([]byte, bool) {
	if s.ext != nil && s.ext.sessions != nil {
		return s.ext.sessions.CloudSessions(ctx)
	}
	return nil, false
}

func (s *Server) CloudSessionsFresh(ctx context.Context) ([]byte, bool) {
	if s.ext != nil && s.ext.sessions != nil {
		return s.ext.sessions.CloudSessionsFresh(ctx)
	}
	return nil, false
}

func (s *Server) CloudSessionLook(id string) {
	if s.ext != nil && s.ext.sessions != nil {
		s.ext.sessions.CloudSessionLook(id)
	}
}

// CloudPromptChanges is a content-free invalidation signal. Only the current
// authenticated s/ row carries the suggestion, never the ss/ status feed.
func (s *Server) CloudPromptChanges() <-chan struct{} {
	if screens := s.sessions.screens(); screens != nil {
		return screens.PromptChanges()
	}
	return nil
}

func (a *sessionAssembly) serveList(w http.ResponseWriter, r *http.Request) {
	if svc := a.service(); svc != nil {
		svc.ServeSessions(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (a *sessionAssembly) payload(ctx context.Context) daemonports.SessionsSnapshot {
	return a.payloadFrom(ctx, a.host.sessionProviders().Reading(ctx))
}

func (a *sessionAssembly) payloadFrom(ctx context.Context, inv session.Inventory) daemonports.SessionsSnapshot {
	if svc := a.service(); svc != nil {
		return svc.SnapshotFrom(ctx, inv)
	}
	return daemonports.SessionsSnapshot{Sessions: []daemonports.SessionRowWire{}}
}

func (a *sessionAssembly) eventSource() httptransport.SessionEventSource {
	products := a.products()
	return httptransport.SessionEventSource{
		Subscribe: products.Subscribe, Unsubscribe: products.Unsubscribe,
		Snapshot: func() httptransport.SessionEvent { return sessionEvent(products.Snapshot()) },
		PeekSnapshot: func() (httptransport.SessionEvent, bool) {
			snapshot, ok := products.PeekSnapshot()
			if !ok {
				return httptransport.SessionEvent{}, false
			}
			return sessionEvent(snapshot), true
		},
		TaskList: products.TaskList, PeekTasks: products.PeekTasks,
	}
}

func sessionEvent(snapshot daemonports.SessionsSnapshot) httptransport.SessionEvent {
	identity, err := daemonports.SessionChangeIdentity(snapshot.Sessions)
	if err != nil {
		return httptransport.SessionEvent{}
	}
	return httptransport.SessionEvent{Generation: snapshot.Scan.Generation, Identity: identity, Payload: snapshot}
}
