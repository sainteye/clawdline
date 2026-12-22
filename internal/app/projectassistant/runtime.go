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
	restarting bool
	changed    chan struct{}

	// Internal runtime coordinators wired via narrow capability interfaces.
	attempts    *attemptRunner
	steer       *steerCoordinator
	submissions *submissionCoordinator
	restart     *restartCoordinator
	rooms       *roomCoordinator

	// Exported domain services called directly by host adapters and tests.
	Collaboration *CollaborationService
	Decisions     *DecisionService
	Routines      *RoutineService
	MemoryTools   *MemoryToolService
}

var _ Runtime = (*Engine)(nil)

func (r *Engine) Usage() RuntimeUsage {
	r.mu.Lock()
	usage := RuntimeUsage{ActiveActors: len(r.actors), SteeringSettlements: r.steer.settlementCount(), Known: true}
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
	e := &Engine{
		o:         o,
		startedAt: o.Clock(),
		actors:    make(map[pa.BotKey]*runtimeActor),
		disabled:  make(map[pa.ProjectSelection]bool),
		changed:   make(chan struct{}),
	}
	rooms := &roomCoordinator{o: &e.o}
	memoryTools := &MemoryToolService{o: &e.o}
	routines := &RoutineService{o: &e.o, pool: e}
	steer := &steerCoordinator{o: &e.o, pool: e}
	collab := &CollaborationService{o: &e.o, pool: e, steer: steer}
	decisions := &DecisionService{o: &e.o, pool: e, collab: collab}
	restart := &restartCoordinator{o: &e.o, pool: e, collab: collab}
	attempts := &attemptRunner{
		o:         &e.o,
		pool:      e,
		steer:     steer,
		rooms:     rooms,
		restart:   restart,
		routines:  routines,
		collab:    collab,
		decisions: decisions,
	}
	steer.finisher = attempts
	submissions := &submissionCoordinator{
		o:       &e.o,
		pool:    e,
		rooms:   rooms,
		steer:   steer,
		restart: restart,
		collab:  collab,
	}
	e.rooms = rooms
	e.MemoryTools = memoryTools
	e.Routines = routines
	e.steer = steer
	e.Collaboration = collab
	e.Decisions = decisions
	e.restart = restart
	e.attempts = attempts
	e.submissions = submissions
	return e, nil
}

func (r *Engine) acquire(key pa.BotKey) (*runtimeActor, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, runtimeFailure(pa.Disabled, "runtime")
	}
	a := r.actors[key]
	// A new message re-checks a retained cleanup once instead of repeating
	// the old answer: the same verified cleanup retry the retry loop uses,
	// which releases the owner only when Close confirms cleanup. When another
	// owner holds the actor, the message is refused as before.
	if a != nil && a.owner.isRetained() && a.owner.users == 0 {
		a.owner.acquireUser()
		r.mu.Unlock()
		r.retryCleanupWith(a, false)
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

// borrowActor acquires an existing, unretained actor without allocating a new
// slot. Used to serialize exchange supplements with an active recipient worker.
func (r *Engine) borrowActor(key pa.BotKey) *runtimeActor {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	a := r.actors[key]
	if a == nil || a.owner.isRetained() || a.maintenance {
		return nil
	}
	a.owner.acquireUser()
	return a
}

func (r *Engine) newActorLocked(key pa.BotKey) *runtimeActor {
	lifetime, stop := context.WithCancel(context.Background())
	pending, lostReply := r.steer.pendingSettlement(key)
	a := &runtimeActor{key: key, lifetime: lifetime, stop: stop, steeringSettlement: pending, lostReply: lostReply}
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
		go r.retryRetained(a, startGen)
	}
}

// kickLocked starts the worker when it stopped, for instance behind a message
// that was being steered. The caller holds a.mu.
func (r *Engine) kickLocked(a *runtimeActor) {
	if a.working {
		return
	}
	a.working = true
	r.mu.Lock()
	a.owner.acquireUser()
	r.mu.Unlock()
	go r.work(a)
}

func (r *Engine) resumeParkedSteering(candidates []parkedSteeringCandidate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	needRetry := false
	for _, cand := range candidates {
		project := pa.ProjectSelection{MachineID: cand.project.MachineID, ProjectID: cand.project.ProjectID}
		if r.disabled[project] {
			continue
		}
		if r.actors[cand.key] != nil || len(r.actors) >= r.o.Limits.MaxBots {
			needRetry = true
			continue
		}
		if !r.steer.claimParked(cand.key, cand.pending) {
			continue
		}
		a := r.newActorLocked(cand.key)
		a.owner.project = cand.project
		a.working = true
		a.owner.acquireUser()
		go r.work(a)
	}
	if needRetry {
		r.steer.armRetry()
	}
}

func (r *Engine) changeSignal() (<-chan struct{}, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed, r.closed
}

func (r *Engine) startedAtTime() time.Time { return r.startedAt }

func (r *Engine) actorRetained(a *runtimeActor) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return a.owner.isRetained()
}

func (r *Engine) setProcessOwned(a *runtimeActor, owned bool) {
	r.mu.Lock()
	if owned {
		a.owner.markProcessOwned()
	} else {
		a.owner.clearProcessOwnedIfUnretained()
	}
	r.mu.Unlock()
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

func replayCommand(ctx context.Context, repo Repository, c pa.Command, op pa.Operation) (*pa.Receipt, error) {
	if c.Operation != op {
		return nil, runtimeFailure(pa.Invalid, "operation")
	}
	x, err := repo.Receipt(ctx, c)
	if err != nil {
		return nil, err
	}
	_, err = pa.DecideReplay(c, x)
	return x, err
}

func runtimeCommand(key pa.BotKey, op pa.Operation, id string, payload any) pa.Command {
	b, _ := json.Marshal(payload)
	h := sha256.Sum256(b)
	return pa.Command{Key: key, Operation: op, IdempotencyKey: id, ContentHash: hex.EncodeToString(h[:])}
}

// mutateBot increments the aggregate version once. Repository.Commit owns all
// atomic facts/receipt/event allocation; no external IO runs inside its tx.
func mutateBot(ctx context.Context, o RuntimeOptions, bot pa.Bot, m Mutation) (pa.Receipt, error) {
	prepared, err := prepareMutation(ctx, o, bot, m)
	if err != nil {
		return pa.Receipt{}, err
	}
	return o.Repository.Commit(ctx, prepared)
}

func prepareMutation(ctx context.Context, o RuntimeOptions, bot pa.Bot, m Mutation) (Mutation, error) {
	if len(m.Messages) > 0 {
		if m.Conversation == nil {
			c, err := o.Repository.Conversation(ctx, bot.Key, bot.ConversationID)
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
	bot.UpdatedAt = o.Clock()
	m.Bot = &bot
	if m.Receipt.ID == "" {
		m.Receipt.ID = o.ID()
	}
	m.Receipt.Command = m.Command
	for i := range m.Events {
		m.Events[i].Version = pa.ContractVersion
		m.Events[i].ID = o.ID()
		m.Events[i].At = o.Clock()
	}
	return m, nil
}

func checkPlainMessageFence(ctx context.Context, repo Repository, submission Submission, current pa.Fence) error {
	m := submission.Message
	plainText := submission.SessionRelay != nil || (!submission.Notice && submission.AuthorityCheck != nil)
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
	binding, err := repo.Binding(ctx, got.Key, got.BindingID)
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
	if err := r.recover(ctx, key); err != nil {
		return err
	}
	if err := r.ResumeInterrupted(ctx, key); err != nil {
		return err
	}
	r.Collaboration.wakeBot(key)
	return nil
}

func (r *Engine) recover(ctx context.Context, key pa.BotKey) error {
	// Reply delivery must wake the sender after releasing the recipient lock.
	var ended []pa.Turn
	defer func() {
		for _, t := range ended {
			r.Collaboration.wakeExchangeReply(t)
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
	if _, err := r.steer.settleSteeringLocked(ctx, a); err != nil {
		return err
	}
	pending, err := r.o.Repository.PendingTurns(ctx, key)
	if err != nil {
		return err
	}
	for _, t := range pending {
		if recovered, e := r.restart.requeueInterruptedTurnLocked(ctx, a.key, t); e != nil {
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
				if err = r.attempts.finishLocked(ctx, a, t, state, "", runtimeFailure(pa.ExecutionEffectUnknown, "restart")); err != nil {
					return err
				}
				ended = append(ended, t)
			}
			continue
		}
		if t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission || t.Steering {
			if err = r.attempts.finishLocked(ctx, a, t, pa.TurnUnknown, "", runtimeFailure(pa.ExecutionEffectUnknown, "restart")); err != nil {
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
			err := r.stopPendingLocked(ctx, a)
			cancel()
			if err != nil && a.steeringSettlement == nil {
				r.retain(a, err)
			}
			a.working = false
			a.mu.Unlock()
			return
		}
		if err := r.steer.retrySteeringLocked(a.lifetime, a); err != nil {
			if a.lifetime.Err() != nil {
				a.mu.Unlock()
				continue
			}
			r.steer.parkSteeringLocked(a)
			a.working = false
			a.mu.Unlock()
			return
		}
		if a.lostReply {
			ctx, cancel := context.WithTimeout(a.lifetime, r.o.Limits.CleanupTimeout)
			lost, _ := r.restart.reconcileLostWorkerLocked(ctx, a.key)
			cancel()
			a.lostReply = false
			a.working = false
			a.mu.Unlock()
			for _, t := range lost {
				r.Collaboration.wakeExchangeReply(t)
			}
			return
		}
		turn, changed := r.attempts.nextQueuedTurnLocked(a)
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
		a.promptActivity = pa.Fence{}
		a.promptToolActivity = pa.Fence{}
		a.pendingPermissions = 0
		a.stopped.Store(false)
		a.mu.Unlock()
		err := r.attempts.runOwnedTurn(ctx, a, *turn)
		cancel()
		r.Collaboration.wakeExchangeReply(*turn)
		a.mu.Lock()
		a.cancel = nil
		if a.handoffAuthority.TurnID == turn.ID {
			a.handoffAuthority = handoffInputAuthority{}
		}
		a.turnID = ""
		resetForTurn := a.resetTurnID == turn.ID
		if resetForTurn {
			a.resetTurnID = ""
		}
		if err != nil && a.completion == nil && !errors.Is(err, errPeerRequestYield) {
			latest, e := r.o.Repository.Turn(context.Background(), a.key, turn.ID)
			preserve := e == nil && r.restart.preserveDuringRestartLocked(a, latest)
			if e == nil && r.attempts.keptForRetryLocked(a, latest, err) {
				a.working = false
				a.mu.Unlock()
				return
			}
			if e == nil && !preserve && (latest.State == pa.TurnRunning || latest.State == pa.TurnWaitingPermission || latest.State == pa.TurnQueued) {
				state, cause := classifyTurnFailure(a, latest, err)
				if state == pa.TurnUnknown && resetForTurn && a.sessionState.handle() == nil && !r.actorRetained(a) {
					cause = runtimeFailure(pa.ExecutionEffectUnknown, "acknowledged")
				}
				if e = r.attempts.finishLocked(context.Background(), a, latest, state, "", cause); e != nil {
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
		r.Collaboration.wakeExchangeReply(*turn)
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
	if failure, noOutput := promptLimit(err); failure != nil && failure.LimitCode() != "" {
		if zeroEffectProviderFailure(a, latest, err, noOutput) {
			return pa.TurnFailed, err
		}
		return pa.TurnUnknown, err
	}
	if failure, noOutput := promptService(err); failure != nil {
		if state != pa.TurnUnknown {
			return state, err
		}
		if zeroEffectProviderFailure(a, latest, err, noOutput) {
			return pa.TurnFailed, err
		}
		return pa.TurnUnknown, &ProviderFailure{
			Reason:  failure.Reason,
			RPCCode: failure.RPCCode,
			ResetAt: failure.ResetAt,
			Detail:  failure.Detail,
			Cause:   runtimeFailure(pa.ExecutionEffectUnknown, "prompt_service"),
		}
	}
	if refusal, noEffect := promptRefusal(err); refusal != nil {
		if state != pa.TurnUnknown {
			return state, err
		}
		if zeroEffectRefusalFailure(a, latest, err, noEffect) {
			return pa.TurnFailed, err
		}
		return pa.TurnUnknown, &PromptRefusalFailure{
			Detail: refusal.Detail,
			Cause:  runtimeFailure(pa.ExecutionEffectUnknown, "prompt_refusal"),
		}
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

func zeroEffectProviderFailure(a *runtimeActor, latest pa.Turn, err error, noOutput bool) bool {
	var cleanup *ownedCleanupFailure
	return noOutput && latest.State == pa.TurnRunning && latest.RestartAttempts == 0 &&
		a.promptActivity != latest.Fence && a.steeredTurnID != latest.ID && !latest.Steering &&
		a.lifetime.Err() == nil && !a.stopped.Load() && a.sessionState.handle() == nil && !errors.As(err, &cleanup) &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		pa.Code(err) != pa.ExecutionEffectUnknown
}

func zeroEffectRefusalFailure(a *runtimeActor, latest pa.Turn, err error, noEffect bool) bool {
	var cleanup *ownedCleanupFailure
	return noEffect && latest.State == pa.TurnRunning && latest.RestartAttempts == 0 &&
		a.promptToolActivity != latest.Fence && a.steeredTurnID != latest.ID && !latest.Steering &&
		a.lifetime.Err() == nil && !a.stopped.Load() && a.sessionState.handle() == nil && !errors.As(err, &cleanup) &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		pa.Code(err) != pa.ExecutionEffectUnknown
}

func (r *Engine) Stop(ctx context.Context, q StopRequest) (receipt pa.Receipt, err error) {
	if q.ReleaseUnconfirmed {
		return r.ReleaseUnconfirmed(ctx, q)
	}
	defer func() {
		if err == nil {
			err = discardTakenBackInputs(ctx, r.o, q, receipt)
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
	if receipt, e := replayCommand(ctx, r.o.Repository, q.Command, pa.StopOperation); e != nil {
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
		return r.attempts.unqueueLocked(ctx, a, bot, q)
	}
	a.stopped.Store(true)
	if a.cancel != nil {
		a.cancel()
	}
	if _, err = r.steer.settleSteeringLocked(ctx, a); err != nil {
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
		if err = r.attempts.finishLocked(ctx, a, t, state, "", runtimeFailure(pa.ExecutionEffectUnknown, "stopped")); err != nil {
			return pa.Receipt{}, err
		}
	}
	if err = cancelDueFollowUpsLocked(ctx, r.o, a.key); err != nil {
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
	receipt, err = mutateBot(ctx, r.o, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: state, ResourceID: q.TurnID}})
	if sess := a.sessionState.handle(); sess != nil {
		_ = sess.Cancel(ctx)
	}
	return receipt, err
}

func (r *Engine) Disable(ctx context.Context, project pa.ProjectSelection) error {
	return r.shutdown(ctx, &project)
}

func promptFiles(ctx context.Context, inputs InputReader, input *pa.Message) ([]PromptFile, error) {
	var files []PromptFile
	for _, file := range pa.ShownFiles(input.Files) {
		if inputs == nil {
			return nil, runtimeFailure(pa.Unsupported, "input_files")
		}
		path, e := inputs.SentPath(ctx, input.Fence, file)
		if e != nil {
			return nil, e
		}
		files = append(files, PromptFile{File: file, Path: path})
	}
	return files, nil
}

// promptImages reads a message's pictures; a picture that cannot be read fails the
// turn before anything is sent, rather than sending the text alone.
func promptImages(attachments AttachmentReader, key pa.BotKey, list []pa.Attachment) ([]PromptImage, error) {
	if len(list) == 0 {
		return nil, nil
	}
	if attachments == nil {
		return nil, runtimeFailure(pa.Unsupported, "attachments")
	}
	out := make([]PromptImage, 0, len(list))
	for _, a := range pa.ShownAttachments(list) {
		data, err := attachments.Read(key, a)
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
func currentForStart(ctx context.Context, repo Repository, key pa.BotKey, prepared pa.Bot, preparedConversation pa.Conversation) (pa.Bot, pa.Conversation, error) {
	bot, err := repo.Bot(ctx, key)
	if err != nil {
		return pa.Bot{}, pa.Conversation{}, err
	}
	c, err := repo.Conversation(ctx, key, bot.ConversationID)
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
func routineNotDueSet(repo Repository, clock func() time.Time, key pa.BotKey) (map[string]bool, bool) {
	ownerKey := routineOwnerKey(context.Background(), repo, key)
	x, err := repo.Export(context.Background(), ownerKey)
	if err != nil {
		return nil, false
	}
	now := clock()
	out := map[string]bool{}
	for _, run := range x.RoutineRuns {
		if run.NotBefore.After(now) {
			out[run.ID] = true
		}
	}
	return out, true
}
