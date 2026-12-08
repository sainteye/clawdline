package projectassistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// CharterSource is the team charter a runtime delivers. Current answers
// version 0 when the Project has none.
// CharterCheckRecorder, when a CharterSource also implements it, notes that a
// sent prompt asked the Bot to compare a charter version with its own
// sentences, which the charter page counts and which supersedes the Bot's
// older open reports.
type CharterCheckRecorder interface {
	CharterChecked(ctx context.Context, bot pa.Bot, turnID string, version int64) error
}

type CharterSource interface {
	// CurrentCharter is a Project's charter text as the person wrote it,
	// for a lead proposing a change against its current version.
	CurrentCharter(context.Context, pa.ProjectScope) (version int64, text string, err error)
	// DeliveredCharter is what one Bot hears of its Project's charter: the
	// text with the playbooks assigned to it, and the version at which that
	// last changed for this Bot. A prompt compares that version with the one
	// its session last heard.
	DeliveredCharter(context.Context, pa.Bot) (version int64, text string, err error)
	CharterDelivered(ctx context.Context, bot pa.Bot, turnID string, version int64) error
}

// CharterWorkflowSource is a CharterSource that also reads a Project's
// current workflow, as JSON, for a change request aimed at the workflow.
type CharterWorkflowSource interface {
	CurrentCharterWorkflow(context.Context, pa.ProjectScope) (version int64, workflowJSON string, err error)
}

// AttachmentReader returns the bytes stored for one attachment of a Bot.
type AttachmentReader interface {
	Read(key pa.BotKey, a pa.Attachment) ([]byte, error)
}

type Engine struct {
	o         RuntimeOptions
	startedAt time.Time
	mu        sync.Mutex
	actors    map[pa.BotKey]*runtimeActor
	disabled  map[pa.ProjectSelection]bool
	closed    bool
	// restarting marks the daemon's own shutdown (CloseForRestart).
	restarting          bool
	changed             chan struct{}
	pendingWakes        map[pa.BotKey]struct{}            // committed collaboration work, never native retry
	waking              bool                              // Engine.mu: one waiter for actor capacity per runtime
	steeringSettlements map[pa.BotKey]*steeringSettlement // Engine.mu; survives actor release
	steeringRetry       *time.Timer                       // Engine.mu; one wake timer for parked settlements
	startRetries        map[string]int                    // Engine.mu; unrecorded start retries by turn
}

var _ Runtime = (*Engine)(nil)

func (r *Engine) Usage() RuntimeUsage {
	r.mu.Lock()
	usage := RuntimeUsage{ActiveActors: len(r.actors), SteeringSettlements: len(r.steeringSettlements), Known: true}
	var actors []*runtimeActor
	for _, a := range r.actors {
		if a.owner.processOwned {
			usage.Processes++
		}
		if a.owner.isRetained() {
			usage.Known = false
		}
		a.owner.acquireUser()
		actors = append(actors, a)
	}
	r.mu.Unlock()
	for _, a := range actors {
		if a.mu.TryLock() {
			if a.sessionState.isOpening() {
				usage.Known = false
			}
			if sess := a.sessionState.handle(); sess != nil {
				if s, ok := sess.(interface{ Usage() SessionUsage }); ok {
					reading := s.Usage()
					reading.PendingPermissions = max(reading.PendingPermissions, a.pendingPermissions)
					usage.Sessions = append(usage.Sessions, reading)
				} else {
					usage.Known = false
				}
			}
			a.mu.Unlock()
		} else {
			usage.Known = false
		}
		r.release(a)
	}
	return usage
}

func runtimeFailure(code pa.ErrorCode, field string) error {
	return &pa.Failure{Code: code, Field: field}
}

// notAdmitted describes an acquire refusal of a new message. acquire only
// inspects the in-memory owner, so nothing was accepted, executed or
// delivered: the message has no receipt and sending it again is safe. A
// previous turn whose Agent process could not be confirmed stopped keeps its
// owner (and its own unknown outcome); that uncertainty belongs to that turn,
// not to this message, which is refused as busy with the same field.
func notAdmitted(err error) error {
	var refusal *pa.Failure
	if errors.As(err, &refusal) && refusal.Code == pa.ExecutionEffectUnknown && refusal.Field == "owned_cleanup" {
		return runtimeFailure(pa.CapacityFull, "owned_cleanup")
	}
	return err
}

func NewRuntime(o RuntimeOptions) (*Engine, error) {
	if o.Repository == nil || o.Memory == nil || o.WorkBridge == nil || o.ProjectResolver == nil || o.Provider == nil || o.Clock == nil || o.ID == nil || o.Authorize == nil || o.Limits.MaxBots < 1 || o.Limits.PromptTimeout < 0 || o.Limits.CleanupTimeout <= 0 {
		return nil, runtimeFailure(pa.Invalid, "runtime_options")
	}
	return &Engine{o: o, startedAt: o.Clock(), actors: make(map[pa.BotKey]*runtimeActor), disabled: make(map[pa.ProjectSelection]bool), changed: make(chan struct{})}, nil
}

func (r *Engine) acquire(key pa.BotKey) (*runtimeActor, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, runtimeFailure(pa.Disabled, "runtime")
	}
	a := r.actors[key]
	// A new message re-checks a retained cleanup once instead of repeating
	// the old answer: the same verified retryCleanup the retry loop uses,
	// which releases the owner only when Close confirms cleanup. When another
	// owner holds the actor, the message is refused as before.
	if a != nil && a.owner.isRetained() && a.owner.users == 0 {
		a.owner.acquireUser()
		r.mu.Unlock()
		retryCleanup(r, a)
		r.mu.Lock()
		if r.closed {
			return nil, runtimeFailure(pa.Disabled, "runtime")
		}
		a = r.actors[key]
	}
	if a != nil && a.owner.isRetained() {
		return nil, runtimeFailure(pa.ExecutionEffectUnknown, "owned_cleanup")
	}
	if a != nil && a.maintenance {
		return nil, runtimeFailure(pa.CapacityFull, "native_maintenance_busy")
	}
	if a == nil {
		if len(r.actors) >= r.o.Limits.MaxBots {
			return nil, runtimeFailure(pa.CapacityFull, "active_bots")
		}
		a = r.newActorLocked(key)
	}
	a.owner.acquireUser()
	return a, nil
}

func (r *Engine) newActorLocked(key pa.BotKey) *runtimeActor {
	lifetime, stop := context.WithCancel(context.Background())
	pending := r.steeringSettlements[key]
	a := &runtimeActor{key: key, lifetime: lifetime, stop: stop, steeringSettlement: pending}
	if pending != nil {
		a.lostReply = pending.lostReply
	}
	r.actors[key] = a
	return a
}

func (r *Engine) release(a *runtimeActor) {
	r.mu.Lock()
	a.owner.releaseUser()
	var startGen uint64
	if a.owner.canEvict() {
		a.stop()
		delete(r.actors, a.key)
	} else if !r.closed {
		startGen = a.owner.takePendingRetry()
	}
	r.notifyLocked()
	r.mu.Unlock()
	if startGen != 0 {
		go retryRetained(r, a, startGen)
	}
}

func (r *Engine) authorized(ctx context.Context, key pa.BotKey, project pa.ProjectScope) error {
	r.mu.Lock()
	disabled := r.closed || r.disabled[pa.ProjectSelection{MachineID: project.MachineID, ProjectID: project.ProjectID}]
	r.mu.Unlock()
	if disabled {
		return runtimeFailure(pa.Disabled, "project")
	}
	f, s, err := r.o.Authorize(ctx, key)
	if err != nil {
		return err
	}
	if err = f.CheckWrite(); err != nil {
		return err
	}
	if s.MachineID != key.MachineID {
		return runtimeFailure(pa.ScopeDenied, "source")
	}
	return pa.CheckSource(s, true)
}

func currentFence(bot pa.Bot, c pa.Conversation) pa.Fence {
	return pa.Fence{Key: bot.Key, Project: bot.Project, ConversationID: c.ID, BindingID: c.BindingID, Generation: c.Generation}
}

func (r *Engine) replay(ctx context.Context, c pa.Command, op pa.Operation) (*pa.Receipt, error) {
	if c.Operation != op {
		return nil, runtimeFailure(pa.Invalid, "operation")
	}
	x, err := r.o.Repository.Receipt(ctx, c)
	if err != nil {
		return nil, err
	}
	_, err = pa.DecideReplay(c, x)
	return x, err
}

func (r *Engine) command(key pa.BotKey, op pa.Operation, id string, payload any) pa.Command {
	return runtimeCommand(key, op, id, payload)
}

func runtimeCommand(key pa.BotKey, op pa.Operation, id string, payload any) pa.Command {
	b, _ := json.Marshal(payload)
	h := sha256.Sum256(b)
	return pa.Command{Key: key, Operation: op, IdempotencyKey: id, ContentHash: hex.EncodeToString(h[:])}
}

// mutate increments the aggregate version once. Repository.Commit owns all
// atomic facts/receipt/event allocation; no external IO runs inside its tx.
func (r *Engine) mutate(ctx context.Context, bot pa.Bot, m Mutation) (pa.Receipt, error) {
	prepared, err := prepareMutation(ctx, r, bot, m)
	if err != nil {
		return pa.Receipt{}, err
	}
	return r.o.Repository.Commit(ctx, prepared)
}

func prepareMutation(ctx context.Context, r *Engine, bot pa.Bot, m Mutation) (Mutation, error) {
	if len(m.Messages) > 0 {
		if m.Conversation == nil {
			c, err := r.o.Repository.Conversation(ctx, bot.Key, bot.ConversationID)
			if err != nil {
				return Mutation{}, err
			}
			m.Conversation = &c
		}
		for i := range m.Messages {
			if m.Messages[i].Seq == 0 {
				m.Conversation.LastMessageSeq++
				m.Messages[i].Seq = m.Conversation.LastMessageSeq
			}
			for j := range m.Events {
				if m.Events[j].Message != nil && m.Events[j].Message.ID == m.Messages[i].ID {
					msg := m.Messages[i]
					m.Events[j].Message = &msg
				}
			}
		}
	}
	m.ExpectedVersion = bot.Version
	bot.Version++
	bot.UpdatedAt = r.o.Clock()
	m.Bot = &bot
	if m.Receipt.ID == "" {
		m.Receipt.ID = r.o.ID()
	}
	m.Receipt.Command = m.Command
	for i := range m.Events {
		m.Events[i].Version = pa.ContractVersion
		m.Events[i].ID = r.o.ID()
		m.Events[i].At = r.o.Clock()
	}
	return m, nil
}

func checkPlainMessageFence(ctx context.Context, r *Engine, submission Submission, current pa.Fence) error {
	m := submission.Message
	plainText := submission.SessionRelay || (!submission.Notice && submission.AuthorityCheck != nil)
	if !plainText || submission.Network != nil || submission.Room != nil ||
		m.Handoff != nil || len(m.Attachments) > 0 || len(m.UploadIDs) > 0 {
		return pa.CheckSendFence(m.Fence, current)
	}
	got := m.Fence
	if got.Key != current.Key || got.Project != current.Project || got.ConversationID != current.ConversationID {
		return runtimeFailure(pa.ScopeDenied, "fence")
	}
	if got.Generation == 0 && got.BindingID == "" {
		return nil
	}
	if got.Generation < 1 || got.Generation >= current.Generation || got.BindingID == "" {
		return runtimeFailure(pa.StaleGeneration, "fence")
	}
	binding, err := r.o.Repository.Binding(ctx, got.Key, got.BindingID)
	if err != nil && pa.Code(err) != pa.NotFound {
		return err
	}
	if binding.Fence != got || binding.Revoked {
		return runtimeFailure(pa.StaleGeneration, "fence")
	}
	return nil
}

// Recover normalizes interrupted durable work before waking the queue.
func (r *Engine) Recover(ctx context.Context, key pa.BotKey) error {
	if err := recover(ctx, r, key); err != nil {
		return err
	}
	if err := r.ResumeInterrupted(ctx, key); err != nil {
		return err
	}
	wakeBot(r, key)
	return nil
}

func recover(ctx context.Context, r *Engine, key pa.BotKey) error {
	// Reply delivery must wake the sender after releasing the recipient lock.
	var ended []pa.Turn
	defer func() {
		for _, t := range ended {
			wakeExchangeReply(r, t)
		}
	}()
	a, err := r.acquire(key)
	if err != nil {
		return err
	}
	defer r.release(a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.working && a.turnID != "" {
		return nil
	}
	if _, err := settleSteeringLocked(ctx, r, a); err != nil {
		return err
	}
	pending, err := r.o.Repository.PendingTurns(ctx, key)
	if err != nil {
		return err
	}
	for _, t := range pending {
		if recovered, e := requeueInterruptedTurnLocked(ctx, r, a, t); e != nil {
			return e
		} else if recovered || pa.RestartRecoveryQueued(t) {
			continue
		}
		if t.ExchangeSupplement && pa.QueuedChatRestartWork(t) {
			continue
		}
		if t.Origin == pa.BotRequestOrigin && t.StartedAt == nil && (t.State == pa.TurnQueued || t.State == pa.TurnAccepted) {
			if p, ok := r.o.Repository.(CollaborationRepository); ok {
				if x, e := p.Exchange(ctx, key, t.ExchangeID); e == nil && unstartedExchangeRequest(x, key, t) {
					continue
				}
			}
		}
		if unstartedExchangeReply(t) {
			continue
		}
		if pa.IsLeadCallTurn(t) || pa.IsPeerRequest(t.Origin) {
			state := pa.TurnCancelled
			if t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission {
				state = pa.TurnUnknown
			}
			if t.State != pa.TurnUnknown {
				if err = finishLocked(ctx, r, a, t, state, "", runtimeFailure(pa.ExecutionEffectUnknown, "restart")); err != nil {
					return err
				}
				ended = append(ended, t)
			}
			continue
		}
		if t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission || t.Steering {
			if err = finishLocked(ctx, r, a, t, pa.TurnUnknown, "", runtimeFailure(pa.ExecutionEffectUnknown, "restart")); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Engine) work(a *runtimeActor) {
	defer r.release(a)
	for {
		a.mu.Lock()
		if a.lifetime.Err() != nil {
			ctx, cancel := context.WithTimeout(context.Background(), r.o.Limits.CleanupTimeout)
			err := stopPendingLocked(ctx, r, a)
			cancel()
			if err != nil && a.steeringSettlement == nil {
				r.retain(a, err)
			}
			a.working = false
			a.mu.Unlock()
			return
		}
		if err := retrySteeringLocked(a.lifetime, r, a); err != nil {
			if a.lifetime.Err() != nil {
				a.mu.Unlock()
				continue
			}
			parkSteeringLocked(r, a)
			a.working = false
			a.mu.Unlock()
			return
		}
		if a.lostReply {
			ctx, cancel := context.WithTimeout(a.lifetime, r.o.Limits.CleanupTimeout)
			lost, _ := reconcileLostWorkerLocked(ctx, r, a)
			cancel()
			a.lostReply = false
			a.working = false
			a.mu.Unlock()
			for _, t := range lost {
				wakeExchangeReply(r, t)
			}
			return
		}
		turn, changed := nextQueuedTurnLocked(r, a)
		if changed {
			a.mu.Unlock()
			continue
		}
		if turn == nil {
			a.working = false
			a.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(a.lifetime)
		a.cancel = cancel
		a.turnID = turn.ID
		a.pendingPermissions = 0
		a.stopped.Store(false)
		a.mu.Unlock()
		err := runOwnedTurn(ctx, r, a, *turn)
		cancel()
		wakeExchangeReply(r, *turn)
		a.mu.Lock()
		a.cancel = nil
		if a.handoffAuthority.TurnID == turn.ID {
			a.handoffAuthority = handoffInputAuthority{}
		}
		a.turnID = ""
		if err != nil && a.completion == nil && !errors.Is(err, errPeerRequestYield) {
			latest, e := r.o.Repository.Turn(context.Background(), a.key, turn.ID)
			preserve := e == nil && preserveDuringRestartLocked(r, a, latest)
			if e == nil && keptForRetryLocked(r, a, latest, err) {
				a.working = false
				a.mu.Unlock()
				return
			}
			if e == nil && !preserve && (latest.State == pa.TurnRunning || latest.State == pa.TurnWaitingPermission || latest.State == pa.TurnQueued) {
				state, cause := classifyTurnFailure(a, latest, err)
				if e = finishLocked(context.Background(), r, a, latest, state, "", cause); e != nil {
					settling := a.steeringSettlement != nil
					a.lostReply = settling
					a.working = settling
					a.mu.Unlock()
					if settling {
						continue
					}
					return
				}
			}
		}
		a.mu.Unlock()
		wakeExchangeReply(r, *turn)
		a.mu.Lock()
		r.mu.Lock()
		retained := a.owner.isRetained()
		r.mu.Unlock()
		if retained {
			a.working = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
	}
}

func classifyTurnFailure(a *runtimeActor, latest pa.Turn, err error) (pa.TurnState, error) {
	state := pa.TurnUnknown
	if latest.State == pa.TurnQueued && !pa.RestartRecoveryQueued(latest) {
		state = pa.TurnFailed
		if a.lifetime.Err() != nil {
			state = pa.TurnCancelled
		}
	}
	if latest.State == pa.TurnRunning && pa.SafeAttemptClosed(latest) && latest.Attempts[len(latest.Attempts)-1].SendReturned {
		state = pa.TurnFailed
	}
	var openNotStarted *OpenNotStarted
	if latest.State == pa.TurnRunning && (pa.Code(err) == pa.AuthRejected || pa.Code(err) == pa.AuthRequired) && errors.As(err, &openNotStarted) {
		state = pa.TurnFailed
	}
	var notStarted *routineNotStarted
	if latest.RoutineRunID != "" && errors.As(err, &notStarted) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		state = pa.TurnFailed
	}
	if state == pa.TurnUnknown && latest.RestartAttempts > 0 && !a.stopped.Load() {
		err = runtimeFailure(pa.ExecutionEffectUnknown, RestartField)
	}
	return state, err
}

func runOwnedTurn(ctx context.Context, r *Engine, a *runtimeActor, t pa.Turn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	a.owner.markProcessOwned()
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		a.owner.clearProcessOwnedIfUnretained()
		r.mu.Unlock()
	}()
	runCtx, end, err := turnPromptContext(ctx, r, t)
	if err != nil {
		return err
	}
	defer end()
	return execute(runCtx, r, a, t)
}

// nextQueuedTurnLocked selects runnable work. changed asks the worker to
// release the lock and read again after settling an interrupted turn.
func nextQueuedTurnLocked(r *Engine, a *runtimeActor) (turn *pa.Turn, changed bool) {
	if err := promoteExchangeReply(a.lifetime, r, a.key); err != nil {
		return nil, false
	}
	pending, err := r.o.Repository.PendingTurns(context.Background(), a.key)
	if err != nil || len(pending) == 0 || !backgroundSlotReady(a.lifetime, r, a.key) {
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
			if routineNotDue, ok = routineNotDueSet(r, a.key); !ok {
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
		resume, settled, err := restartQueueHead(a.lifetime, r, a.key, pending)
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

func turnPromptContext(lifetime context.Context, r *Engine, turn pa.Turn) (context.Context, context.CancelFunc, error) {
	timeout := r.o.Limits.PromptTimeout
	if turn.RoutineRunID != "" {
		x, err := r.o.Repository.Export(lifetime, turn.Fence.Key)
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
	} else if repo, ok := r.o.Repository.(backgroundOwnership); ok && timeout > 0 {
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

func execute(ctx context.Context, r *Engine, a *runtimeActor, t pa.Turn) error {
	return executeAttempt(ctx, r, a, t, nil)
}

func (r *Engine) Stop(ctx context.Context, q StopRequest) (receipt pa.Receipt, err error) {
	if q.ReleaseUnconfirmed {
		return r.ReleaseUnconfirmed(ctx, q)
	}
	defer func() {
		if err == nil {
			err = discardTakenBackInputs(ctx, r, q, receipt)
		}
	}()
	a, err := r.acquire(q.Command.Key)
	if err != nil {
		return pa.Receipt{}, err
	}
	defer r.release(a)
	a.mu.Lock()
	defer a.mu.Unlock()
	bot, err := r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = r.authorized(ctx, a.key, bot.Project); err != nil && !errors.Is(err, context.Canceled) {
		return pa.Receipt{}, err
	}
	if receipt, e := r.replay(ctx, q.Command, pa.StopOperation); e != nil {
		return pa.Receipt{}, e
	} else if receipt != nil {
		return *receipt, nil
	}
	c, err := r.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = pa.CheckFence(q.Fence, currentFence(bot, c)); err != nil {
		return pa.Receipt{}, err
	}
	if q.TurnID != "" && c.ActiveTurnID != q.TurnID {
		return unqueueLocked(ctx, r, a, bot, q)
	}
	a.stopped.Store(true)
	if a.cancel != nil {
		a.cancel()
	}
	if _, err = settleSteeringLocked(ctx, r, a); err != nil {
		return pa.Receipt{}, err
	}
	pending, err := r.o.Repository.PendingTurns(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	for _, t := range pending {
		if t.State == pa.TurnUnknown || keepsAfterOwnChatStop(t, a.turnID) {
			continue
		}
		state := pa.TurnCancelled
		if t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission || t.Steering {
			state = pa.TurnUnknown
		}
		if err = finishLocked(ctx, r, a, t, state, "", runtimeFailure(pa.ExecutionEffectUnknown, "stopped")); err != nil {
			return pa.Receipt{}, err
		}
	}
	if err = cancelDueFollowUpsLocked(ctx, r, a); err != nil {
		return pa.Receipt{}, err
	}
	bot, err = r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	state := pa.EffectDelivered
	if a.turnID != "" {
		state = pa.EffectAccepted
	}
	receipt, err = r.mutate(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: state, ResourceID: q.TurnID}})
	if sess := a.sessionState.handle(); sess != nil {
		_ = sess.Cancel(ctx)
	}
	return receipt, err
}

// unqueueLocked is Codync's unqueue (host/src/agent/bot/steer.rs): stopping a
// turn that is still queued takes that one message back before it is sent,
// and leaves the running turn and the rest of the queue alone. The caller holds a.mu.
func unqueueLocked(ctx context.Context, r *Engine, a *runtimeActor, bot pa.Bot, q StopRequest) (pa.Receipt, error) {
	pending, err := r.o.Repository.PendingTurns(ctx, a.key)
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
		if err = finishLocked(ctx, r, a, t, pa.TurnCancelled, "", nil); err != nil {
			return pa.Receipt{}, err
		}
		if bot, err = r.o.Repository.Bot(ctx, a.key); err != nil {
			return pa.Receipt{}, err
		}
		receipt, err := r.mutate(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: t.ID}})
		if t.QueueEditID != "" {
			kickLocked(r, a)
		}
		return receipt, err
	}
	return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "stop_turn")
}

func (r *Engine) Disable(ctx context.Context, project pa.ProjectSelection) error {
	return shutdown(ctx, r, &project)
}

func promptFiles(ctx context.Context, r *Engine, input *pa.Message) ([]PromptFile, error) {
	var files []PromptFile
	for _, file := range pa.ShownFiles(input.Files) {
		if r.o.Inputs == nil {
			return nil, runtimeFailure(pa.Unsupported, "input_files")
		}
		path, e := r.o.Inputs.SentPath(ctx, input.Fence, file)
		if e != nil {
			return nil, e
		}
		files = append(files, PromptFile{File: file, Path: path})
	}
	return files, nil
}

// images reads a message's pictures; a picture that cannot be read fails the
// turn before anything is sent, rather than sending the text alone.
func (r *Engine) images(key pa.BotKey, attachments []pa.Attachment) ([]PromptImage, error) {
	if len(attachments) == 0 {
		return nil, nil
	}
	if r.o.Attachments == nil {
		return nil, runtimeFailure(pa.Unsupported, "attachments")
	}
	out := make([]PromptImage, 0, len(attachments))
	for _, a := range pa.ShownAttachments(attachments) {
		data, err := r.o.Attachments.Read(key, a)
		if err != nil {
			return nil, runtimeFailure(pa.NotFound, "attachment")
		}
		out = append(out, PromptImage{MediaType: a.MediaType, Data: data})
	}
	return out, nil
}

// currentForStart re-reads the Bot and its conversation just before a turn
// starts. Only the versions may differ from what the start was prepared
// against: the project, agent, permission policy, instructions, conversation
// identity, generation, binding and active turn must all be unchanged.
func currentForStart(ctx context.Context, r *Engine, key pa.BotKey, prepared pa.Bot, preparedConversation pa.Conversation) (pa.Bot, pa.Conversation, error) {
	bot, err := r.o.Repository.Bot(ctx, key)
	if err != nil {
		return pa.Bot{}, pa.Conversation{}, err
	}
	c, err := r.o.Repository.Conversation(ctx, key, bot.ConversationID)
	if err != nil {
		return pa.Bot{}, pa.Conversation{}, err
	}
	if !sameExecutionConfig(bot, prepared) ||
		c.ID != preparedConversation.ID || c.Generation != preparedConversation.Generation ||
		c.BindingID != preparedConversation.BindingID || c.ActiveTurnID != preparedConversation.ActiveTurnID {
		return pa.Bot{}, pa.Conversation{}, runtimeFailure(pa.StaleVersion, "start_changed")
	}
	return bot, c, nil
}

func sameExecutionConfig(a, b pa.Bot) bool {
	return a.Key == b.Key && a.Lead == b.Lead && a.Project == b.Project && a.Agent == b.Agent && a.LoginProfile == b.LoginProfile && pa.SameExtensions(a.Extensions, b.Extensions) && a.PermissionPolicy == b.PermissionPolicy && a.Mode == b.Mode && a.FallbackAgents == b.FallbackAgents && a.FallbackSteps == b.FallbackSteps && a.Instructions == b.Instructions && pa.SameRuntimeSettings(a.RuntimeSettings, b.RuntimeSettings) && a.ConversationID == b.ConversationID
}

// routineNotDueSet returns the set of routine runs whose NotBefore time is still
// in the future, so future-scheduled routine turns never head-of-line block
// ready work-result reviews or direct user turns.
func routineNotDueSet(r *Engine, key pa.BotKey) (map[string]bool, bool) {
	x, err := r.o.Repository.Export(context.Background(), key)
	if err != nil {
		return nil, false
	}
	now := r.o.Clock()
	out := map[string]bool{}
	for _, run := range x.RoutineRuns {
		if run.NotBefore.After(now) {
			out[run.ID] = true
		}
	}
	return out, true
}

// preferQueuedTurn reports whether candidate should run ahead of current.
func preferQueuedTurn(current, candidate pa.Turn) bool {
	if pa.IsWorkReminderTurn(current) && (pa.IsWorkResultTurn(candidate) || pa.DirectUserTurn(candidate)) {
		return true
	}
	return current.MainPeerRequest && pa.DirectUserTurn(candidate)
}
