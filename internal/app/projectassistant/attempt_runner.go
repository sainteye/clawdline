package projectassistant

import (
	"context"
	"sync"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type attemptPool interface {
	authorized(context.Context, pa.BotKey, pa.ProjectScope) error
	retain(*runtimeActor, error)
	kickLocked(*runtimeActor)
	closeSession(*runtimeActor, ProviderSession) error
	incoming(context.Context, *runtimeActor, ProtocolEvent) error
	unknownField() string
	actorRetained(*runtimeActor) bool
	setProcessOwned(*runtimeActor, bool)
}

type attemptSteerer interface {
	pullHookSteer(context.Context, *runtimeActor) ([]PromptRequest, error)
}

type attemptRooms interface {
	rooms() (RoomGate, RoomRepository, error)
	admitRoomTurn(context.Context, pa.RoomTicket) error
	finishRoomTurn(context.Context, pa.Bot, Mutation, string) error
}

type attemptRestart interface {
	restartQueueHead(context.Context, pa.BotKey, []pa.Turn) (*pa.Turn, bool, error)
	restartExchangeCurrent(context.Context, pa.Turn) (bool, error)
}

type attemptRoutines interface {
	routineRefusedBeforeSend(context.Context, pa.BotKey, pa.Turn, error) bool
	retryRoutineNotStartedLocked(context.Context, *runtimeActor, pa.Turn, error) (bool, error)
}

type attemptCollab interface {
	wakeBot(pa.BotKey)
	promoteExchangeReply(context.Context, pa.BotKey) error
	quotedCollaborationPrompt(context.Context, pa.Turn, *pa.Message) error
}

type attemptDecisions interface {
	forwardDecision(context.Context, pa.BotKey, pa.Turn, string) error
}

// attemptRunner owns turn execution, fallback/retry transitions, terminal
// commits, and unrecorded-start retry counts.
type attemptRunner struct {
	o         *RuntimeOptions
	pool      attemptPool
	steer     attemptSteerer
	rooms     attemptRooms
	restart   attemptRestart
	routines  attemptRoutines
	collab    attemptCollab
	decisions attemptDecisions

	// Leaf lock guarding startRetries; never held across callbacks.
	mu           sync.Mutex
	startRetries map[string]int
}

func (ar *attemptRunner) runOwnedTurn(ctx context.Context, a *runtimeActor, t pa.Turn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ar.pool.setProcessOwned(a, true)
	defer ar.pool.setProcessOwned(a, false)
	runCtx, end, err := ar.turnPromptContext(ctx, t)
	if err != nil {
		return err
	}
	defer end()
	return ar.execute(runCtx, a, t)
}

// nextQueuedTurnLocked selects runnable work. changed asks the worker to
// release the lock and read again after settling an interrupted turn.
func (ar *attemptRunner) nextQueuedTurnLocked(a *runtimeActor) (turn *pa.Turn, changed bool) {
	if err := ar.collab.promoteExchangeReply(a.lifetime, a.key); err != nil {
		return nil, false
	}
	pending, err := ar.o.Repository.PendingTurns(context.Background(), a.key)
	if err != nil || len(pending) == 0 || !backgroundSlotReady(a.lifetime, ar.o.Repository, a.key) {
		return nil, false
	}
	blocked := false
	var routineNotDue map[string]bool
	routineReady := func(t pa.Turn) bool {
		if t.RoutineRunID == "" {
			return true
		}
		if routineNotDue == nil {
			var ok bool
			if routineNotDue, ok = routineNotDueSet(ar.o.Repository, ar.o.Clock, a.key); !ok {
				return false
			}
		}
		return !routineNotDue[t.RoutineRunID]
	}
	for i := range pending {
		t := pending[i]
		if t.State == pa.TurnUnknown || t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission || t.Steering || a.steering[t.ID] {
			blocked = true
			break
		}
		if t.State != pa.TurnQueued && t.State != pa.TurnAccepted {
			continue
		}
		if pa.RestartRecoveryQueued(t) {
			turn = &t
			continue
		}
		if !routineReady(t) {
			continue
		}
		if turn == nil {
			turn = &t
			continue
		}
		if pa.RestartRecoveryQueued(*turn) {
			continue
		}
		if preferQueuedTurn(*turn, t) {
			turn = &t
		}
	}
	if blocked && a.lifetime.Err() == nil {
		resume, settled, err := ar.restart.restartQueueHead(a.lifetime, a.key, pending)
		if err == nil && settled {
			return nil, true
		}
		if err == nil && resume != nil {
			turn, blocked = resume, false
		}
	}
	if blocked || turn == nil || turn.QueueEditID != "" {
		return nil, false
	}
	return turn, false
}

func (ar *attemptRunner) turnPromptContext(lifetime context.Context, turn pa.Turn) (context.Context, context.CancelFunc, error) {
	timeout := ar.o.Limits.PromptTimeout
	if turn.RoutineRunID != "" {
		x, err := ar.o.Repository.Export(lifetime, turn.Fence.Key)
		if err != nil {
			return nil, nil, err
		}
		d, _, err := routineForTurn(x, turn)
		if err != nil {
			return nil, nil, err
		}
		if !d.FollowUp {
			timeout = time.Duration(d.TimeoutSeconds) * time.Second
		}
	} else if repo, ok := ar.o.Repository.(backgroundOwnership); ok && timeout > 0 {
		owner, err := repo.BackgroundOwner(lifetime, turn.Fence.Key)
		if err != nil {
			return nil, nil, err
		}
		if owner.BotID != "" {
			ctx, cancel := context.WithCancel(lifetime)
			return ctx, cancel, nil
		}
	}
	if timeout == 0 {
		ctx, cancel := context.WithCancel(lifetime)
		return ctx, cancel, nil
	}
	ctx, cancel := context.WithTimeout(lifetime, timeout)
	return ctx, cancel, nil
}

func (ar *attemptRunner) execute(ctx context.Context, a *runtimeActor, t pa.Turn) error {
	return ar.executeAttempt(ctx, a, t, nil)
}

// unqueueLocked is Codync's unqueue (host/src/agent/bot/steer.rs): stopping a
// turn that is still queued takes that one message back before it is sent,
// and leaves the running turn and the rest of the queue alone. The caller holds a.mu.
func (ar *attemptRunner) unqueueLocked(ctx context.Context, a *runtimeActor, bot pa.Bot, q StopRequest) (pa.Receipt, error) {
	pending, err := ar.o.Repository.PendingTurns(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	for _, t := range pending {
		if t.ID != q.TurnID {
			continue
		}
		if t.State != pa.TurnQueued || t.Steering || a.turnID == t.ID {
			break
		}
		if err = ar.finishLocked(ctx, a, t, pa.TurnCancelled, "", nil); err != nil {
			return pa.Receipt{}, err
		}
		if bot, err = ar.o.Repository.Bot(ctx, a.key); err != nil {
			return pa.Receipt{}, err
		}
		receipt, err := mutateBot(ctx, *ar.o, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: t.ID}})
		if t.QueueEditID != "" {
			ar.pool.kickLocked(a)
		}
		return receipt, err
	}
	return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "stop_turn")
}

// preferQueuedTurn reports whether candidate should run ahead of current.
func preferQueuedTurn(current, candidate pa.Turn) bool {
	if pa.IsWorkReminderTurn(current) && (pa.IsWorkResultTurn(candidate) || pa.DirectUserTurn(candidate)) {
		return true
	}
	return current.MainPeerRequest && pa.DirectUserTurn(candidate)
}
