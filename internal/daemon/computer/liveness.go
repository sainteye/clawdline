package computer

import (
	"context"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// livenessTimeout bounds one liveness read of the Session registry.
const livenessTimeout = 2 * time.Second

// SessionIncarnation returns the canonical session+pid incarnation identifier.
func SessionIncarnation(id string, pid int) string { return id + ":" + strconv.Itoa(pid) }

type serviceLiveness struct{ svc *Service }

func (l serviceLiveness) IsLive(actor computer.Actor) bool {
	switch actor.Kind {
	case computer.ActorSession:
		l.svc.mu.Lock()
		liveFn := l.svc.liveSession
		l.svc.mu.Unlock()
		if liveFn == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), livenessTimeout)
		defer cancel()
		sess, err := liveFn(ctx, actor.ID)
		if err != nil {
			return false
		}
		return SessionLive(sess, actor)
	case computer.ActorBot:
		l.svc.mu.Lock()
		check := l.svc.botLive
		l.svc.mu.Unlock()
		return check != nil && check(actor)
	}
	return false
}

// SessionLive reports whether sess currently matches actor and is working within the holder lapse window.
func SessionLive(sess session.Session, actor computer.Actor) bool {
	if actor.Incarnation != "" && SessionIncarnation(sess.ID, sess.PID) != actor.Incarnation {
		return false
	}
	age := time.Since(sess.Observation.ObservedAt)
	return sess.State == session.StateWorking && sess.Observation.Freshness == session.FreshnessCurrent &&
		age >= 0 && age <= computerbridge.HolderLapseSeconds*time.Second
}
