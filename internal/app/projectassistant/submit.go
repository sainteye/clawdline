package projectassistant

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// submitState is what Submit has established about one submission. Every
// step after resolveSubmissionFiles runs under the actor lock that Submit
// holds for the whole admission.
type submitState struct {
	s     Submission
	files []pa.InputFile
	owner InputOwner
	bot   pa.Bot
	c     pa.Conversation
	// lost are running turns whose worker was lost; their peer replies are
	// woken after the actor lock is released.
	lost           []pa.Turn
	pending        []pa.Turn
	unknown        []pa.Turn
	recoverySource string
	acknowledge    []pa.Turn
	// capabilities is how long the local capability check took.
	capabilities time.Duration
	person       bool
}

type submitPool interface {
	acquire(pa.BotKey) (*runtimeActor, error)
	release(*runtimeActor)
	authorized(context.Context, pa.BotKey, pa.ProjectScope) error
	setProject(*runtimeActor, pa.ProjectScope)
	kickLocked(*runtimeActor)
}

type submitRooms interface {
	admitRoomSubmission(context.Context, Submission) error
}

type submitSteerer interface {
	trySteerFollowUpLocked(context.Context, *runtimeActor, pa.Bot, pa.Conversation, pa.Turn, pa.Message, Submission)
}

type submitRestart interface {
	reconcileLostWorkerLocked(context.Context, pa.BotKey) ([]pa.Turn, error)
}

type submitCollab interface {
	wakeExchangeReply(pa.Turn)
}

// submissionCoordinator owns message/turn admission, uploaded-file binding,
// manual compaction admission, and handoff-aware input commits.
type submissionCoordinator struct {
	o       *RuntimeOptions
	pool    submitPool
	rooms   submitRooms
	steer   submitSteerer
	restart submitRestart
	collab  submitCollab
}

func (r *Engine) Submit(ctx context.Context, s Submission) (pa.Receipt, error) {
	return r.submissions.Submit(ctx, s)
}

func (sc *submissionCoordinator) Submit(ctx context.Context, s Submission) (pa.Receipt, error) {
	if err := sc.checkSubmission(ctx, s); err != nil {
		return pa.Receipt{}, err
	}
	// Resolve and hash outside the actor. Receipt replay precedes file IO so an
	// uncertain durable acknowledgement never submits another native effect.
	st := &submitState{s: s, owner: s.InputOwner}
	if replayed, err := sc.resolveSubmissionFiles(ctx, st); err != nil || replayed != nil {
		if err != nil {
			return pa.Receipt{}, err
		}
		return *replayed, nil
	}
	a, err := sc.pool.acquire(s.Command.Key)
	if err != nil {
		return pa.Receipt{}, notAdmitted(err)
	}
	defer sc.pool.release(a)
	// A lost worker's peer reply wakes its sender after this lock is released.
	defer func() {
		for _, t := range st.lost {
			sc.collab.wakeExchangeReply(t)
		}
	}()
	waiting := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	admitting := time.Now()
	receipt, err := sc.submitLocked(ctx, a, st)
	logSlowSubmit(s.Command.IdempotencyKey, admitting.Sub(waiting), st.capabilities, time.Since(admitting))
	return receipt, err
}

// checkSubmission refuses a submission whose shape or sender cannot be
// admitted, before any state is read.
func (sc *submissionCoordinator) checkSubmission(ctx context.Context, s Submission) error {
	if err := s.Feature.CheckWrite(); err != nil {
		return err
	}
	if err := pa.CheckSource(s.Source, true); err != nil {
		return err
	}
	if s.Command.Key != s.Message.Fence.Key || s.Source.MachineID != s.Command.Key.MachineID {
		return runtimeFailure(pa.ScopeDenied, "submission")
	}
	if err := pa.ValidateInputSend(s.Message.Text, s.Message.Attachments, s.Message.UploadIDs); err != nil {
		return err
	}
	if s.Message.Handoff != nil {
		if err := pa.ValidateHandoffRef(*s.Message.Handoff); err != nil {
			return err
		}
		if s.Notice || s.Network != nil || s.Room != nil || s.AuthorityCheck == nil {
			return runtimeFailure(pa.ScopeDenied, "handoff_input")
		}
	}
	if s.Network != nil && (!s.Notice || s.Room != nil || len(s.Message.Attachments) > 0 || len(s.Message.UploadIDs) > 0 || s.Message.QuoteMessageID != "") {
		return runtimeFailure(pa.ScopeDenied, "network_submission")
	}
	if s.Room != nil {
		if err := sc.rooms.admitRoomSubmission(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// resolveSubmissionFiles resolves uploaded files against the Bot's current
// configuration. A replayed receipt means the submission was already
// accepted and nothing else is done.
func (sc *submissionCoordinator) resolveSubmissionFiles(ctx context.Context, st *submitState) (*pa.Receipt, error) {
	s := st.s
	if len(s.Message.UploadIDs) == 0 {
		return nil, nil
	}
	if receipt, e := replayCommand(ctx, sc.o.Repository, s.Command, pa.SendOperation); e != nil || receipt != nil {
		return receipt, e
	}
	if sc.o.Inputs == nil {
		return nil, runtimeFailure(pa.Unsupported, "input_files")
	}
	if s.InputCheck == nil {
		return nil, runtimeFailure(pa.ScopeDenied, "input_authority")
	}
	config, e := sc.o.Repository.Export(ctx, s.Command.Key)
	if e != nil {
		return nil, preCommitError(e, "submit_files")
	}
	st.owner.Revision = config.Bot.Instructions.Revision
	st.owner.Lifecycle = inputLifecycle(config)
	for _, id := range s.Message.UploadIDs {
		file, _, e := sc.o.Inputs.Resolve(ctx, s.Message.Fence, id, st.owner)
		if e != nil {
			return nil, preCommitError(e, "submit_files")
		}
		st.files = append(st.files, file)
	}
	return nil, nil
}

// preCommitError preserves typed failures and converts context cancellation or
// deadline errors raised after replayCommand confirmed no prior receipt into a
// retryable NotSent refusal. Unexpected store/IO errors stay untyped so
// persistent faults are not disguised as transient offline refusals, and their
// error type is logged without message content.
func preCommitError(err error, field string) error {
	if err == nil {
		return nil
	}
	var f *pa.Failure
	if errors.As(err, &f) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		log.Printf("project assistant: pre-commit cancelled; field=%s error_type=%T", field, err)
		return pa.NotSent(err, field)
	}
	log.Printf("project assistant: pre-commit failed; field=%s error_type=%T", field, err)
	return err
}

func (sc *submissionCoordinator) submitLocked(ctx context.Context, a *runtimeActor, st *submitState) (pa.Receipt, error) {
	// readSubmissionTargetLocked returns receipt-lookup errors unchanged so an
	// unreadable prior receipt keeps its uncertain outcome. Everything between
	// a confirmed miss and commitSubmissionLocked writes nothing for this
	// submission (reconcileLostWorkerForSubmitLocked only settles prior lost
	// turns under their own commands), so cancellation there is NotSent.
	if replayed, err := sc.readSubmissionTargetLocked(ctx, a, st); err != nil || replayed != nil {
		if err != nil {
			return pa.Receipt{}, err
		}
		return *replayed, nil
	}
	if err := sc.checkSubmissionInputsLocked(ctx, a.key, st); err != nil {
		return pa.Receipt{}, preCommitError(err, "submit_inputs")
	}
	if err := sc.reconcileLostWorkerForSubmitLocked(ctx, a, st); err != nil {
		return pa.Receipt{}, preCommitError(err, "submit_reconcile")
	}
	if err := sc.queueSubmissionLocked(ctx, a, st); err != nil {
		return pa.Receipt{}, preCommitError(err, "submit_queue")
	}
	if err := sc.admitSubmissionLocked(ctx, a, st); err != nil {
		return pa.Receipt{}, preCommitError(err, "submit_admit")
	}
	return sc.commitSubmissionLocked(ctx, a, st)
}

// readSubmissionTargetLocked reads the Bot and conversation the submission
// is for and binds it to the live fence. A replayed receipt means the
// submission was already accepted.
func (sc *submissionCoordinator) readSubmissionTargetLocked(ctx context.Context, a *runtimeActor, st *submitState) (*pa.Receipt, error) {
	bot, err := sc.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return nil, err
	}
	sc.pool.setProject(a, bot.Project)
	if err = sc.pool.authorized(ctx, a.key, bot.Project); err != nil {
		return nil, err
	}
	if receipt, e := replayCommand(ctx, sc.o.Repository, st.s.Command, pa.SendOperation); e != nil || receipt != nil {
		return receipt, e
	}
	c, err := sc.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return nil, preCommitError(err, "submit_target")
	}
	liveFence := currentFence(bot, c)
	if err = pa.CheckSendFence(st.s.Message.Fence, liveFence); err != nil {
		// Typed text targets the conversation, which survives a native
		// process rebind. Inputs carrying permissions or files still need
		// the exact current execution generation.
		if e := checkPlainMessageFence(ctx, sc.o.Repository, st.s, liveFence); e != nil {
			return nil, preCommitError(e, "submit_target")
		}
		st.s.Message.Fence = liveFence
	}
	st.bot, st.c = bot, c
	return nil, nil
}

// checkSubmissionInputsLocked checks uploaded files are still owned by this
// configuration and unbound, and that a quoted message can be quoted.
func (sc *submissionCoordinator) checkSubmissionInputsLocked(ctx context.Context, key pa.BotKey, st *submitState) error {
	s, bot, c := st.s, st.bot, st.c
	if len(st.files) > 0 {
		if e := s.InputCheck(ctx); e != nil {
			return e
		}
		if bot.Instructions.Revision != st.owner.Revision {
			return runtimeFailure(pa.StaleVersion, "upload_configuration")
		}
		x, e := sc.o.Repository.Export(ctx, key)
		if e != nil {
			return e
		}
		if inputLifecycle(x) != st.owner.Lifecycle {
			return runtimeFailure(pa.StaleVersion, "upload_stopped")
		}
		for _, m := range x.Messages {
			for _, old := range m.Files {
				for _, file := range st.files {
					if old.ID == file.ID {
						return runtimeFailure(pa.IdempotencyConflict, "upload_bound")
					}
				}
			}
		}
	}
	if s.Message.QuoteMessageID != "" {
		export, e := sc.o.Repository.Export(ctx, key)
		if e != nil {
			return e
		}
		memory, e := sc.o.Memory.Current(ctx, key)
		if e != nil {
			return e
		}
		fence := currentFence(bot, c)
		var reviewKey string
		if workReport(s) || s.Notice && s.RestartSource != "" {
			reviewKey = reviewQuoteKey(export, pa.Turn{Fence: fence, Origin: pa.HostNoticeOrigin, IdempotencyKey: s.Command.IdempotencyKey})
		}
		if _, e = resolveInputQuote(export, s.Message.QuoteMessageID, fence, memory, reviewKey); e != nil {
			return e
		}
	}
	return nil
}

// reconcileLostWorkerForSubmitLocked records a running row with no worker as
// unknown. The worker ended on an error, or this start has not recovered it
// yet; it is never replayed, and new messages are not refused behind it.
func (sc *submissionCoordinator) reconcileLostWorkerForSubmitLocked(ctx context.Context, a *runtimeActor, st *submitState) error {
	if a.working {
		return nil
	}
	lost, err := sc.restart.reconcileLostWorkerLocked(ctx, a.key)
	st.lost = lost
	if err != nil {
		return err
	}
	if len(lost) == 0 {
		return nil
	}
	if st.bot, err = sc.o.Repository.Bot(ctx, a.key); err != nil {
		return err
	}
	st.c, err = sc.o.Repository.Conversation(ctx, a.key, st.bot.ConversationID)
	return err
}

// queueSubmissionLocked decides where the submission stands against the
// queue: which unknown turns it acknowledges, or why it is not admitted.
func (sc *submissionCoordinator) queueSubmissionLocked(ctx context.Context, a *runtimeActor, st *submitState) error {
	s := st.s
	pending, err := sc.o.Repository.PendingTurns(ctx, a.key)
	if err != nil {
		return err
	}
	st.pending = pending
	// An unknown turn is never replayed. A new message is a new turn: it
	// cannot repeat an old one, so the person's own message is never refused
	// for one. It acknowledges the unknown turns and waits in the queue.
	waiting := 0
	for _, t := range pending {
		if t.State == pa.TurnUnknown {
			st.unknown = append(st.unknown, t)
			continue
		}
		if source := pa.RestartSourceTurn(t); source != "" {
			st.recoverySource = source
		}
		waiting++
	}
	if s.LeadCall && (!st.bot.Lead || a.working || st.c.ActiveTurnID != "" || len(pending) > 0) {
		return runtimeFailure(pa.ReadOnly, "lead_call_busy")
	}
	st.person = personMessage(s)
	if len(st.unknown) > 0 && s.Network != nil {
		// Nothing was admitted; the network sender retries.
		return runtimeFailure(pa.CapacityFull, "network_unknown_barrier")
	}
	if s.RestartSource != "" {
		unknown := st.unknown
		if !s.Notice || s.Command.IdempotencyKey != pa.RestartContinuationPrefix+s.RestartSource ||
			len(unknown) != 1 || unknown[0].ID != s.RestartSource || !restartInterrupted(unknown[0]) {
			return runtimeFailure(pa.ContextStale, "restart_source")
		}
		return nil
	}
	if len(st.unknown) == 0 {
		return nil
	}
	return st.acknowledgeUnknown(waiting)
}

// acknowledgeUnknown chooses the unknown turns a submission settles, or
// refuses one that may not pass them.
func (st *submitState) acknowledgeUnknown(waiting int) error {
	s := st.s
	review := s.Notice && strings.HasPrefix(s.Command.IdempotencyKey, pa.WorkCompletionPrefix)
	switch {
	case st.person:
		// A queued or running automatic continuation still owns its
		// source; the message waits behind it in the existing queue.
		for _, t := range st.unknown {
			if t.ID != st.recoverySource {
				st.acknowledge = append(st.acknowledge, t)
			}
		}
	case review, s.SessionRelay != nil:
		// A dispatched task's review waits behind the unknown turn; the
		// person or a declined restart continuation releases the queue.
	case waiting == 0:
		st.acknowledge = st.unknown
	case s.Room != nil:
		// Nothing was admitted; the room ticket is offered again later.
		return runtimeFailure(pa.CapacityFull, "room_unknown_barrier")
	case !s.Notice:
		// Compaction and other input without the person's grant does not
		// settle what the person has not seen. Nothing was admitted.
		return runtimeFailure(pa.CapacityFull, "unknown_turn_barrier")
	default:
		// A host notice waits behind the queue without settling what the
		// person has not seen.
	}
	return nil
}

// admitSubmissionLocked checks the Bot can run the submission now and that
// the sender's grant still holds after the capability read.
func (sc *submissionCoordinator) admitSubmissionLocked(ctx context.Context, a *runtimeActor, st *submitState) error {
	s := st.s
	if s.Compact {
		if err := sc.admitCompaction(ctx, a, st.bot, st.c, st.pending, s); err != nil {
			return err
		}
	}
	// Capability admission is local evidence inspection, not a model request.
	checking := time.Now()
	caps, err := sc.o.Provider.Capabilities(ctx, st.bot)
	st.capabilities = time.Since(checking)
	if err != nil {
		return err
	}
	if err = pa.CheckExecutionCapabilities(caps, currentFence(st.bot, st.c)); err != nil {
		return err
	}
	if s.RestartSource != "" && s.AuthorityCheck != nil {
		if !caps.Resume {
			return runtimeFailure(pa.ResumeUnsupported, "restart_history")
		}
		if err = sc.admitManualResume(ctx, a, st.pending, s.RestartSource); err != nil {
			return err
		}
	}
	if err = sc.pool.authorized(ctx, a.key, st.bot.Project); err != nil {
		return err
	}
	// The capability read can take seconds; admit against the current Bot
	// when only its version moved, as a turn's start does.
	if st.bot, st.c, err = currentForStart(ctx, sc.o.Repository, a.key, st.bot, st.c); err != nil {
		return err
	}
	// The sender's grant can change while capabilities are read; nothing,
	// not even an acknowledgement of an unknown turn, is written under the
	// grant the request arrived with once it has been replaced.
	if s.AuthorityCheck != nil {
		if err = s.AuthorityCheck(ctx); err != nil {
			return err
		}
	}
	if s.SessionRelay != nil && st.bot.Hidden {
		return runtimeFailure(pa.NotFound, "recipient_bot")
	}
	if len(st.files) > 0 && st.bot.Instructions.Revision != st.owner.Revision {
		return runtimeFailure(pa.StaleVersion, "upload_configuration")
	}
	return nil
}

// commitSubmissionLocked writes the message and its queued turn, with any
// acknowledgements and the decision it answers, and starts the queue.
func (sc *submissionCoordinator) commitSubmissionLocked(ctx context.Context, a *runtimeActor, st *submitState) (pa.Receipt, error) {
	s, bot := st.s, st.bot
	var binding *pa.ExecutionBinding
	if st.c.BindingID == "" {
		memory, e := sc.o.Memory.Current(ctx, a.key)
		if e != nil {
			return pa.Receipt{}, e
		}
		st.c.BindingID = sc.o.ID()
		st.c.Generation = 1
		b := pa.ExecutionBinding{Fence: currentFence(bot, st.c), Agent: bot.Agent, LoginProfile: bot.LoginProfile, MemoryRevision: memory.Revision, ForgottenThrough: memory.ForgottenThrough, InstructionRevision: bot.Instructions.Revision}
		binding = &b
	}
	var acknowledged []string
	var events []pa.Event
	for _, t := range st.acknowledge {
		if st.c.ActiveTurnID == t.ID {
			// A stale pointer at an unknown turn holds no running work.
			st.c.ActiveTurnID = ""
		}
		t = t.AcknowledgeUnknown()
		acknowledged = append(acknowledged, t.ID)
		events = append(events, pa.Event{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t})
	}
	if len(st.files) > 0 {
		if e := s.InputCheck(ctx); e != nil {
			return pa.Receipt{}, e
		}
	}
	fence := currentFence(bot, st.c)
	turn, kind, err := submissionTurn(sc.o.ID, st, fence)
	if err != nil {
		return pa.Receipt{}, err
	}
	decisions, decisionEvents, err := submissionDecision(s, &turn)
	if err != nil {
		return pa.Receipt{}, err
	}
	message := pa.Message{ID: turn.MessageID, Fence: fence, TurnID: turn.ID, Kind: kind, Text: s.Message.Text, QuoteMessageID: s.Message.QuoteMessageID, At: sc.o.Clock(), Attachments: s.Message.Attachments, Files: st.files, RelaySender: s.SessionRelay}
	if s.Decision != nil {
		message.DecisionReply = pa.NewDecisionReply(*s.Decision)
	}
	switch {
	case s.RestartSource != "":
		message.Notice = &pa.NoticeRef{Key: pa.NoticeRestartContinuation, Cause: pa.WorkCompletionTask(st.unknown[0])}
	case pa.DiscoveryHandoffWork(turn) != "":
		message.Notice = &pa.NoticeRef{Key: pa.NoticeDiscoveryHandoff, Cause: pa.DiscoveryHandoffWork(turn)}
	case pa.WorkCompletionTask(turn) != "":
		message.Notice = &pa.NoticeRef{Key: pa.NoticeWorkReview, Cause: pa.WorkCompletionTask(turn)}
	}
	events = append(events, pa.Event{Fence: fence, Kind: pa.MessageCreated, Message: &message}, pa.Event{Fence: fence, Kind: pa.TurnUpdated, Turn: &turn})
	receipt, err := sc.commitHandoffAwareInput(ctx, bot, s, Mutation{
		Command: s.Command, Conversation: &st.c, Binding: binding, Turn: &turn, AcknowledgeUnknown: acknowledged,
		Messages: []pa.Message{message}, Permissions: decisions, Receipt: pa.Receipt{State: pa.EffectAccepted, ResourceID: turn.ID},
		Events: append(events, decisionEvents...),
	})
	if err != nil {
		return pa.Receipt{}, err
	}
	if s.Message.Handoff != nil && receipt.ResourceID == turn.ID {
		a.handoffAuthority = handoffInputAuthority{TurnID: turn.ID, Check: afterRequest(ctx, s.AuthorityCheck)}
	}
	sc.pool.setProject(a, bot.Project)
	if receipt.ResourceID == turn.ID {
		sc.steer.trySteerFollowUpLocked(ctx, a, bot, st.c, turn, message, s)
	}
	sc.pool.kickLocked(a)
	return receipt, nil
}

// submissionTurn is the queued turn for a submission and the kind of the
// message it carries.
func submissionTurn(id func() string, st *submitState, fence pa.Fence) (pa.Turn, pa.MessageKind, error) {
	s, bot := st.s, st.bot
	turn := pa.Turn{ID: id(), Fence: fence, MessageID: id(), State: pa.TurnQueued, IdempotencyKey: s.Command.IdempotencyKey,
		ReleasedRestart: st.person && releasesRestart(st.acknowledge, st.recoverySource)}
	turn.Origin = pa.UserOrigin
	kind := pa.UserMessage
	if s.Notice {
		kind = pa.NoticeMessage
		turn.Origin = pa.HostNoticeOrigin
	}
	turn.ManualResume = s.RestartSource != "" && s.AuthorityCheck != nil
	if s.LeadCall {
		if !bot.Lead || !s.Notice || s.AuthorityCheck == nil || s.Message.Text != pa.LeadCallGreeting ||
			!pa.ValidLeadCallKey(s.Command.IdempotencyKey) || s.Room != nil || s.Network != nil {
			return pa.Turn{}, "", runtimeFailure(pa.ScopeDenied, "lead_call")
		}
		turn.Origin = pa.LeadCallOrigin
		turn.MessageID = pa.LeadCallKeyPrefix + turn.MessageID
	}
	if s.CharterEdit != nil {
		if !bot.Lead || s.Notice || s.Compact || s.LeadCall || s.AuthorityCheck == nil || s.Room != nil || s.Network != nil || s.Decision != nil {
			return pa.Turn{}, "", runtimeFailure(pa.ScopeDenied, "charter_edit")
		}
		edit := *s.CharterEdit
		turn.CharterEdit = &edit
	}
	if s.CharterFix != nil {
		if s.CharterEdit != nil || s.Notice || s.Compact || s.LeadCall || s.AuthorityCheck == nil || s.Room != nil || s.Network != nil || s.Decision != nil || pa.ValidateCharterFix(*s.CharterFix) != nil {
			return pa.Turn{}, "", runtimeFailure(pa.ScopeDenied, "charter_fix")
		}
		fix := *s.CharterFix
		turn.CharterFix = &fix
	}
	if s.Compact {
		turn.Origin = pa.CompactOrigin
		kind = pa.NoticeMessage
	}
	if s.Network != nil {
		turn.Origin = pa.NetworkRequestOrigin
		captured := *s.Network
		turn.Network = &captured
	}
	if s.Room != nil {
		ticket := *s.Room
		turn.Room = &ticket
	}
	if turn.Origin == pa.UserOrigin && s.Room == nil {
		turn.CallerReaderID = s.CallerReaderID
	}
	return turn, kind, nil
}

// submissionDecision is the answered permission a submission records, if it
// answers one.
func submissionDecision(s Submission, turn *pa.Turn) ([]pa.PermissionOffer, []pa.Event, error) {
	if s.Decision == nil {
		return nil, nil, nil
	}
	if s.Notice || s.Network != nil || s.Room != nil || s.LeadCall || s.AuthorityCheck == nil || s.Decision.Fence.Key != s.Command.Key || s.Decision.State != pa.PermissionResolved {
		return nil, nil, runtimeFailure(pa.ScopeDenied, "decision_input")
	}
	if s.Decision.Decision != nil {
		turn.DecisionExchangeID = s.Decision.Decision.ExchangeID
	}
	answered := *s.Decision
	return []pa.PermissionOffer{answered}, []pa.Event{{Fence: answered.Fence, Kind: pa.PermissionAnswered, Permission: &answered}}, nil
}

// logSlowSubmit records where an admission spent its time when it took
// longer than the write budget: waiting for the Bot's actor, the local
// capability check, or the rest of admission. Admission is one durable
// write, so a person waiting longer sees "Sending…" with no reason. Only
// durations and the command key are logged, never message content.
func logSlowSubmit(idempotencyKey string, lockWait, capabilities, admission time.Duration) {
	budget := time.Duration(capacity.MaximumBotWriteMilliseconds) * time.Millisecond
	if lockWait+admission < budget {
		return
	}
	log.Printf("project assistant: slow admission; key=%s actor_wait_ms=%d capabilities_ms=%d admission_ms=%d",
		idempotencyKey, lockWait.Milliseconds(), capabilities.Milliseconds(), admission.Milliseconds())
}
