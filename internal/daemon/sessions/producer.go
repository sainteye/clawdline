package sessions

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The session list and the task list are built once per tick, by one producer,
// for everybody who reads them.
//
// Until this file each `/v1/events` connection kept its own two-second clock
// and rebuilt the whole sessions payload and the first task page on every
// tick, and the Cloud publisher built the sessions payload a third way through
// an in-process `GET /v1/sessions` every five seconds. Building a sessions
// payload is about eight SQLite reads and a write per row (observeExecutions),
// so a console open in three tabs with the Cloud line up was four builds every
// tick of the same machine at the same moment. Measured on 2026-10-09 the
// scan generation advanced by two to three per two-second frame on one stream.
//
// Each reader still decides for itself what to send: a stream compares the
// product against what it last told its own client, exactly as before, so the
// frames a client sees are the frames it saw. Only the builds are shared.

type listProducer struct {
	done     context.Context
	every    time.Duration
	sessions httptransport.LatestSessionProduct[httptransport.SessionsSnapshot]
	tasks    httptransport.LatestSessionProduct[contract.TaskList]

	mu          sync.Mutex
	subs        map[int]chan struct{}
	next        int
	cancel      context.CancelFunc
	launchCheck *launchInventoryCheck
}

type launchInventoryCheck struct {
	timer       *time.Timer
	running     bool
	signalled   bool
	shared      bool
	fallbackDue bool
}

// lists initializes the shared Session and task products on first use.
func (s *sessionCore) lists() *listProducer {
	s.listsOnce.Do(func() {
		p := &listProducer{done: s.done, every: httptransport.SessionStreamTick(), subs: map[int]chan struct{}{}}
		p.sessions.SetBuilder(func(ctx context.Context) (httptransport.SessionsSnapshot, error) {
			return s.sessionsPayload(ctx), nil
		})
		p.tasks.SetBuilder(func(ctx context.Context) (contract.TaskList, error) {
			return s.taskPage(ctx)
		})
		s.listsProducer = p
	})
	return s.listsProducer
}

// subscribe asks to be woken after every tick's build. The channel holds one
// wake: a reader that is still writing its last frame when the next tick lands
// reads the newest product once, not every product it missed.
func (p *listProducer) subscribe() (int, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	id := p.next
	wake := make(chan struct{}, 1)
	p.subs[id] = wake
	if p.cancel == nil {
		ctx, cancel := context.WithCancel(p.done)
		p.cancel = cancel
		go p.run(ctx)
	}
	return id, wake
}

func (p *listProducer) unsubscribe(id int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.subs, id)
	if len(p.subs) == 0 && p.cancel != nil {
		p.cancel()
		p.cancel = nil
		if p.launchCheck != nil {
			p.launchCheck.timer.Stop()
			p.launchCheck = nil
		}
	}
}

func (p *listProducer) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if p.launchCheck != nil {
		p.launchCheck.timer.Stop()
		p.launchCheck = nil
	}
}

// startConfirmed schedules a fresh discovery pass for watching consoles. One
// signal can bring it forward. Keep the original deadline if the early read
// misses that exact assistant or if several launches share the check.
func (p *listProducer) startConfirmed(id string) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.subs) == 0 {
		return nil
	}
	check := p.launchCheck
	if check == nil {
		check = &launchInventoryCheck{}
		p.launchCheck = check
		check.timer = time.AfterFunc(p.every/2, func() { p.checkLaunches(check, "") })
	} else {
		check.shared = true
	}
	return func() { p.checkLaunches(check, id) }
}

func (p *listProducer) checkLaunches(check *launchInventoryCheck, readyID string) {
	p.mu.Lock()
	if p.launchCheck != check || (readyID != "" && check.signalled) {
		p.mu.Unlock()
		return
	}
	if check.running {
		check.fallbackDue = check.fallbackDue || readyID == ""
		p.mu.Unlock()
		return
	}
	check.running = true
	check.signalled = readyID != ""
	p.mu.Unlock()
	// The last shared snapshot may have read the machine before the
	// launch. Reuse the single build lane with a fresh inventory fence.
	snapshot, err := p.sessions.Since(time.Now())
	ready := false
	for _, row := range snapshot.Sessions {
		if row.ID == readyID && (row.State == contract.SessionStateIdle || row.Menu != nil) {
			ready = true
			break
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.launchCheck != check {
		return
	}
	check.running = false
	if readyID == "" || (err == nil && ready && !check.shared) {
		check.timer.Stop()
		p.launchCheck = nil
	} else if check.fallbackDue {
		check.timer.Reset(0)
	}
	if err == nil {
		p.wakeSubscribersLocked()
	}
}

func (p *listProducer) wakeSubscribersLocked() {
	for _, wake := range p.subs {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (p *listProducer) run(ctx context.Context) {
	ticker := time.NewTicker(p.every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// A failed task build is the stream's to skip, as it always was;
			// it does not hold back the session list.
			_, _ = p.sessions.Refresh()
			_, _ = p.tasks.Refresh()
			p.mu.Lock()
			p.wakeSubscribersLocked()
			p.mu.Unlock()
		}
	}
}

// snapshot is the session list no older than one tick.
func (p *listProducer) snapshot() httptransport.SessionsSnapshot {
	value, _ := p.sessions.Get(p.every)
	return value
}

// taskList is the first task page no older than one tick.
func (p *listProducer) taskList() (contract.TaskList, error) {
	return p.tasks.Get(p.every)
}

// CloudSessionsFresh is CloudSessions built now: the publisher's look right
// after a press from a page (cloud.Publisher.Fresh), when the shared product
// may still be the screen from before the press.
func (s *sessionCore) CloudSessionsFresh(context.Context) ([]byte, bool) {
	value, err := s.lists().sessions.Since(time.Now())
	if err != nil {
		return nil, false
	}
	body, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return body, true
}

// CloudSessionLook is the publisher's way to make one Session's next screen
// reading a capture (cloud.Publisher.Look): the same window a press opens
// (app.HeldScreens.Pressed), opened by a page asking for that row again.
func (s *sessionCore) CloudSessionLook(id string) {
	s.providers.Inventory().Held.Pressed(id)
}

// CloudSessions is the session list as the Cloud publisher reads it: the
// product every stream reads, encoded as `GET /v1/sessions` answers it, so the
// publisher no longer builds one of its own through the route.
func (s *sessionCore) CloudSessions(context.Context) ([]byte, bool) {
	body, err := json.Marshal(s.lists().snapshot())
	if err != nil {
		return nil, false
	}
	return body, true
}
