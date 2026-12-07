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

func (p listProducer) taskList() (contract.TaskList, error) { return p.TaskList() }

func (p listProducer) subscribe() (int, <-chan struct{}) { return p.Subscribe() }

func (p listProducer) unsubscribe(id int) { p.Unsubscribe(id) }

func (p listProducer) startConfirmed(id string) func() { return p.StartConfirmed(id) }

func (part *sessionAssembly) lists() listProducer {
	s := part.server
	p := s.sessionProducts()
	return listProducer{SessionProducts: p, sessions: listSessionReader{p}, tasks: listTaskReader{p}}
}

func (part *sessionAssembly) sessionProducts() daemonports.SessionProducts {
	s := part.server
	if svc := s.sessionService(); svc != nil {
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

func (part *sessionAssembly) CloudSessions(ctx context.Context) ([]byte, bool) {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.CloudSessions(ctx)
	}
	return nil, false
}

func (part *sessionAssembly) CloudSessionsFresh(ctx context.Context) ([]byte, bool) {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.CloudSessionsFresh(ctx)
	}
	return nil, false
}

func (part *sessionAssembly) CloudSessionLook(id string) {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		svc.CloudSessionLook(id)
	}
}

func (part *sessionAssembly) sessions(w http.ResponseWriter, r *http.Request) {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		svc.ServeSessions(w, r)
		return
	}
	httptransport.WriteNoSuchRoute(w, r)
}

func (part *sessionAssembly) sessionsPayload(ctx context.Context) daemonports.SessionsSnapshot {
	s := part.server
	return s.sessionsPayloadFrom(ctx, s.reading(ctx))
}

func (part *sessionAssembly) sessionsPayloadFrom(ctx context.Context, inv session.Inventory) daemonports.SessionsSnapshot {
	s := part.server
	if svc := s.sessionService(); svc != nil {
		return svc.SnapshotFrom(ctx, inv)
	}
	return daemonports.SessionsSnapshot{Sessions: []daemonports.SessionRowWire{}}
}

func (part *sessionAssembly) sessionEventSource() httptransport.SessionEventSource {
	s := part.server
	products := s.sessionProducts()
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
