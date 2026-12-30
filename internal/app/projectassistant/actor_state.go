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
	retryGen     uint64 // bumped on each new retention; scopes retry attempts and degraded release
	retryLoopGen uint64 // generation of the currently running retry goroutine (0 = none)
	retryPending bool   // true when retry is queued for launch once users==0 and retryLoopGen==0
	processOwned bool
	cleanupErr   error
}

func (o *actorOwnership) isRetained() bool {
	return o.phase == cleanupRetained || o.phase == cleanupRetrying
}

func (o *actorOwnership) isRetrying() bool {
	return o.phase == cleanupRetrying
}

func (o *actorOwnership) ownsRetry(gen uint64) bool {
	return gen != 0 && o.isRetained() && o.retryGen == gen && o.retryLoopGen == gen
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

// retain moves the actor into a retained cleanup phase and returns the retry
// generation to launch immediately when no borrower holds the actor and no
// earlier retry loop is still exiting. Otherwise, when allowRetry is true, it
// marks retryPending so release() or the exiting loop launches the single
// bounded retry loop once users==0 and retryLoopGen==0.
func (o *actorOwnership) retain(err error, allowRetry bool) (startGen uint64) {
	o.cleanupErr = err
	if !o.isRetained() {
		o.retryGen++
		o.phase = cleanupRetained
	}
	if !allowRetry {
		o.retryPending = false
		if o.retryLoopGen != o.retryGen {
			o.phase = cleanupRetained
		}
		return 0
	}
	o.phase = cleanupRetrying
	if o.retryLoopGen == o.retryGen {
		return 0
	}
	if o.users == 0 && o.retryLoopGen == 0 {
		o.retryLoopGen = o.retryGen
		o.retryPending = false
		return o.retryGen
	}
	o.retryPending = true
	return 0
}

// takePendingRetry claims a deferred retry loop once no borrower holds the
// actor and no earlier retry loop is still running.
func (o *actorOwnership) takePendingRetry() uint64 {
	if !o.retryPending || !o.isRetained() || o.users != 0 || o.retryLoopGen != 0 {
		return 0
	}
	o.retryPending = false
	o.phase = cleanupRetrying
	o.retryLoopGen = o.retryGen
	return o.retryGen
}

// stopRetry records that the background cleanup retry loop for gen exited.
// An older loop exiting after confirmCleaned or a newer retention only clears
// its own retryLoopGen and never disturbs a newer retention's phase.
func (o *actorOwnership) stopRetry(gen uint64) {
	if gen == 0 || o.retryLoopGen != gen {
		return
	}
	o.retryLoopGen = 0
	if o.phase == cleanupRetrying && !o.retryPending {
		o.phase = cleanupRetained
	}
}

// confirmCleaned clears retention, cleanup error, and process ownership once
// cleanup is verified (or explicitly released without confirmation). Any still
// running retry goroutine keeps its retryLoopGen until it observes the change
// and exits via stopRetry, preventing a second concurrent loop on reuse.
func (o *actorOwnership) confirmCleaned() {
	o.phase = cleanupNone
	o.retryPending = false
	o.cleanupErr = nil
	o.processOwned = false
}

// sessionPhase models the actor.mu-owned lifecycle of the native ProviderSession.
// sessionClosingReopen explicitly represents opening a next-turn or fallback
// replacement session while the prior close guard stays active until Open enters.
type sessionPhase uint8

const (
	sessionAbsent sessionPhase = iota
	sessionOpening
	sessionReady
	sessionClosing
	sessionClosingReopen
)

// actorSessionState holds the native session handle and its phase under actor.mu.
type actorSessionState struct {
	phase   sessionPhase
	session ProviderSession
}

func (s *actorSessionState) isOpening() bool {
	return s.phase == sessionOpening || s.phase == sessionClosingReopen
}

func (s *actorSessionState) isClosing() bool {
	return s.phase == sessionClosing || s.phase == sessionClosingReopen
}

func (s *actorSessionState) handle() ProviderSession {
	return s.session
}

// beginOpening marks the actor as opening a native session. It refuses to
// overwrite an unclosed session handle and preserves an active closing guard
// across turn-2+ and fallback/handoff reopens until finishOpening(entered=true).
func (s *actorSessionState) beginOpening() bool {
	if s.session != nil || s.isOpening() {
		return false
	}
	if s.phase == sessionClosing || s.phase == sessionClosingReopen {
		s.phase = sessionClosingReopen
	} else {
		s.phase = sessionOpening
	}
	return true
}

// finishOpening transitions out of opening. When entered is true the provider
// open call ran and owns the resulting handle (clearing any prior closing
// guard); when entered is false a boundary check refused before Open ran, so
// any prior closing guard or handle state is restored untouched.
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
	switch s.phase {
	case sessionClosingReopen, sessionClosing:
		s.phase = sessionClosing
	default:
		if s.session != nil {
			s.phase = sessionReady
		} else {
			s.phase = sessionAbsent
		}
	}
}

func (s *actorSessionState) beginClosing() {
	if s.isOpening() {
		s.phase = sessionClosingReopen
		return
	}
	s.phase = sessionClosing
}

// detachSession clears the session handle after close completes or is
// abandoned, while keeping sessionClosing until a subsequent Open enters so
// in-flight steer/permission gates continue to treat the prior session as closed.
func (s *actorSessionState) detachSession() {
	s.session = nil
	if s.phase != sessionClosing && s.phase != sessionClosingReopen {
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
	mu                 sync.Mutex
	sessionState       actorSessionState
	completion         *routineCompletion // persisted before releasing a retained owner
	compacted          *pa.Message        // the agent's own compaction during the finishing turn
	working            bool
	cancel             context.CancelFunc
	turnID             string
	resetTurnID        string
	promptActivity     pa.Fence
	promptToolActivity pa.Fence
	limitClearedFence  pa.Fence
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
