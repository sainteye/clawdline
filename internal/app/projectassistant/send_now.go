package projectassistant

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// SteerNotSent proves the agent did not consume the input. A refusal can
// happen before the write or come from an adapter that rejected the request.
type SteerNotSent struct{ Err error }

func (e *SteerNotSent) Error() string { return e.Err.Error() }
func (e *SteerNotSent) Unwrap() error { return e.Err }

// SteerRefused marks err as proof the agent did not consume the input.
func SteerRefused(err error) error {
	if err == nil {
		return nil
	}
	return &SteerNotSent{Err: err}
}

// SteeringField identifies a Send now refusal specific to the agent.
const SteeringField = "steering"

// steeringSettlement keeps the original storage command after the native
// answer. A retry of this command never calls the agent.
type steeringSettlement struct {
	command              pa.Command
	start                *pa.Command
	project              pa.ProjectScope
	turnID, joinedTurnID string
	effect               pa.EffectState
	reason               pa.SteerFallback
	// lost: the agent may have consumed the input but its answer was lost.
	// The turn settles as unknown/steer_unknown and is never sent again.
	lost              bool
	parked, lostReply bool // steerCoordinator.mu; carried across worker release
}

type steerPool interface {
	acquire(pa.BotKey) (*runtimeActor, error)
	release(*runtimeActor)
	authorized(context.Context, pa.BotKey, pa.ProjectScope) error
	setProject(*runtimeActor, pa.ProjectScope)
	kickLocked(*runtimeActor)
	resumeParkedSteering([]parkedSteeringCandidate)
	stopPendingLocked(context.Context, *runtimeActor) error
}

type steerFinisher interface {
	finishLocked(context.Context, *runtimeActor, pa.Turn, pa.TurnState, string, error) error
}

type parkedSteeringCandidate struct {
	key     pa.BotKey
	project pa.ProjectScope
	pending *steeringSettlement
}

// steerCoordinator owns SendNow steering, hook soft-steering, steering
// settlement records, and the parked-settlement retry timer.
// Lock hierarchy: a.mu -> Engine.mu -> steerCoordinator.mu (pure leaf lock).
// NEVER hold steerCoordinator.mu while calling back into pool, finisher, or a.mu.
type steerCoordinator struct {
	o        *RuntimeOptions
	pool     steerPool
	finisher steerFinisher

	mu          sync.Mutex
	closed      bool
	settlements map[pa.BotKey]*steeringSettlement // survives actor release
	retry       *time.Timer                       // one wake timer for parked settlements
}

func (sc *steerCoordinator) pendingSettlement(key pa.BotKey) (*steeringSettlement, bool) {
	if sc == nil {
		return nil, false
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	pending := sc.settlements[key]
	if pending == nil {
		return nil, false
	}
	return pending, pending.lostReply
}

func (sc *steerCoordinator) settlementCount() int {
	if sc == nil {
		return 0
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return len(sc.settlements)
}

func (sc *steerCoordinator) close() {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.closed = true
	if sc.retry != nil {
		sc.retry.Stop()
		sc.retry = nil
	}
}

func (sc *steerCoordinator) claimParked(key pa.BotKey, pending *steeringSettlement) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.closed || sc.settlements[key] != pending || pending == nil || !pending.parked {
		return false
	}
	pending.parked = false
	return true
}

func (sc *steerCoordinator) armRetry() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.armRetryLocked()
}

func (sc *steerCoordinator) armRetryLocked() {
	if !sc.closed && sc.retry == nil {
		sc.retry = time.AfterFunc(steeringRetryDelay(*sc.o), sc.resumeParkedSteering)
	}
}

// A released actor can still have a confirmed native answer awaiting storage.
// Once the runtime is sealed, flush those answers before quiescing their queues.
func (sc *steerCoordinator) settleParkedForShutdown(ctx context.Context, project *pa.ProjectSelection) error {
	if sc == nil {
		return nil
	}
	sc.mu.Lock()
	var parked []*steeringSettlement
	for _, pending := range sc.settlements {
		if pending == nil {
			continue
		}
		if project != nil {
			if pending.project.MachineID == project.MachineID && pending.project.ProjectID == project.ProjectID {
				sc.mu.Unlock()
				return runtimeFailure(pa.OutcomeUnknown, "steering_settlement")
			}
			continue
		}
		parked = append(parked, pending)
	}
	sc.mu.Unlock()
	var err error
	for _, pending := range parked {
		a := &runtimeActor{key: pending.command.Key, steeringSettlement: pending}
		a.mu.Lock()
		err = errors.Join(err, sc.pool.stopPendingLocked(ctx, a))
		a.mu.Unlock()
		if ctx.Err() != nil {
			break
		}
	}
	return err
}

// checkQueueScope is the fence of an action on a turn already queued. Every
// turn start mints a new generation, so an exact generation would refuse a
// phone that read the queue one turn earlier; the queued turn's own id and
// state are the guard, and the fence only has to name this chat.
func checkQueueScope(got, current pa.Fence) error {
	if got.Key != current.Key || got.Project != current.Project || got.ConversationID != current.ConversationID {
		return runtimeFailure(pa.ScopeDenied, "fence")
	}
	return nil
}

// SendNow is Codync's steer (host/src/agent/bot/steer.rs): the queued
// message goes to the agent to join the turn it is running. While the agent
// answers, the worker does not start that message. If the agent takes it, the
// queued turn ends succeeded, joined to the running turn, with no reply of its
// own; if that turn had just ended, or the agent cannot take it, the message
// stays queued and runs in its turn.
func (r *Engine) SendNow(ctx context.Context, q SendNowRequest) (pa.Receipt, error) {
	return r.steer.SendNow(ctx, q)
}

func (sc *steerCoordinator) SendNow(ctx context.Context, q SendNowRequest) (pa.Receipt, error) {
	a, err := sc.pool.acquire(q.Command.Key)
	if err != nil {
		return pa.Receipt{}, notAdmitted(err)
	}
	defer sc.pool.release(a)
	a.mu.Lock()
	defer a.mu.Unlock()
	bot, err := sc.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = sc.pool.authorized(ctx, a.key, bot.Project); err != nil {
		return pa.Receipt{}, err
	}
	if receipt, e := replayCommand(ctx, sc.o.Repository, q.Command, pa.SendNowOperation); e != nil {
		return pa.Receipt{}, e
	} else if receipt != nil {
		if a.steeringSettlement != nil {
			sc.pool.setProject(a, bot.Project)
			sc.pool.kickLocked(a)
		}
		return *receipt, nil
	}
	c, err := sc.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = checkQueueScope(q.Fence, currentFence(bot, c)); err != nil {
		return pa.Receipt{}, err
	}
	if pending := a.steeringSettlement; pending != nil && pending.command.IdempotencyKey == q.Command.IdempotencyKey {
		if q.Command != pending.command || q.TurnID != pending.turnID {
			return pa.Receipt{}, runtimeFailure(pa.IdempotencyConflict, "command")
		}
		receipt, err := sc.settleSteeringLocked(ctx, a)
		if err == nil {
			sc.pool.setProject(a, bot.Project)
			sc.pool.kickLocked(a)
		}
		if err != nil || receipt.State != "" {
			return receipt, err
		}
		return pa.Receipt{}, runtimeFailure(pa.OutcomeUnknown, "steering_settlement")
	}
	t, err := sc.o.Repository.Turn(ctx, a.key, q.TurnID)
	if err != nil {
		return pa.Receipt{}, err
	}
	if t.ExchangeSupplement {
		return pa.Receipt{}, runtimeFailure(pa.ScopeDenied, "send_now_bot_supplement")
	}
	if a.turnID == t.ID || t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission {
		// The worker started it before the press arrived: it is running.
		return sc.acceptSendNowLocked(ctx, a.key, q.Command, t.ID)
	}
	if t.State != pa.TurnQueued || t.Steering || t.QueueEditID != "" || a.steering[t.ID] {
		return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "send_now_turn")
	}
	return sc.steerQueuedLocked(ctx, a, bot, c, q.Command, t, nil, nil)
}

// trySteerFollowUpLocked runs only after admitting a person's message, a
// work report or an explicit supplement to an existing Bot request. Its original receipt remains replayable; the turn records the
// steering result. A Bot steers unless the person chose to queue.
//
// A work report steers too (decided 2026-11-29 by the person, as an
// experiment): one reply can take several reports instead of one turn each.
// It keeps its own receipt key, so it is still told once; when the agent
// takes it, its queued turn ends joined, and when the reply has just ended it
// stays queued and runs in its own turn as before. A decision card asked in
// this chat steers as the person's reply too; a decision answering another
// Bot's exchange (DecisionExchangeID != "") and secret handoff replies still
// queue for their own turn so forwardDecision and secret handoff keep their
// standalone turn semantics. Clawdline's other notices, new Bot requests,
// rooms, compaction, handoffs and restart continuations always queue.
func (sc *steerCoordinator) trySteerFollowUpLocked(ctx context.Context, a *runtimeActor, bot pa.Bot, c pa.Conversation, t pa.Turn, m pa.Message, s Submission) {
	nonSteeringDecision := s.Decision != nil && (s.Decision.Kind != pa.DecisionOfferKind || t.DecisionExchangeID != "")
	if bot.ReplyInput.Effective() != pa.ReplyInputSteer || c.ActiveTurnID == "" || a.sessionState.handle() == nil ||
		!personMessage(s) && !workReport(s) && !t.ExchangeSupplement || s.Message.Handoff != nil || nonSteeringDecision || s.RestartSource != "" {
		return
	}
	// Admission is durable. Losing the caller no longer decides whether the
	// native write is confirmed, but live authority still gates that write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(capacity.MaximumBotAutoSteerMilliseconds)*time.Millisecond)
	defer cancel()
	bot, err := sc.o.Repository.Bot(ctx, a.key)
	if err != nil {
		logAutoSteerFailure(t.ID, err)
		return
	}
	if bot.ReplyInput.Effective() != pa.ReplyInputSteer {
		return
	}
	command := runtimeCommand(a.key, pa.SendNowOperation, "runtime-auto-steer-"+t.ID, s.Command)
	// Admission already succeeded. A pre-write refusal leaves the full message
	// queued with the reason. An ambiguous write is recorded on the turn and
	// never replayed.
	if _, err := sc.steerQueuedLocked(ctx, a, bot, c, command, t, &m, s.AuthorityCheck); err != nil {
		logAutoSteerFailure(t.ID, err)
	}
}

func logAutoSteerFailure(turnID string, err error) {
	// Native and repository errors may contain message content.
	log.Printf("project assistant: automatic steer failed; turn=%s code=%s error_type=%T", turnID, pa.Code(err), err)
}

// checkSteerTargetLocked validates whether queued turn t may join the currently
// running turn on actor a. A non-empty fallback with nil refusal means the
// message stays queued with that reason; a non-nil refusal rejects a manual
// press (or records fallback for an automatic follow-up).
func (sc *steerCoordinator) checkSteerTargetLocked(ctx context.Context, a *runtimeActor, c pa.Conversation, t pa.Turn) (pa.Turn, pa.SteerFallback, error, error) {
	running := a.turnID
	switch {
	case t.CharterEdit != nil || t.CharterFix != nil:
		// A full prompt loads the charter or workflow with its scope checks
		// and carries the report on a charter fix.
		return pa.Turn{}, pa.SteerFallbackScope, nil, nil
	case t.DecisionExchangeID != "":
		// A peer-exchange decision answer must finish its own turn so
		// forwardDecision delivers the reply to the requesting Bot.
		return pa.Turn{}, pa.SteerFallbackScope, nil, nil
	case a.pendingPermissions != 0:
		return pa.Turn{}, pa.SteerFallbackPermissionPending, nil, nil
	case running == "" || c.ActiveTurnID != running || a.sessionState.isClosing() || a.sessionState.isOpening() || a.stopped.Load():
		return pa.Turn{}, pa.SteerFallbackTurnEnded, nil, nil
	case len(a.steering) != 0 || a.steeringSettlement != nil:
		return pa.Turn{}, pa.SteerFallbackBusy, nil, nil
	}
	active, err := sc.o.Repository.Turn(ctx, a.key, running)
	if err != nil {
		return pa.Turn{}, "", nil, err
	}
	if pa.RestartReadOnlyTurn(active) {
		return pa.Turn{}, pa.SteerFallbackScope, runtimeFailure(pa.ReadOnly, "restart_continuation"), nil
	}
	switch {
	case active.State == pa.TurnWaitingPermission:
		return pa.Turn{}, pa.SteerFallbackPermissionPending, nil, nil
	case active.State != pa.TurnRunning:
		return pa.Turn{}, pa.SteerFallbackTurnEnded, nil, nil
	case t.ExchangeSupplement && (active.Origin != pa.BotRequestOrigin || active.ExchangeID != t.ExchangeID || t.Hops > active.Hops):
		return pa.Turn{}, pa.SteerFallbackScope, nil, nil
	case active.Origin == pa.CompactOrigin:
		return pa.Turn{}, pa.SteerFallbackScope, nil, nil
	case active.MainPeerRequest && !pa.DirectUserTurn(t) && !t.ExchangeSupplement:
		return pa.Turn{}, pa.SteerFallbackScope, nil, nil
	}
	isolatedRoutine, err := sc.activeTurnIsolatedRoutineLocked(ctx, a.key, active)
	if err != nil {
		return pa.Turn{}, "", nil, err
	}
	if isolatedRoutine {
		return pa.Turn{}, pa.SteerFallbackScope, nil, nil
	}
	// The agent belongs to the running chat. Do not inject input across the
	// boundaries the regular prompt and transcript paths enforce.
	if (t.Room == nil) != (active.Room == nil) || t.Room != nil && t.Room.Group != active.Room.Group ||
		active.Network != nil || t.Network != nil {
		return pa.Turn{}, pa.SteerFallbackScope, runtimeFailure(pa.ScopeDenied, "send_now_scope"), nil
	}
	return active, "", nil, nil
}

// activeTurnIsolatedRoutineLocked reports whether active is a routine running
// in an isolated SessionSlot separate from the main conversation. A follow-up
// routine shares the main session (SessionSlot == "") and can take steered
// chat follow-ups without losing them from the main session history.
func (sc *steerCoordinator) activeTurnIsolatedRoutineLocked(ctx context.Context, key pa.BotKey, active pa.Turn) (bool, error) {
	if active.RoutineRunID == "" {
		return false, nil
	}
	if active.Fence.BindingID == "" {
		return true, nil
	}
	binding, err := sc.o.Repository.Binding(ctx, key, active.Fence.BindingID)
	if err != nil {
		if pa.Code(err) == pa.NotFound {
			return true, nil
		}
		return false, err
	}
	return binding.SessionSlot != "", nil
}

func (sc *steerCoordinator) queuedMessageLocked(ctx context.Context, queued pa.Turn) (*pa.Message, error) {
	export, err := sc.o.Repository.Export(ctx, queued.Fence.Key)
	if err != nil {
		return nil, err
	}
	for i := range export.Messages {
		if export.Messages[i].ID == queued.MessageID {
			m := export.Messages[i]
			return &m, nil
		}
	}
	return nil, runtimeFailure(pa.NotFound, "send_now_message")
}

// isSecretHandoffReplyLocked reports whether msg replies to a persisted
// non-question decision offer (such as a secret handoff) that must keep its
// own standalone turn across all steering paths.
func (sc *steerCoordinator) isSecretHandoffReplyLocked(ctx context.Context, key pa.BotKey, msg *pa.Message) (bool, error) {
	if msg == nil || msg.DecisionReply == nil || msg.DecisionReply.OfferID == "" {
		return false, nil
	}
	offer, err := sc.o.Repository.Permission(ctx, key, msg.DecisionReply.OfferID)
	if err != nil {
		if pa.Code(err) == pa.NotFound {
			return true, nil
		}
		return false, err
	}
	return offer.Kind != pa.DecisionOfferKind, nil
}

func (sc *steerCoordinator) steerQueuedLocked(ctx context.Context, a *runtimeActor, bot pa.Bot, c pa.Conversation, command pa.Command, t pa.Turn, m *pa.Message, check func(context.Context) error) (pa.Receipt, error) {
	automatic := m != nil
	// staysQueued leaves the message for its own turn. An automatic
	// follow-up already has its send receipt and records why; a press records
	// why too and answers accepted so the console explains the queue state.
	staysQueued := func(reason pa.SteerFallback) (pa.Receipt, error) {
		if automatic {
			return pa.Receipt{}, sc.recordSteerFallbackLocked(ctx, a.key, command, t.ID, reason)
		}
		return sc.acceptSendNowFallbackLocked(ctx, a.key, command, t.ID, reason)
	}
	// refused is a press's typed refusal; the automatic follow-up has no one
	// to answer, so it records the reason and stays queued.
	refused := func(reason pa.SteerFallback, err error) (pa.Receipt, error) {
		if automatic {
			return pa.Receipt{}, sc.recordSteerFallbackLocked(ctx, a.key, command, t.ID, reason)
		}
		return pa.Receipt{}, err
	}
	active, fallback, targetRefusal, err := sc.checkSteerTargetLocked(ctx, a, c, t)
	if err != nil {
		return pa.Receipt{}, err
	}
	if targetRefusal != nil {
		return refused(fallback, targetRefusal)
	}
	if fallback != "" {
		return staysQueued(fallback)
	}
	msg := m
	if msg == nil {
		if msg, err = sc.queuedMessageLocked(ctx, t); err != nil {
			return pa.Receipt{}, err
		}
	}
	secretHandoff, err := sc.isSecretHandoffReplyLocked(ctx, a.key, msg)
	if err != nil {
		return pa.Receipt{}, err
	}
	if secretHandoff {
		return staysQueued(pa.SteerFallbackScope)
	}
	running := active.ID
	steerer, ok := a.sessionState.handle().(SteeringSession)
	if !ok || !steerer.SupportsSteering(false) {
		return refused(pa.SteerFallbackAgentUnsupported, runtimeFailure(pa.Unsupported, SteeringField))
	}
	input, err := sc.steeringInput(ctx, t, active, msg)
	if err != nil {
		return pa.Receipt{}, err
	}
	if len(input.Images) > 0 && !steerer.SupportsSteering(true) {
		return staysQueued(pa.SteerFallbackImagesUnsupported)
	}
	if check != nil {
		if err := check(ctx); err != nil {
			return pa.Receipt{}, err
		}
	}
	if hs, ok := a.sessionState.handle().(HookSteeringSession); ok && hs.UsesHookSteering() {
		if automatic {
			// Hook-backed soft steering claims the queued turn on the next
			// PreInvocation boundary without blocking submission. If the turn
			// finishes before another model invocation, the turn runs next.
			return pa.Receipt{}, nil
		}
		if a.requestedHookSteer == nil {
			a.requestedHookSteer = map[string]bool{}
		}
		a.requestedHookSteer[t.ID] = true
		return sc.acceptSendNowLocked(ctx, a.key, command, t.ID)
	}
	if !sc.reserveSteeringSettlement(a.key) {
		if automatic {
			return staysQueued(pa.SteerFallbackBusy)
		}
		return pa.Receipt{}, runtimeFailure(pa.CapacityFull, "steering_settlement")
	}
	t, attempt, err := sc.commitSteerStartLocked(ctx, a, bot, command, t)
	if err != nil {
		return pa.Receipt{}, err
	}
	if a.steering == nil {
		a.steering = map[string]bool{}
	}
	a.steering[t.ID] = true
	// Any native steer may have changed the input the active Agent saw.
	steered := a.steeredTurnID
	a.steeredTurnID = running
	outcome, steerErr := steerWhileUnlocked(ctx, a, steerer, input)
	delete(a.steering, t.ID)
	defer sc.pool.kickLocked(a)
	// The client may disconnect after the native reply. Finish settling the
	// durable intent on the existing cleanup budget.
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sc.o.Limits.CleanupTimeout)
	defer cancel()
	result := steeringSettlement{command: command, project: t.Fence.Project, turnID: t.ID, effect: pa.EffectAccepted}
	if steerErr == nil {
		steerErr = result.applyOutcome(outcome, running)
	}
	// Once the native call could have seen the input, a lost reply leaves
	// the durable intent behind. A later restart must not send it again.
	var notSent *SteerNotSent
	var refusal error
	if errors.As(steerErr, &notSent) {
		refusal, result.reason = steerRefusal(notSent.Err, len(input.Images) > 0, automatic)
		// A later manual press may use the original command. This failed
		// receipt identifies just the attempt that the agent refused.
		result = steeringRefusal(command, t, attempt, result.reason)
	} else if steerErr != nil {
		// Settled like every other answer: a failed write keeps the
		// settlement for the worker's retry and park, so storage recovering
		// later still releases the queue.
		result.lost = true
		sc.saveSteeringSettlement(a, result)
		_, err := sc.settleSteeringLocked(settleCtx, a)
		return pa.Receipt{}, errors.Join(steerErr, err)
	}
	if result.joinedTurnID == "" {
		a.steeredTurnID = steered
	}
	sc.saveSteeringSettlement(a, result)
	receipt, err := sc.settleSteeringLocked(settleCtx, a)
	if refusal != nil {
		if err != nil {
			return pa.Receipt{}, errors.Join(refusal, err)
		}
		if automatic {
			return pa.Receipt{}, nil
		}
		return pa.Receipt{}, refusal
	}
	if err == nil && receipt.State == "" {
		err = runtimeFailure(pa.OutcomeUnknown, "send_now_turn")
	}
	return receipt, err
}

func steeringRefusal(command pa.Command, t pa.Turn, attempt string, reason pa.SteerFallback) steeringSettlement {
	failed := runtimeCommand(t.Fence.Key, pa.SendNowOperation, "runtime-steer-refused", command)
	failed.IdempotencyKey += "-" + failed.ContentHash + "-" + attempt
	return steeringSettlement{command: failed, project: t.Fence.Project, turnID: t.ID, effect: pa.EffectFailed, reason: reason}
}

func (sc *steerCoordinator) reserveSteeringSettlement(key pa.BotKey) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if len(sc.settlements) >= capacity.MaximumBotSteerSettlements {
		return false
	}
	if sc.settlements == nil {
		sc.settlements = make(map[pa.BotKey]*steeringSettlement)
	}
	sc.settlements[key] = nil
	return true
}

func (sc *steerCoordinator) saveSteeringSettlement(a *runtimeActor, result steeringSettlement) {
	a.steeringSettlement = &result
	sc.mu.Lock()
	if sc.settlements == nil {
		sc.settlements = make(map[pa.BotKey]*steeringSettlement)
	}
	sc.settlements[a.key] = &result
	sc.mu.Unlock()
}

func (sc *steerCoordinator) clearSteeringSettlement(a *runtimeActor) {
	a.steeringSettlement = nil
	sc.mu.Lock()
	delete(sc.settlements, a.key)
	sc.mu.Unlock()
}

func (s *steeringSettlement) applyOutcome(outcome SteerOutcome, running string) error {
	switch outcome {
	case SteerJoined:
		s.joinedTurnID, s.effect = running, pa.EffectDelivered
	case SteerNext:
		s.reason = pa.SteerFallbackTurnEnded
	case SteerDeferred:
		s.reason = pa.SteerFallbackNotSent
	case SteerImagesUnsupported:
		s.reason = pa.SteerFallbackImagesUnsupported
	case SteerPermissionPending:
		s.reason = pa.SteerFallbackPermissionPending
	default:
		return runtimeFailure(pa.OutcomeUnknown, "steering_answer")
	}
	return nil
}

func steerRefusal(err error, images, automatic bool) (error, pa.SteerFallback) {
	reason := pa.SteerFallbackNotSent
	if pa.Code(err) == pa.Unsupported {
		err, reason = runtimeFailure(pa.Unsupported, SteeringField), pa.SteerFallbackAgentUnsupported
		if images {
			reason = pa.SteerFallbackImagesUnsupported
		}
	}
	if !automatic {
		reason = ""
	}
	return err, reason
}

// recordSteerFallbackLocked marks a message that never reached the agent
// with why it waits for its own turn. It writes nothing once the message
// left the queue. The caller holds a.mu.
func (sc *steerCoordinator) recordSteerFallbackLocked(ctx context.Context, key pa.BotKey, command pa.Command, turnID string, reason pa.SteerFallback) error {
	fallback := runtimeCommand(key, pa.SendNowOperation, "runtime-steer-fallback", command)
	fallback.IdempotencyKey += "-" + fallback.ContentHash
	for {
		bot, err := sc.o.Repository.Bot(ctx, key)
		if err != nil {
			return err
		}
		t, err := sc.o.Repository.Turn(ctx, key, turnID)
		if err != nil {
			return err
		}
		if t.State != pa.TurnQueued || t.Steering || t.SteerFallback == reason {
			return nil
		}
		if t, err = t.RecordSteerFallback(reason); err != nil {
			return err
		}
		_, err = mutateBot(ctx, *sc.o, bot, Mutation{Command: fallback, Turn: &t, Receipt: pa.Receipt{State: pa.EffectAccepted, ResourceID: t.ID},
			Events: []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t}}})
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			return err
		}
	}
}

func (sc *steerCoordinator) settleSteeringLocked(ctx context.Context, a *runtimeActor) (pa.Receipt, error) {
	var receipt pa.Receipt
	var err error
	for range capacity.MaximumBotSteerSettlementRetries {
		receipt, err = sc.settleSteeringOnceLocked(ctx, a)
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			break
		}
	}
	return receipt, err
}

func (sc *steerCoordinator) settleSteeringOnceLocked(ctx context.Context, a *runtimeActor) (pa.Receipt, error) {
	result := a.steeringSettlement
	if result == nil {
		return pa.Receipt{}, nil
	}
	if result.start != nil {
		prior, err := replayCommand(ctx, sc.o.Repository, *result.start, pa.SendNowOperation)
		if err != nil {
			return pa.Receipt{}, err
		}
		if prior == nil {
			sc.clearSteeringSettlement(a)
			return pa.Receipt{}, nil
		}
	}
	bot, err := sc.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	t, err := sc.o.Repository.Turn(ctx, a.key, result.turnID)
	if err != nil {
		return pa.Receipt{}, err
	}
	if t.State != pa.TurnQueued || !t.Steering {
		// A commit may have succeeded before its reply was lost.
		prior, err := replayCommand(ctx, sc.o.Repository, result.command, pa.SendNowOperation)
		if err != nil {
			return pa.Receipt{}, err
		}
		sc.clearSteeringSettlement(a)
		if prior != nil {
			return *prior, nil
		}
		return pa.Receipt{}, nil
	}
	if result.lost {
		if err := sc.finisher.finishLocked(ctx, a, t, pa.TurnUnknown, "", runtimeFailure(pa.ExecutionEffectUnknown, pa.SteerUnknownField)); err != nil {
			return pa.Receipt{}, err
		}
		sc.clearSteeringSettlement(a)
		return pa.Receipt{}, nil
	}
	if t, err = t.SettleSteer(result.joinedTurnID, result.reason); err != nil {
		return pa.Receipt{}, err
	}
	receipt, err := mutateBot(ctx, *sc.o, bot, Mutation{Command: result.command, Turn: &t, Receipt: pa.Receipt{State: result.effect, ResourceID: t.ID},
		Events: []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t}}})
	if err == nil {
		sc.clearSteeringSettlement(a)
	}
	return receipt, err
}

// Each pass is bounded. An exhausted worker parks the result so another
// pass can reconcile it without keeping the actor slot occupied.
func (sc *steerCoordinator) retrySteeringLocked(ctx context.Context, a *runtimeActor) error {
	if a.steeringSettlement == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(capacity.MaximumBotSteerSettlementMilliseconds)*time.Millisecond)
	defer cancel()
	var err error
	for attempt := range capacity.MaximumBotSteerSettlementRetries {
		if ctx.Err() != nil {
			break
		}
		if _, err = sc.settleSteeringOnceLocked(ctx, a); err == nil {
			return nil
		}
		if attempt+1 < capacity.MaximumBotSteerSettlementRetries {
			a.mu.Unlock()
			waitForSteeringRetry(ctx, *sc.o)
			a.mu.Lock()
		}
	}
	if a.steeringSettlement == nil {
		return nil
	}
	return errors.Join(runtimeFailure(pa.OutcomeUnknown, "steering_settlement"), err, ctx.Err())
}

func steeringRetryDelay(o RuntimeOptions) time.Duration {
	if delay := o.Limits.CleanupRetryDelay; delay > 0 {
		return delay
	}
	return time.Duration(capacity.MaximumBotCleanupFirstRetryMilliseconds) * time.Millisecond
}

func waitForSteeringRetry(ctx context.Context, o RuntimeOptions) {
	timer := time.NewTimer(steeringRetryDelay(o))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// A parked result keeps its settlement reservation. The runtime timer only
// starts a worker when an actor is available.
func (sc *steerCoordinator) parkSteeringLocked(a *runtimeActor) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	a.steeringSettlement.parked = true
	a.steeringSettlement.lostReply = a.lostReply
	sc.armRetryLocked()
}

func (sc *steerCoordinator) resumeParkedSteering() {
	sc.mu.Lock()
	sc.retry = nil
	if sc.closed {
		sc.mu.Unlock()
		return
	}
	var candidates []parkedSteeringCandidate
	for key, pending := range sc.settlements {
		if pending != nil && pending.parked {
			candidates = append(candidates, parkedSteeringCandidate{key: key, project: pending.project, pending: pending})
		}
	}
	sc.mu.Unlock()
	if len(candidates) > 0 {
		sc.pool.resumeParkedSteering(candidates)
	}
}

// Turn and tool events also take a.mu. Wait for the receipt without
// that lock, while the durable steering fact keeps the worker off this input.
func steerWhileUnlocked(ctx context.Context, a *runtimeActor, session SteeringSession, input PromptRequest) (SteerOutcome, error) {
	a.mu.Unlock()
	defer a.mu.Lock()
	answerCtx, cancel := context.WithTimeout(ctx, time.Duration(capacity.MaximumBotSteerAnswerMilliseconds)*time.Millisecond)
	defer cancel()
	return session.Steer(answerCtx, input)
}

func (sc *steerCoordinator) steeringInput(ctx context.Context, queued, active pa.Turn, message *pa.Message) (PromptRequest, error) {
	var export Export
	if message == nil || message.QuoteMessageID != "" {
		var err error
		export, err = sc.o.Repository.Export(ctx, queued.Fence.Key)
		if err != nil {
			return PromptRequest{}, err
		}
	}
	if message == nil {
		for _, m := range export.Messages {
			if m.ID == queued.MessageID {
				message = &m
				break
			}
		}
	}
	if message == nil {
		return PromptRequest{}, runtimeFailure(pa.NotFound, "send_now_message")
	}
	images, err := promptImages(sc.o.Attachments, queued.Fence.Key, message.Attachments)
	if err != nil {
		return PromptRequest{}, err
	}
	files, err := promptFiles(ctx, sc.o.Inputs, message)
	if err != nil {
		return PromptRequest{}, err
	}
	input := PromptRequest{Turn: active, Text: exchangeSupplementText(*message), Images: images, Files: files, ReplyLanguage: replyLanguage(*sc.o)}
	if message.QuoteMessageID != "" {
		memory, err := sc.o.Memory.Current(ctx, queued.Fence.Key)
		if err != nil {
			return PromptRequest{}, err
		}
		reviewKey := reviewQuoteKey(export, queued)
		if reviewKey != "" && active.MemoryRevision < memory.ForgottenThrough {
			// Leave the review queued for a filtered session.
			return PromptRequest{}, runtimeFailure(pa.ContextStale, "work_completion_session")
		}
		input.Quote, err = resolveInputQuote(export, message.QuoteMessageID, active.Fence, memory, reviewKey)
		if err != nil {
			return PromptRequest{}, err
		}
	}
	return input, nil
}

// acceptSendNowLocked answers a Send now whose message needs no steer, as
// the agent's promptRequired is answered: it stays queued and runs in its
// turn, or it is already running. The caller holds a.mu.
func (sc *steerCoordinator) acceptSendNowLocked(ctx context.Context, key pa.BotKey, command pa.Command, turnID string) (pa.Receipt, error) {
	return sc.acceptSendNowFallbackLocked(ctx, key, command, turnID, "")
}

// acceptSendNowFallbackLocked answers a manual Send now whose turn stays
// queued and persists the fallback reason on the turn so the console can
// explain why it remained queued. The caller holds a.mu.
func (sc *steerCoordinator) acceptSendNowFallbackLocked(ctx context.Context, key pa.BotKey, command pa.Command, turnID string, reason pa.SteerFallback) (pa.Receipt, error) {
	for {
		bot, err := sc.o.Repository.Bot(ctx, key)
		if err != nil {
			return pa.Receipt{}, err
		}
		m := Mutation{Command: command, Receipt: pa.Receipt{State: pa.EffectAccepted, ResourceID: turnID}}
		if reason != "" {
			t, err := sc.o.Repository.Turn(ctx, key, turnID)
			if err != nil {
				return pa.Receipt{}, err
			}
			if t.State == pa.TurnQueued && !t.Steering && t.SteerFallback != reason {
				if t, err = t.RecordSteerFallback(reason); err != nil {
					return pa.Receipt{}, err
				}
				m.Turn = &t
				m.Events = []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t}}
			}
		}
		receipt, err := mutateBot(ctx, *sc.o, bot, m)
		if !collaborationAggregateConflict(err) || ctx.Err() != nil {
			return receipt, err
		}
	}
}

// personMessage is the person's own input in their chat, checked against
// their current grant. A host notice, room, network or compaction turn is not.
func personMessage(s Submission) bool {
	return s.AuthorityCheck != nil && !s.Notice && s.Room == nil && s.Network == nil && !s.Compact && !s.LeadCall
}

// workReport is the review notice of dispatched work (WakeWorkCompletion).
func workReport(s Submission) bool {
	return s.AuthorityCheck != nil && s.Notice && s.Room == nil && s.Network == nil && !s.Compact && !s.LeadCall &&
		strings.HasPrefix(s.Command.IdempotencyKey, pa.WorkCompletionPrefix)
}

// commitSteerStartLocked makes the steer durable before any native call:
// the queued turn is marked steering under this attempt's own receipt. A
// lost commit response settles just this attempt as not sent. The caller
// holds a.mu and has reserved a settlement slot.
func (sc *steerCoordinator) commitSteerStartLocked(ctx context.Context, a *runtimeActor, bot pa.Bot, command pa.Command, t pa.Turn) (pa.Turn, string, error) {
	t, err := t.StartSteer()
	if err != nil {
		sc.clearSteeringSettlement(a)
		return t, "", err
	}
	started := runtimeCommand(a.key, pa.SendNowOperation, "runtime-steer-start", command)
	// A refused steer leaves no receipt under the person's command, so the
	// same press can come again; each attempt's own records are its own.
	attempt := sc.o.ID()
	started.IdempotencyKey += "-" + started.ContentHash + "-" + attempt
	if _, err := mutateBot(ctx, *sc.o, bot, Mutation{Command: started, Turn: &t,
		Receipt: pa.Receipt{State: pa.EffectExecuting, ResourceID: t.ID},
		Events:  []pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t}}}); err != nil {
		// A lost commit response can leave a steering flag even though the
		// native request was never attempted. Clear only this attempt's intent.
		result := steeringRefusal(command, t, attempt, pa.SteerFallbackNotSent)
		result.start = &started
		sc.saveSteeringSettlement(a, result)
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sc.o.Limits.CleanupTimeout)
		_, settleErr := sc.settleSteeringLocked(settleCtx, a)
		cancel()
		sc.pool.kickLocked(a)
		return t, "", errors.Join(err, settleErr)
	}
	return t, attempt, nil
}
