package http

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// The waiting push's wiring (app.Waiting, docs/push.md "有人在等你回答").

var waitingByServer sync.Map // *Server -> *app.Waiting

// waiting is this server's watcher of sessions standing on a question.
func (s *Server) waiting() *app.Waiting {
	if w, ok := waitingByServer.Load(s); ok {
		return w.(*app.Waiting)
	}
	w := &app.Waiting{Store: s.store, After: waitingAfter(), Enabled: func() bool { return s.notificationEnabled("push_on_waiting") }, Language: s.productLanguage}
	w.ModelCapacityEnabled = func() bool { return s.notificationEnabled("push_on_model_capacity") }
	if s.broker != nil {
		// The push goes out the way the capacity push does: recorded with its
		// decision in one transaction, then run by the broker's outbox, whose
		// recovery never sends a begun push twice.
		w.Run = s.broker.RunEffects
		w.Role = s.waitingRole
	}
	got, _ := waitingByServer.LoadOrStore(s, w)
	return got.(*app.Waiting)
}

// productLanguage is independent of the agent and voice language settings.
// An absent or unreadable setting uses the English source catalog.
func (s *Server) productLanguage() string { return ProductLanguage(s.cfg.Dir) }

// ProductLanguage resolves the daemon UI language from its settings.
func ProductLanguage(dir string) string {
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		return "en"
	}
	language, _ := values.String("product_language")
	return productcopy.Resolve(language)
}

// agentNotifyEnabled is the person's `orchestrator_agent_notify` switch, read
// at every use so turning it off needs no restart. Session waiting has its
// own preference; absent or unreadable is on for agent-authored pushes.
func (s *Server) agentNotifyEnabled() bool {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return true
	}
	on, ok := values.Bool("orchestrator_agent_notify")
	return !ok || on
}

// waitingRole is the task whose tab a terminal is, the newest when a terminal
// was more than one child's. Asked only when a stop is due.
func (s *Server) waitingRole(ctx context.Context, terminal string) (app.WaitingRole, bool) {
	records, _, err := s.broker.Records(ctx)
	if err != nil || terminal == "" {
		return app.WaitingRole{}, false
	}
	found := false
	var role app.WaitingRole
	var newest time.Time
	for _, r := range records {
		if r.ChildTerminalID != terminal || (found && !r.CreatedAt.After(newest)) {
			continue
		}
		found, newest = true, r.CreatedAt
		role = app.WaitingRole{Child: true, Live: !r.State.Terminal(), Title: r.Title, Deadline: r.Deadline()}
	}
	return role, found
}

// waitingAfter is CLAWDLINE_NEXT_WAITING_AFTER, for a person trying the push
// on a daemon of their own; the watcher only ever takes it lower.
func waitingAfter() time.Duration {
	if v := os.Getenv("CLAWDLINE_NEXT_WAITING_AFTER"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return 0
}

// waitingTick is how often the watcher reads the session list: the 15 seconds
// it kept while it ran beside the retired v1 board sweep. A variable so a
// test can watch it take more than one reading.
var waitingTick = 15 * time.Second

// StartWaiting runs the watcher of sessions standing on a question, which
// pushes "a session is waiting for you" (docs/push.md "有人在等你回答"). It
// needs the broker: its push is one of the broker's outbox effects. Started by
// the daemon; until 2026-10-17 it was started from inside the v1 board sweep,
// and retiring that sweep stopped this push with it.
func (s *Server) StartWaiting(ctx context.Context) {
	if s.broker == nil {
		return
	}
	go s.watchWaiting(ctx, waitingTick)
}

// watchWaiting reads the session list on the board's clock and hands it to
// the watcher. It takes whatever reading is held while that is younger than
// its own tick — the broker's beat takes one every five seconds — so on a
// running daemon it costs no scan of its own; only when nothing else has read
// the machine for a whole tick does it share in a new one.
func (s *Server) watchWaiting(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	said := ""
	for {
		if err := s.observeWaiting(ctx, tick); err != nil {
			// Said once until it changes: the sweep runs every few seconds,
			// and the same line every few seconds buries the ones that matter.
			if err.Error() != said {
				log.Printf("waiting push: %v", err)
			}
			said = err.Error()
		} else {
			said = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// observeWaiting is one reading of the watcher. A panic in it is logged and
// the next tick tries again, as the broker and capacity beats do: this push is
// not worth the daemon.
func (s *Server) observeWaiting(ctx context.Context, tick time.Duration) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("a reading panicked: %v", v)
		}
	}()
	_, err = s.waiting().Observe(ctx, s.readingWithin(ctx, tick))
	return err
}

// readingWithin is Server.reading for a reader on a slower clock
// (app.InventoryReading.Within).
func (s *Server) readingWithin(ctx context.Context, age time.Duration) session.Inventory {
	if s.readings == nil {
		return s.inventory.Read(ctx)
	}
	return s.readings.Within(ctx, age)
}
