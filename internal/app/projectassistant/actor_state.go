package projectassistant

import (
	"context"
	"sync"
	"sync/atomic"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// actorCleanupPhase models the Engine-owned cleanup retention lifecycle of one
// runtimeActor. Folding retained and retrying into one enum makes the invalid
// combination (retrying && !retained) unrepresentable.
type actorCleanupPhase uint8

const (
	cleanupNone actorCleanupPhase = iota
	cleanupRetained
	cleanupRetrying
)

// actorOwnership holds the per-actor fields strictly guarded by Engine.mu.
// Every state transition goes through a checked method on this type.
type actorOwnership struct {
	project      pa.ProjectScope
	users        int
	phase        actorCleanupPhase
	processOwned bool
	cleanupErr   error
}

func (o *actorOwnership) isRetained() bool {
	return o.phase == cleanupRetained || o.phase == cleanupRetrying
}

func (o *actorOwnership) isRetrying() bool {
	return o.phase == cleanupRetrying
}

func (o *actorOwnership) acquireUser() {
	o.users++
}

func (o *actorOwnership) releaseUser() {
	o.users--
}

func (o *actorOwnership) canEvict() bool {
	return o.users == 0 && !o.isRetained()
}

func (o *actorOwnership) markProcessOwned() {
	o.processOwned = true
}

func (o *actorOwnership) clearProcessOwnedIfUnretained() {
	if !o.isRetained() {
		o.processOwned = false
	}
}

// retain moves the actor into a retained cleanup phase and reports whether the
// caller should spawn the single bounded background retry loop.
func (o *actorOwnership) retain(err error, allowRetry bool) (startRetry bool) {
	o.cleanupErr = err
	if o.phase == cleanupRetrying {
		return false
	}
	if allowRetry {
		o.phase = cleanupRetrying
		return true
	}
	o.phase = cleanupRetained
	return false
}

// stopRetry records that the background cleanup retry loop exited. If cleanup
// already confirmed, phase remains cleanupNone.
func (o *actorOwnership) stopRetry() {
	if o.phase == cleanupRetrying {
		o.phase = cleanupRetained
	}
}

// confirmCleaned clears retention, cleanup error, and process ownership once
// cleanup is verified (or explicitly released without confirmation).
func (o *actorOwnership) confirmCleaned() {
	o.phase = cleanupNone
	o.cleanupErr = nil
	o.processOwned = false
}

// sessionPhase models the actor.mu-owned lifecycle of the native ProviderSession.
// Folding opening and closing into one enum makes opening && closing impossible.
type sessionPhase uint8

const (
	sessionAbsent sessionPhase = iota
	sessionOpening
	sessionReady
	sessionClosing
)

// actorSessionState holds the native session handle and its phase under actor.mu.
type actorSessionState struct {
	phase   sessionPhase
	session ProviderSession
}

func (s *actorSessionState) isOpening() bool {
	return s.phase == sessionOpening
}

func (s *actorSessionState) isClosing() bool {
	return s.phase == sessionClosing
}

func (s *actorSessionState) handle() ProviderSession {
	return s.session
}

func (s *actorSessionState) beginOpening() {
	s.phase = sessionOpening
}

// finishOpening transitions out of sessionOpening. When entered is true the
// provider open call ran and owns the resulting handle; otherwise any prior
// absence is restored without clearing an unrelated handle.
func (s *actorSessionState) finishOpening(session ProviderSession, entered bool) {
	if entered {
		s.session = session
		if session != nil {
			s.phase = sessionReady
		} else {
			s.phase = sessionAbsent
		}
		return
	}
	if s.session != nil {
		s.phase = sessionReady
	} else {
		s.phase = sessionAbsent
	}
}

func (s *actorSessionState) beginClosing() {
	s.phase = sessionClosing
}

// detachSession clears the session handle after close completes or is
// abandoned, while keeping sessionClosing until the active turn finishes so
// in-flight steer/permission gates continue to treat the turn as closing.
func (s *actorSessionState) detachSession() {
	s.session = nil
	if s.phase != sessionClosing {
		s.phase = sessionAbsent
	}
}

// resetAfterTurn clears post-close sessionClosing once no turn or session is active.
func (s *actorSessionState) resetAfterTurn() {
	if s.session == nil && s.phase == sessionClosing {
		s.phase = sessionAbsent
	}
}

type routineCompletion struct {
	turn   pa.Turn
	text   string
	answer string
}

type runtimeActor struct {
	// Immutable identity and lifetime controls.
	key         pa.BotKey
	lifetime    context.Context
	stop        context.CancelFunc
	maintenance bool // owns the actor without a chat turn

	// Strictly guarded by Engine.mu.
	owner actorOwnership

	// Strictly guarded by actor.mu (except stopped, which is atomic).
	mu           sync.Mutex
	sessionState actorSessionState
	completion   *routineCompletion // persisted before releasing a retained owner
	compacted    *pa.Message        // the agent's own compaction during the finishing turn
	working      bool
	cancel       context.CancelFunc
	turnID       string
	// Includes only pending offers durably committed for this active turn.
	pendingPermissions int
	permissionFence    pa.Fence
	sourcePermissions  map[string]*sourcePermission
	stopped            atomic.Bool
	// steering holds queued turns handed to the agent by Send now until it
	// answers; the worker does not start one meanwhile.
	steering           map[string]bool
	requestedHookSteer map[string]bool     // queued turns explicitly asked to soft-steer via Send now
	steeringSettlement *steeringSettlement // confirmed answer awaiting storage
	lostReply          bool                // reconcile the previous reply after settlement
	steeredTurnID      string
	handoffAuthority   handoffInputAuthority
}
