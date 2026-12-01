package http

import (
	"context"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// computerLivenessTimeout bounds one liveness read of the Session registry.
const computerLivenessTimeout = 2 * time.Second

func sessionIncarnation(id string, pid int) string { return id + ":" + strconv.Itoa(pid) }

// computerLiveness answers the bridge's liveness question. A Session is live
// while the registry still binds its conversation to the same terminal and
// process and a current observation shows the assistant working. A Bot is
// judged by the callback the Bot Host
// registers with SetComputerBotLiveness, and is not live without one.
type computerLiveness struct{ s *Server }

func (l computerLiveness) IsLive(actor computer.Actor) bool {
	switch actor.Kind {
	case computer.ActorSession:
		if l.s.broker == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), computerLivenessTimeout)
		defer cancel()
		sess, err := l.s.broker.LiveSession(ctx, actor.ID)
		if err != nil {
			return false
		}
		return sessionLive(sess, actor)
	case computer.ActorBot:
		l.s.computerCtl.mu.Lock()
		check := l.s.computerCtl.botLive
		l.s.computerCtl.mu.Unlock()
		return check != nil && check(actor)
	}
	return false
}

func sessionLive(sess session.Session, actor computer.Actor) bool {
	if actor.Incarnation != "" && sessionIncarnation(sess.ID, sess.PID) != actor.Incarnation {
		return false
	}
	age := time.Since(sess.Observation.ObservedAt)
	return sess.State == session.StateWorking && sess.Observation.Freshness == session.FreshnessCurrent &&
		age >= 0 && age <= computerbridge.HolderLapseSeconds*time.Second
}

// SetComputerBotLiveness registers how a Bot actor's turn is judged live
// (its Host fence, active turn and waiting state). Nil makes every Bot not live.
func (s *Server) SetComputerBotLiveness(check func(computer.Actor) bool) {
	s.computerCtl.mu.Lock()
	s.computerCtl.botLive = check
	s.computerCtl.mu.Unlock()
}
