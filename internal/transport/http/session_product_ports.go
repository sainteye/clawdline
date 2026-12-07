package http

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// productBuildSeconds bounds one shared build. It is the longer of the two
// deadlines the readers it replaces had: the route's eight seconds (the
// stream's was five).
const productBuildSeconds = 8

// latest is one value built on demand and shared while it is fresh.
//
// A reader that finds no value younger than the age it can accept joins the
// build in flight, or starts one; it never starts a second. A failed build is
// not remembered, so the next reader tries again.
type latest[T any] struct {
	build func(context.Context) (T, error)

	mu     sync.Mutex
	at     time.Time
	value  T
	ok     bool
	flight chan struct{}
	err    error
	// flightStarted is when the build in flight began, and valueStarted when
	// the build behind value did: what `since` compares a moment against.
	flightStarted time.Time
	valueStarted  time.Time
	invalidatedAt time.Time
	// builds counts the builds that ran, for the tests that prove sharing.
	builds atomic.Int64
}

// get answers a value no older than maxAge, building one when there is none.
func (l *latest[T]) get(maxAge time.Duration) (T, error) {
	l.mu.Lock()
	if l.ok && time.Since(l.at) < maxAge && !l.valueStarted.Before(l.invalidatedAt) {
		value := l.value
		l.mu.Unlock()
		return value, nil
	}
	waitForOldBuild := l.flight != nil && l.flightStarted.Before(l.invalidatedAt)
	l.mu.Unlock()
	return l.refreshFrom(context.Background(), waitForOldBuild)
}

func (l *latest[T]) invalidate() {
	l.mu.Lock()
	l.invalidatedAt = time.Now()
	l.mu.Unlock()
}

// peek is the newest value there is, however old, without building.
func (l *latest[T]) peek() (T, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.value, l.ok
}

// refresh builds now, or waits for the build that is already running.
func (l *latest[T]) refresh() (T, error) {
	return l.refreshFrom(context.Background(), false)
}

// refreshFrom is refresh with base's values, never its cancellation, on the
// build's context: how `since` tells the build which scan it may read. `own`
// waits out a build in flight and then builds, instead of taking its answer.
func (l *latest[T]) refreshFrom(base context.Context, own bool) (T, error) {
	l.mu.Lock()
	for own && l.flight != nil {
		flight := l.flight
		l.mu.Unlock()
		<-flight
		l.mu.Lock()
	}
	if flight := l.flight; flight != nil {
		l.mu.Unlock()
		<-flight
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.value, l.err
	}
	flight := make(chan struct{})
	l.flight = flight
	started := time.Now()
	l.flightStarted = started
	l.mu.Unlock()

	// The build has a clock of its own and not a reader's: a tab that closes
	// while the build runs must not cancel it for every other reader waiting
	// on it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(base), productBuildSeconds*time.Second)
	value, err := l.build(ctx)
	cancel()
	l.builds.Add(1)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.err = err
	if err == nil {
		l.value, l.at, l.ok, l.valueStarted = value, time.Now(), true, started
	} else if l.ok {
		// A failed build leaves the last good value where peek finds it, and
		// get will try again rather than serve it as fresh.
		l.at = time.Time{}
	}
	l.flight = nil
	close(flight)
	if err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// since answers a value from a build of its own, begun at or after `t`, whose
// readings come from scans begun at or after `t` too (app.WithReadingSince). A
// build in flight is waited out, never joined: it was not asked for `t`, and
// its readings may be the held scan from before it.
//
// Measured on 2026-10-12: the Cloud publisher's looks 246 ms and 1242 ms after a
// press both asked for a build now, both joined a build that had begun before
// the press, and the pressed Session's row went out six seconds later on the
// next ordinary pass. With the build taken fresh the looks still sent another
// Session's row: the build read the inventory's held scan, which was older.
func (l *latest[T]) since(t time.Time) (T, error) {
	return l.refreshFrom(app.WithReadingSince(context.Background(), t), true)
}

// listProducer is the one clock behind every session-list and task-list reader.
//
// It runs only while somebody subscribes: with no stream open and no Cloud
// line, a `GET /v1/sessions` builds on demand and the machine is not scanned
// for nobody.

type LatestSessionProduct[T any] struct{ latest[T] }

func (l *LatestSessionProduct[T]) SetBuilder(build func(context.Context) (T, error)) { l.build = build }
func (l *LatestSessionProduct[T]) Get(age time.Duration) (T, error)                  { return l.get(age) }
func (l *LatestSessionProduct[T]) Since(at time.Time) (T, error)                     { return l.since(at) }
func (l *LatestSessionProduct[T]) Peek() (T, bool)                                   { return l.peek() }
func (l *LatestSessionProduct[T]) Refresh() (T, error)                               { return l.refresh() }
func (l *LatestSessionProduct[T]) RefreshFrom(ctx context.Context, own bool) (T, error) {
	return l.refreshFrom(ctx, own)
}
func (l *LatestSessionProduct[T]) Invalidate() { l.invalidate() }

type SessionProducts struct {
	Snapshot        func() SessionsSnapshot
	PeekSnapshot    func() (SessionsSnapshot, bool)
	SnapshotSince   func(time.Time) (SessionsSnapshot, error)
	TaskList        func() (contract.TaskList, error)
	PeekTasks       func() (contract.TaskList, bool)
	InvalidateTasks func()
	Subscribe       func() (int, <-chan struct{})
	Unsubscribe     func(int)
	StartConfirmed  func(string) func()
}

type listSessionReader struct{ SessionProducts }

func (r listSessionReader) peek() (SessionsSnapshot, bool)               { return r.PeekSnapshot() }
func (r listSessionReader) since(at time.Time) (SessionsSnapshot, error) { return r.SnapshotSince(at) }

type listTaskReader struct{ SessionProducts }

func (r listTaskReader) peek() (contract.TaskList, bool) { return r.PeekTasks() }
func (r listTaskReader) invalidate()                     { r.InvalidateTasks() }

type listProducer struct {
	SessionProducts
	sessions listSessionReader
	tasks    listTaskReader
}

func (p listProducer) snapshot() SessionsSnapshot           { return p.Snapshot() }
func (p listProducer) taskList() (contract.TaskList, error) { return p.TaskList() }
func (p listProducer) subscribe() (int, <-chan struct{})    { return p.Subscribe() }
func (p listProducer) unsubscribe(id int)                   { p.Unsubscribe(id) }
func (p listProducer) startConfirmed(id string) func()      { return p.StartConfirmed(id) }

func (s *Server) lists() listProducer {
	p := s.sessionProducts()
	return listProducer{SessionProducts: p, sessions: listSessionReader{p}, tasks: listTaskReader{p}}
}

func (s *Server) sessionProducts() SessionProducts {
	if svc := sessionService(s); svc != nil {
		return svc.Products()
	}
	return SessionProducts{
		Snapshot:        func() SessionsSnapshot { return SessionsSnapshot{Sessions: []SessionRowWire{}} },
		PeekSnapshot:    func() (SessionsSnapshot, bool) { return SessionsSnapshot{}, false },
		SnapshotSince:   func(time.Time) (SessionsSnapshot, error) { return SessionsSnapshot{}, ErrSessionsUnavailable },
		TaskList:        func() (contract.TaskList, error) { return contract.TaskList{}, ErrSessionsUnavailable },
		PeekTasks:       func() (contract.TaskList, bool) { return contract.TaskList{}, false },
		InvalidateTasks: func() {},
		Subscribe:       func() (int, <-chan struct{}) { return 0, nil },
		Unsubscribe:     func(int) {},
		StartConfirmed:  func(string) func() { return nil },
	}
}

func (s *Server) CloudSessions(ctx context.Context) ([]byte, bool) {
	if svc := sessionService(s); svc != nil {
		return svc.CloudSessions(ctx)
	}
	return nil, false
}
func (s *Server) CloudSessionsFresh(ctx context.Context) ([]byte, bool) {
	if svc := sessionService(s); svc != nil {
		return svc.CloudSessionsFresh(ctx)
	}
	return nil, false
}
func (s *Server) CloudSessionLook(id string) {
	if svc := sessionService(s); svc != nil {
		svc.CloudSessionLook(id)
	}
}
func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	if svc := sessionService(s); svc != nil {
		svc.ServeSessions(w, r)
		return
	}
	writeNoSuchRoute(w, r)
}
func (s *Server) sessionsPayload(ctx context.Context) SessionsSnapshot {
	return s.sessionsPayloadFrom(ctx, s.reading(ctx))
}
func (s *Server) sessionsPayloadFrom(ctx context.Context, inv session.Inventory) SessionsSnapshot {
	if svc := sessionService(s); svc != nil {
		return svc.SnapshotFrom(ctx, inv)
	}
	return SessionsSnapshot{Sessions: []SessionRowWire{}}
}
func SessionStreamTick() time.Duration { return streamTick() }
