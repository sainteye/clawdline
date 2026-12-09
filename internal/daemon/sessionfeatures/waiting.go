package sessionfeatures

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/app"
)

// The waiting push's wiring (app.Waiting, docs/push.md "有人在等你回答").

// newWaitingWatcher connects the detector to the broker outbox.
func (s *Service) newWaitingWatcher() *app.Waiting {
	w := &app.Waiting{Store: s.runtime.Store, After: waitingAfter(), Enabled: func() bool { return s.runtime.NotificationEnabled("push_on_waiting") }, Language: s.productLanguage}
	w.ModelCapacityEnabled = func() bool { return s.runtime.NotificationEnabled("push_on_model_capacity") }
	if s.runtime.Broker != nil {
		// The push goes out the way the capacity push does: recorded with its
		// decision in one transaction, then run by the broker's outbox, whose
		// recovery never sends a begun push twice.
		w.Run = func(ctx context.Context, ids []int64) { s.runtime.Broker.Sessions.RunRecorded(ctx, ids) }
		w.Role = s.waitingRole
	}
	return w
}

// waitingRole is the task whose tab a terminal is, the newest when a terminal
// was more than one child's. Asked only when a stop is due.
func (s *Service) waitingRole(ctx context.Context, terminal string) (app.WaitingRole, bool) {
	records, _, err := s.runtime.Broker.Ledger.Records(ctx)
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
// it kept while it ran beside the retired v1 board sweep.
var waitingTick = 15 * time.Second

// StartWaiting runs the watcher of sessions standing on a question, which
// pushes "a session is waiting for you" (docs/push.md "有人在等你回答"). It
// needs the broker: its push is one of the broker's outbox effects. Started by
// the daemon; until 2026-10-17 it was started from inside the v1 board sweep,
// and retiring that sweep stopped this push with it.
func (s *Service) StartWaiting(ctx context.Context) {
	if s.runtime.Broker == nil {
		return
	}
	s.watchWaiting(ctx, waitingTick)
}

// watchWaiting reads the session list on the board's clock and hands it to
// the watcher. It takes whatever reading is held while that is younger than
// its own tick — the broker's beat takes one every five seconds — so on a
// running daemon it costs no scan of its own; only when nothing else has read
// the machine for a whole tick does it share in a new one.
func (s *Service) watchWaiting(ctx context.Context, tick time.Duration) {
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
func (s *Service) observeWaiting(ctx context.Context, tick time.Duration) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("a reading panicked: %v", v)
		}
	}()
	s.waitingOnce.Do(func() { s.waitingWatcher = s.newWaitingWatcher() })
	_, err = s.waitingWatcher.Observe(ctx, s.runtime.ReadingWithin(ctx, tick))
	return err
}
