package projectassistant

import (
	"context"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (r *Engine) incoming(ctx context.Context, a *runtimeActor, e ProtocolEvent) error {
	for {
		err := r.incomingOnce(ctx, a, e)
		if !collaborationAggregateConflict(err) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// The event identity and receipt stay fixed. Reauthorization, fence,
		// state, permission and replay checks all run again before Commit.
	}
}

func (r *Engine) incomingOnce(ctx context.Context, a *runtimeActor, e ProtocolEvent) error {
	a.mu.Lock()
	locked := true
	defer func() {
		if locked {
			a.mu.Unlock()
		}
	}()
	if a.stopped.Load() || e.ID == "" || e.TurnID != a.turnID {
		return runtimeFailure(pa.StaleGeneration, "incoming_turn")
	}
	bot, err := r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return err
	}
	if err = r.authorized(ctx, a.key, bot.Project); err != nil {
		return err
	}
	c, err := r.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return err
	}
	if c.ActiveTurnID != e.TurnID {
		return runtimeFailure(pa.StaleVersion, "incoming_active_turn")
	}
	if err = pa.CheckFence(e.Fence, currentFence(bot, c)); err != nil {
		return err
	}
	t, err := r.o.Repository.Turn(ctx, a.key, e.TurnID)
	if err != nil {
		return err
	}
	if !a.observePromptActivity(t, e) {
		return runtimeFailure(pa.StaleVersion, "incoming_turn")
	}
	if pa.RestartReadOnlyTurn(t) {
		if e.Message != "" || e.Output != nil {
			return runtimeFailure(pa.ReadOnly, "restart_continuation")
		}
		if e.Permission != nil {
			return r.restart.rejectRestartPermissionLocked(ctx, a, bot, t, e, &locked)
		}
	}
	pictures, err := roomOutputAttachment(t, e)
	if err != nil {
		return err
	}
	if e.ForPerson && (e.Message == "" || e.Output != nil || t.Room != nil || bot.Hidden && !pa.IsPeerRequest(t.Origin) && t.RoutineRunID == "") {
		// A room or a hidden background worker has no chat the person reads.
		return runtimeFailure(pa.ScopeDenied, "notify_person_scope")
	}
	if handled, err := r.Collaboration.peerPublication(ctx, t, e); handled {
		return err
	}
	cmd := runtimeCommand(a.key, pa.SendOperation, pa.RuntimeEventCommandPrefix+t.ID+"-"+e.ID, e)
	if rec, err := replayCommand(ctx, r.o.Repository, cmd, pa.SendOperation); err != nil {
		return err
	} else if rec != nil {
		return nil
	}
	m := Mutation{Command: cmd, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: e.ID}}
	count := 0
	permissionWaitStarted := false
	if e.Message != "" {
		count++
		if err = pa.ValidateMessage(e.Message); err != nil {
			return err
		}
		if e.Output != nil {
			if err := pa.ValidateOutput(*e.Output); err != nil {
				return err
			}
		}
		msg := pa.Message{ID: "explicit-" + t.ID + "-" + e.ID, Fence: e.Fence, TurnID: t.ID, Kind: pa.AssistantMessage, Text: e.Message, Output: e.Output, At: r.o.Clock(), Attachments: pictures}
		if e.ForPerson || t.Origin == pa.BotRequestOrigin {
			msg.ForPerson = pa.ForPersonFlag(e.ForPerson)
		}
		m.Messages = []pa.Message{msg}
		m.Events = append(m.Events, pa.Event{Fence: e.Fence, Kind: pa.MessageCreated, Message: &msg})
	}
	if e.Trace != nil {
		count++
		trace := *e.Trace
		trace.TurnID = t.ID
		m.Events = append(m.Events, pa.Event{Fence: e.Fence, Kind: pa.TraceUpdated, Trace: &trace})
	}
	if e.Permission != nil {
		count++
		p, waiting, err := offeredPermission(a, e, t)
		if err != nil {
			return err
		}
		m.Permissions = []pa.PermissionOffer{p}
		permissionWaitStarted = t.State != pa.TurnWaitingPermission
		t = waiting
		m.Turn = &t
		m.Events = append(m.Events, pa.Event{Fence: e.Fence, Kind: pa.PermissionOffered, Permission: &p})
	}
	if count != 1 {
		return runtimeFailure(pa.Invalid, "incoming_payload")
	}
	clearedLimit := clearEngineLimitOnActivity(ctx, r.o.Repository, a, &bot, &m, e, t)
	tool := e.Permission != nil || e.Trace != nil && (e.Trace.Category == "tool_call" || e.Trace.Category == "tool_call_update" || e.Trace.Category == "tool_activity")
	if (!e.ToolDiscovery && observeAttempt(&t, tool)) || permissionWaitStarted {
		m.Turn = &t
		m.Events = append(m.Events, pa.Event{Fence: e.Fence, Kind: pa.TurnUpdated, Turn: &t})
	}
	_, err = mutateBot(ctx, r.o, bot, m)
	if err != nil {
		return err
	}
	if clearedLimit {
		a.limitClearedFence = e.Fence
	}
	if e.Permission != nil {
		a.pendingPermissions++
		a.permissionFence = e.Fence
	}
	// As Codync's "Approve automatically", an Approve Bot allows each request
	// with the agent's allow-once option; AutoRead allows only read-only ones.
	if req, ok := autoAnswerPermission(a.key, bot, t, e); ok {
		a.mu.Unlock()
		locked = false
		_, err = r.Answer(ctx, req)
		return err
	}
	return nil
}

func autoAnswerPermission(key pa.BotKey, bot pa.Bot, t pa.Turn, e ProtocolEvent) (AnswerRequest, bool) {
	if e.Permission == nil || pa.RestartReadOnlyTurn(t) || (bot.PermissionPolicy != pa.AutoRead && bot.PermissionPolicy != pa.Approve) {
		return AnswerRequest{}, false
	}
	for _, option := range e.Permission.Options {
		if option.Allow && option.Kind == pa.AllowOnce && (option.ReadOnly || bot.PermissionPolicy == pa.Approve) {
			answer := pa.PermissionAnswer{Fence: e.Fence, OfferID: e.Permission.ID, TurnID: e.TurnID, OptionID: option.ID}
			command := runtimeCommand(key, pa.AnswerOperation, "runtime-auto-read-"+e.Permission.ID, answer)
			return AnswerRequest{Command: command, Answer: answer}, true
		}
	}
	return AnswerRequest{}, false
}

// provesEngineRecovered excludes bare agent_message_chunk so providers that
// stream a quota error line before returning a terminal limit failure never
// clear EngineLimit prematurely or trigger duplicate push notifications.
func provesEngineRecovered(e ProtocolEvent) bool {
	if e.ToolDiscovery {
		return false
	}
	if e.Message != "" || e.Permission != nil {
		return true
	}
	if e.Trace == nil {
		return false
	}
	switch e.Trace.Category {
	case "tool_call", "tool_call_update", "tool_activity", "agent_thought_chunk", "plan":
		return true
	default:
		return false
	}
}

func clearEngineLimitOnActivity(ctx context.Context, repo Repository, a *runtimeActor, bot *pa.Bot, m *Mutation, e ProtocolEvent, t pa.Turn) bool {
	if t.Origin == pa.CompactOrigin || !provesEngineRecovered(e) {
		return false
	}
	if bot.EngineLimit == nil && a.limitClearedFence == e.Fence {
		return false
	}
	attemptAgent, attemptProfile := activeAttemptIdentity(ctx, repo, a.key, *bot, e.Fence.BindingID, t)
	if bot.EngineLimit.MatchesIdentity(attemptAgent, attemptProfile, bot.Agent, bot.LoginProfile) {
		bot.EngineLimit = nil
	}
	if attemptAgent.Valid() {
		m.ClearEngineLimitAgent, m.ClearEngineLimitProfile = attemptAgent, attemptProfile
		return true
	}
	return false
}

func (a *runtimeActor) observePromptActivity(t pa.Turn, e ProtocolEvent) bool {
	if t.State != pa.TurnRunning && t.State != pa.TurnWaitingPermission {
		return false
	}
	if !e.ToolDiscovery {
		a.promptActivity = e.Fence
		if eventMayHaveSideEffect(e) {
			a.promptToolActivity = e.Fence
		}
	}
	return true
}

func eventMayHaveSideEffect(e ProtocolEvent) bool {
	if e.Permission != nil || e.Message != "" || e.Output != nil || e.RoomPicture != nil {
		return true
	}
	if e.Trace == nil {
		return false
	}
	switch e.Trace.Category {
	case "agent_message_chunk", "agent_thought_chunk", "plan":
		return false
	default:
		return true
	}
}

// Publish is the host's owned chat-tool entry point. Native MCP servers use
// their authenticated fence; arbitrary model-supplied Bot identities are not
// sufficient to reach this method through a transport.
func (r *Engine) Publish(ctx context.Context, e ProtocolEvent) error {
	r.mu.Lock()
	a := r.actors[e.Fence.Key]
	if a != nil {
		a.owner.acquireUser()
	}
	r.mu.Unlock()
	if a == nil {
		return runtimeFailure(pa.StaleGeneration, "chat_tool")
	}
	defer r.release(a)
	return r.incoming(ctx, a, e)
}

// DispatchWork delegates mutations to the existing claims/worktree broker.
// The actor must be authenticated by the host before this entry point. Unknown
// broker effects are persisted before IO and are never retried automatically.
func (r *Engine) DispatchWork(ctx context.Context, q pa.WorkRequest) (pa.WorkLink, error) {
	a, err := r.acquire(q.Command.Key)
	if err != nil {
		return pa.WorkLink{}, err
	}
	defer r.release(a)
	a.mu.Lock()
	bot, err := r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		a.mu.Unlock()
		return pa.WorkLink{}, err
	}
	if err = r.authorized(ctx, a.key, bot.Project); err != nil {
		a.mu.Unlock()
		return pa.WorkLink{}, err
	}
	c, err := r.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		a.mu.Unlock()
		return pa.WorkLink{}, err
	}
	fence := currentFence(bot, c)
	if a.stopped.Load() || q.TurnID != c.ActiveTurnID || q.TurnID == "" {
		a.mu.Unlock()
		return pa.WorkLink{}, runtimeFailure(pa.StaleVersion, "work_turn")
	}
	if err = pa.CheckWorkRequest(q, fence, r.o.Clock()); err != nil {
		a.mu.Unlock()
		return pa.WorkLink{}, err
	}
	receipt, err := replayCommand(ctx, r.o.Repository, q.Command, pa.DispatchOperation)
	if err != nil {
		a.mu.Unlock()
		return pa.WorkLink{}, err
	}
	if receipt != nil {
		// The same key and content again: the bridge recovers an accepted
		// task from broker facts and refuses an unknown broker admission, so
		// only a dispatch that never reached the broker runs now.
		a.mu.Unlock()
		return r.finishDispatch(ctx, a, q, fence)
	}
	workMutation := Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}
	turn, readErr := r.o.Repository.Turn(ctx, a.key, q.TurnID)
	if readErr != nil {
		a.mu.Unlock()
		return pa.WorkLink{}, readErr
	}
	if observeAttempt(&turn, true) {
		workMutation.Turn = &turn
		workMutation.Events = []pa.Event{{Fence: fence, Kind: pa.TurnUpdated, Turn: &turn}}
	}
	_, err = mutateBot(ctx, r.o, bot, workMutation)
	a.mu.Unlock()
	if err != nil {
		return pa.WorkLink{}, err
	}
	return r.finishDispatch(ctx, a, q, fence)
}

// finishDispatch asks the bridge for the task and reads the persisted link
// back. A task the broker accepted but whose link was not persisted carries
// its task_id in the outcome-unknown failure.
func (r *Engine) finishDispatch(ctx context.Context, a *runtimeActor, q pa.WorkRequest, fence pa.Fence) (pa.WorkLink, error) {
	link, err := r.o.WorkBridge.Dispatch(ctx, q)
	if err != nil {
		return pa.WorkLink{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	bot, err := r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return link, err
	}
	if err = r.authorized(ctx, a.key, bot.Project); err != nil {
		return link, err
	}
	c, err := r.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return link, err
	}
	if err = pa.CheckFence(fence, currentFence(bot, c)); err != nil {
		return link, err
	}
	ownerFence, ownerTurn := q.Owner()
	if link.Fence != ownerFence || link.TurnID != ownerTurn || link.ID == "" || link.TaskID == "" {
		return link, runtimeFailure(pa.ScopeDenied, "work_link")
	}
	export, err := r.o.Repository.Export(ctx, ownerFence.Key)
	if err != nil {
		return link, err
	}
	for _, persisted := range export.WorkLinks {
		if persisted.ID == link.ID {
			if persisted.Fence != ownerFence || persisted.TurnID != ownerTurn || persisted.TaskID != link.TaskID {
				return link, runtimeFailure(pa.ScopeDenied, "persisted_work_owner")
			}
			return persisted, nil
		}
	}
	return link, &pa.Failure{Code: pa.OutcomeUnknown, Field: "work_not_persisted", TaskID: link.TaskID}
}

func (r *Engine) Answer(ctx context.Context, q AnswerRequest) (pa.Receipt, error) {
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
	if err = r.authorized(ctx, a.key, bot.Project); err != nil {
		return pa.Receipt{}, err
	}
	if receipt, e := replayCommand(ctx, r.o.Repository, q.Command, pa.AnswerOperation); e != nil {
		return pa.Receipt{}, e
	} else if receipt != nil {
		return *receipt, nil
	}
	c, err := r.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return pa.Receipt{}, err
	}
	p, err := r.o.Repository.Permission(ctx, a.key, q.Answer.OfferID)
	if err != nil {
		return pa.Receipt{}, err
	}
	b, err := r.o.Repository.Binding(ctx, a.key, c.BindingID)
	if err != nil {
		return pa.Receipt{}, err
	}
	f, s, err := r.o.Authorize(ctx, a.key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = pa.CheckPermission(p, q.Answer, pa.PermissionContext{Fence: currentFence(bot, c), ActiveTurnID: c.ActiveTurnID, BindingRevoked: b.Revoked, Now: r.o.Clock(), Source: s, Feature: f}); err != nil {
		return pa.Receipt{}, err
	}
	// A card raised in a member's room turn is the member's own (its fence,
	// checked above), and is answerable only while that room still wants
	// the turn.
	if err = r.rooms.recheckRoomCard(ctx, p); err != nil {
		return pa.Receipt{}, err
	}
	session := a.sessionState.handle()
	if q.Command.Key != q.Answer.Fence.Key || a.turnID != p.TurnID || session == nil || a.stopped.Load() || a.sessionState.isClosing() {
		return pa.Receipt{}, runtimeFailure(pa.StaleGeneration, "permission_session")
	}
	if strings.HasPrefix(p.NativeRequestID, sourcePermissionPrefix) {
		return r.answerSourcePermission(ctx, a, bot, p, q)
	}
	// Persist unknown before the external write. A crash here is inspectable,
	// never an automatic repeat of a native permission response.
	p.State = pa.PermissionUnknown
	p.SelectedOptionID = q.Answer.OptionID
	p.AnsweredAt = r.o.Clock()
	receipt, err := mutateBot(ctx, r.o, bot, Mutation{Command: q.Command, Permissions: []pa.PermissionOffer{p}, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: p.ID}, Events: []pa.Event{{Fence: p.Fence, Kind: pa.PermissionAnswered, Permission: &p}}})
	if err != nil {
		return pa.Receipt{}, err
	}
	a.pendingPermissions--
	if err = session.Answer(ctx, p.NativeRequestID, q.Answer.OptionID); err != nil {
		return receipt, err
	}
	bot, err = r.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return receipt, err
	}
	p.State = pa.PermissionResolved
	t, err := r.o.Repository.Turn(ctx, a.key, p.TurnID)
	if err != nil {
		return receipt, err
	}
	events := []pa.Event{{Fence: p.Fence, Kind: pa.PermissionAnswered, Permission: &p}}
	if a.pendingPermissions == 0 {
		if t, err = t.ResumeAfterPermission(); err != nil {
			return receipt, err
		}
		events = append(events, pa.Event{Fence: p.Fence, Kind: pa.TurnUpdated, Turn: &t})
	}
	cmd := runtimeCommand(a.key, pa.AnswerOperation, "runtime-answer-"+p.ID, p)
	delivered, err := mutateBot(ctx, r.o, bot, Mutation{Command: cmd, Turn: &t, Permissions: []pa.PermissionOffer{p}, Receipt: pa.Receipt{State: pa.EffectDelivered, ResourceID: p.ID}, Events: events})
	if err != nil {
		return receipt, err
	}
	// The person's answer reached Claude Code: report that, not the unknown
	// receipt written before the native write, which locked the chat.
	return delivered, nil
}

// offeredPermission checks a native permission request against the turn it
// names and returns the pending offer with that turn waiting for it.
func offeredPermission(a *runtimeActor, e ProtocolEvent, t pa.Turn) (pa.PermissionOffer, pa.Turn, error) {
	p := *e.Permission
	if strings.HasPrefix(p.NativeRequestID, sourcePermissionPrefix) || strings.HasPrefix(p.ID, sourcePermissionPrefix) {
		return pa.PermissionOffer{}, t, runtimeFailure(pa.ScopeDenied, "source_permission_namespace")
	}
	if a.sessionState.isClosing() {
		return pa.PermissionOffer{}, t, runtimeFailure(pa.StaleGeneration, "permission_session")
	}
	if p.Fence != e.Fence || p.TurnID != t.ID || p.NativeRequestID == "" || p.ID == "" {
		return pa.PermissionOffer{}, t, runtimeFailure(pa.ScopeDenied, "permission")
	}
	p.State = pa.PermissionPending
	waiting, err := t.WaitForPermission()
	return p, waiting, err
}
