package projectassistant

import (
	"context"
	"fmt"
	"slices"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Historical quotes never inherit the authority of a pending work review.
func resolvePromptQuote(export Export, id string, fence pa.Fence, memory pa.MemoryRevision) (*PromptQuote, error) {
	return resolveInputQuote(export, id, fence, memory, "")
}

// Export is a single repository snapshot. No history is read in WithCurrent.
func resolveInputQuote(export Export, id string, fence pa.Fence, memory pa.MemoryRevision, reviewKey string) (*PromptQuote, error) {
	if id == "" {
		return nil, nil
	}
	if memory.Key != fence.Key || memory.Project != fence.Project {
		return nil, runtimeFailure(pa.ScopeDenied, "quote_memory")
	}
	var message *pa.Message
	for i := range export.Messages {
		m := export.Messages[i]
		if m.ID != id {
			continue
		}
		if message != nil {
			return nil, runtimeFailure(pa.Invalid, "ambiguous_quote")
		}
		message = &m
	}
	if message == nil {
		return nil, runtimeFailure(pa.NotFound, "quote")
	}
	if message.Fence.Key != fence.Key || message.Fence.Project != fence.Project || message.Fence.ConversationID != fence.ConversationID {
		return nil, runtimeFailure(pa.ScopeDenied, "quote")
	}
	if message.TurnID == "" {
		// Clawdline wrote this message outside any of this Bot's turns, such
		// as a note from the hidden worker that handled another Bot's request.
		// No turn's memory revision vouches for it, so its own creation event
		// must come after the forget that set the current boundary.
		if slices.Contains(memory.ForgottenSourceIDs, message.ID) {
			return nil, runtimeFailure(pa.ContextStale, "forgotten_quote")
		}
		if !createdAfterForget(export.Events, message.ID, memory.ForgottenThrough) {
			return nil, runtimeFailure(pa.ContextStale, "quote_provenance")
		}
		return promptQuoteText(export, *message, fence)
	}
	var source *pa.Turn
	for i := range export.Turns {
		t := export.Turns[i]
		if t.ID == message.TurnID {
			if source != nil {
				return nil, runtimeFailure(pa.Invalid, "ambiguous_quote_turn")
			}
			source = &t
		}
	}
	if source == nil {
		return nil, runtimeFailure(pa.ContextStale, "quote_provenance")
	}
	if source.Room != nil {
		return nil, runtimeFailure(pa.ScopeDenied, "quote_turn")
	}
	if !sameSessionOwner(source.Fence, fence) {
		return nil, runtimeFailure(pa.ScopeDenied, "quote_turn")
	}
	provenance, err := turnProvenance(export, *source)
	if err != nil {
		return nil, err
	}
	sourceIDs := []string{message.ID, source.ID, source.MessageID}
	if provenance.host.ID != source.ID {
		sourceIDs = append(sourceIDs, provenance.host.ID, provenance.host.MessageID)
	}
	for _, sourceID := range sourceIDs {
		if slices.Contains(memory.ForgottenSourceIDs, sourceID) {
			return nil, runtimeFailure(pa.ContextStale, "forgotten_quote")
		}
	}
	// An acknowledged unknown turn keeps the same provenance doubt.
	effectUnknown := turnEffectUnknown(*source) || turnEffectUnknown(provenance.host)
	if memory.ForgottenThrough > 0 && (provenance.memoryRevision < memory.ForgottenThrough || effectUnknown) {
		if effectUnknown || !freshWorkResult(export, *source, reviewKey, id, memory) {
			return nil, runtimeFailure(pa.ContextStale, "quote_memory_revision")
		}
	}
	if provenance.memoryRevision > memory.Revision || source.MemoryRevision > memory.Revision {
		return nil, runtimeFailure(pa.ContextStale, "quote_memory_revision")
	}
	return promptQuoteText(export, *message, fence)
}

func turnEffectUnknown(t pa.Turn) bool {
	return t.State == pa.TurnUnknown || t.Failure != nil && t.Failure.Code == pa.ExecutionEffectUnknown
}

type resolvedTurnProvenance struct {
	host           pa.Turn
	fence          pa.Fence
	memoryRevision int64
}

// turnProvenance resolves the turn, binding fence, and memory revision that
// actually executed a message's turn. A steered follow-up settles directly
// from queued to succeeded with JoinedTurnID naming the running turn it
// entered, so it keeps MemoryRevision == 0; its execution provenance belongs
// to that host turn's steer-time attempt. Because restarted turns forbid new
// steers (RestartReadOnlyTurn) and MaxTurnRestartAttempts == 1, a restarted
// host's steer-time fence and memory revision come from its RestartFrom
// binding rather than the post-restart re-captured fields.
func turnProvenance(export Export, source pa.Turn) (resolvedTurnProvenance, error) {
	if source.JoinedTurnID == "" {
		return resolvedTurnProvenance{host: source, fence: source.Fence, memoryRevision: source.MemoryRevision}, nil
	}
	if source.State != pa.TurnSucceeded || source.Failure != nil {
		return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
	}
	var target *pa.Turn
	for i := range export.Turns {
		t := export.Turns[i]
		if t.ID == source.JoinedTurnID {
			if target != nil {
				return resolvedTurnProvenance{}, runtimeFailure(pa.Invalid, "ambiguous_quote_turn")
			}
			target = &t
		}
	}
	if target == nil || target.ID == source.ID || target.JoinedTurnID != "" {
		return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
	}
	if target.Room != nil || !sameSessionOwner(target.Fence, source.Fence) {
		return resolvedTurnProvenance{}, runtimeFailure(pa.ScopeDenied, "quote_turn")
	}
	if target.StartedAt == nil || target.State == pa.TurnQueued || target.State == pa.TurnAccepted || target.Origin == pa.CompactOrigin {
		return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
	}
	var fence pa.Fence
	var memoryRevision int64
	if target.RestartAttempts == 0 {
		if target.RestartFrom != (pa.Fence{}) {
			return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
		}
		fence = target.Fence
		memoryRevision = target.MemoryRevision
	} else {
		if target.RestartAttempts != 1 || target.RestartFrom == (pa.Fence{}) {
			return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
		}
		if !sameSessionOwner(target.RestartFrom, source.Fence) {
			return resolvedTurnProvenance{}, runtimeFailure(pa.ScopeDenied, "quote_turn")
		}
		var binding *pa.ExecutionBinding
		for i := range export.Bindings {
			b := export.Bindings[i]
			if b.Fence.BindingID == target.RestartFrom.BindingID {
				if binding != nil {
					return resolvedTurnProvenance{}, runtimeFailure(pa.Invalid, "ambiguous_quote_turn")
				}
				binding = &b
			}
		}
		if binding == nil || binding.Fence != target.RestartFrom || binding.MemoryRevision <= 0 {
			return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
		}
		fence = binding.Fence
		memoryRevision = binding.MemoryRevision
	}
	if source.MemoryRevision != 0 && source.MemoryRevision != memoryRevision {
		return resolvedTurnProvenance{}, runtimeFailure(pa.ContextStale, "quote_provenance")
	}
	return resolvedTurnProvenance{host: *target, fence: fence, memoryRevision: memoryRevision}, nil
}

// createdAfterForget reports whether the message's creation event follows
// the memory change that first reached forgottenThrough. Missing events
// prove nothing, so they answer false once anything was forgotten.
func createdAfterForget(events []pa.Event, messageID string, forgottenThrough int64) bool {
	created, forgot := int64(0), int64(0)
	for _, e := range events {
		switch {
		case e.Kind == pa.MessageCreated && e.Message != nil && e.Message.ID == messageID && created == 0:
			created = e.Seq
		case e.Kind == pa.MemoryChanged && e.Memory != nil && e.Memory.ForgottenThrough >= forgottenThrough && forgot == 0:
			forgot = e.Seq
		}
	}
	if created == 0 {
		return false
	}
	return forgottenThrough <= 0 || forgot > 0 && created > forgot
}

func promptQuoteText(export Export, message pa.Message, fence pa.Fence) (*PromptQuote, error) {
	if message.Output != nil && message.Output.ArtifactID != "" {
		id := message.Output.ArtifactID
		title := message.Output.Name
		roomTurns := pa.RoomTurnIDs(export.Turns)
		for i := len(export.Messages) - 1; i >= 0; i-- {
			candidate := export.Messages[i]
			if candidate.Output != nil && candidate.Output.ArtifactID == id && !roomTurns[candidate.TurnID] && sameSessionOwner(candidate.Fence, fence) {
				title = candidate.Output.Name
				break
			}
		}
		if renamed, ok := export.ArtifactTitles[id]; ok {
			title = renamed.Title
		}
		text := fmt.Sprintf("The user's message is about your artifact %q (id %q). Use list_artifacts to find its current HTML. When revising it, publish the updated HTML with the same artifact id.", title, id)
		if err := pa.ValidateMessage(text); err != nil {
			return nil, err
		}
		return &PromptQuote{MessageID: message.ID, Text: text}, nil
	}
	text := pa.PromptText(message)
	if text == "" {
		for i, file := range message.Files {
			if i > 0 {
				text += " · "
			}
			text += file.Name
		}
	}
	if strings.TrimSpace(text) == "" && len(message.Attachments) > 0 {
		text = "[Image attachment / 圖片附件]"
	}
	if err := pa.ValidateUserMessage(text); err != nil {
		return nil, err
	}
	return &PromptQuote{MessageID: message.ID, Text: text}, nil
}

func (ar *attemptRunner) finishLocked(ctx context.Context, a *runtimeActor, t pa.Turn, state pa.TurnState, text string, cause error) error {
	return ar.finishWithContextLocked(ctx, a, t, state, text, text, cause, pa.ContextSample{})
}

// text is the chat's fallback reply; answer is what a correlated Bot reply
// or a forwarded decision carries to the requester.
func (ar *attemptRunner) finishWithContextLocked(ctx context.Context, a *runtimeActor, t pa.Turn, state pa.TurnState, text, answer string, cause error, usage pa.ContextSample) error {
	for {
		err := ar.finishOnceLocked(ctx, a, t, state, text, answer, cause, usage)
		if !collaborationAggregateConflict(err) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Rebuild only this uncommitted terminal mutation from current facts.
		// This does not reopen, Send, or repeat any native effect.
	}
}

func (ar *attemptRunner) collectFinishMessages(a *runtimeActor, bot pa.Bot, export Export, t pa.Turn, state pa.TurnState, text string) ([]pa.Message, bool, error) {
	var messages []pa.Message
	silentRoutine := false
	if t.Failure != nil && t.Failure.Field == pa.RoutineRestartInterrupted {
		messages = append(messages, pa.Message{ID: "routine-interrupted-" + t.ID, Fence: t.Fence, TurnID: t.ID, Kind: pa.NoticeMessage, At: ar.o.Clock(),
			Text:   "A restart interrupted the scheduled task. Its result could not be confirmed.",
			Notice: &pa.NoticeRef{Key: pa.RoutineRestartInterrupted}})
	}
	if state == pa.TurnSucceeded && (t.Origin != pa.BotRequestOrigin || t.ExchangeSupplement) {
		var explicit []string
		for _, m := range export.Messages {
			if m.TurnID == t.ID && m.Kind == pa.AssistantMessage && (m.Output == nil || !m.Output.Quiet) {
				explicit = append(explicit, m.ID)
			}
		}
		if t.RoutineRunID != "" {
			runs := export.RoutineRuns
			if ownerKey := routineOwnerKey(context.Background(), ar.o.Repository, bot.Key); ownerKey != bot.Key {
				if ownerExport, err := ar.o.Repository.Export(context.Background(), ownerKey); err == nil {
					runs = ownerExport.RoutineRuns
				}
			}
			for _, run := range runs {
				if run.ID == t.RoutineRunID && pa.IsLeadCheckIn(run.RoutineID) && len(explicit) == 0 && pa.IsRoomPass(text) {
					silentRoutine = true
					break
				}
			}
		}
		if final, ok := pa.VisibleReply(explicit, text, false); ok && !silentRoutine {
			if err := pa.ValidateMessage(final); err != nil {
				return nil, false, err
			}
			messages = append(messages, pa.Message{ID: "reply-" + t.ID, Fence: t.Fence, TurnID: t.ID, Kind: pa.AssistantMessage, Text: final, At: ar.o.Clock()})
		}
	}
	if state == pa.TurnSucceeded {
		if notice := attemptSwitchNotice(export, t, bot.Agent, bot.LoginProfile); notice != "" {
			messages = append(messages, pa.Message{ID: "switch-" + t.ID, Fence: t.Fence, TurnID: t.ID, Kind: pa.NoticeMessage, Text: notice, At: ar.o.Clock()})
		}
		if a.compacted != nil && a.compacted.TurnID == t.ID {
			messages = append(messages, *a.compacted)
		}
	}
	return messages, silentRoutine, nil
}

func (ar *attemptRunner) settleFinishPermissions(export Export, t pa.Turn, state pa.TurnState) ([]pa.PermissionOffer, []pa.Event, error) {
	var permissions []pa.PermissionOffer
	var events []pa.Event
	for _, offer := range export.Permissions {
		if offer.TurnID != t.ID || offer.State != pa.PermissionPending {
			continue
		}
		if offer.Fence != t.Fence {
			return nil, nil, runtimeFailure(pa.ScopeDenied, "terminal_permission")
		}
		offer.State = terminalPermissionState(offer, state, ar.o.Clock())
		permissions = append(permissions, offer)
		p := offer
		events = append(events, pa.Event{Fence: t.Fence, Kind: pa.PermissionAnswered, Permission: &p})
	}
	return permissions, events, nil
}

func hasNativeTurnReaction(export Export, bot pa.Bot, t pa.Turn) bool {
	for _, record := range export.Reactions {
		if record.MessageID == t.MessageID && record.Actor.Kind == "bot" && record.Actor.Bot != nil && *record.Actor.Bot == bot.Key && len(record.Actor.Emojis) == 1 {
			for _, receipt := range export.Receipts {
				if receipt.Command.Operation == pa.ReactOperation && strings.HasPrefix(receipt.Command.IdempotencyKey, "native-react-"+t.ID+"-") && receipt.ResourceID == t.MessageID && receipt.State == pa.EffectDelivered {
					return true
				}
			}
		}
	}
	return false
}

func (ar *attemptRunner) resolveFinishRoutine(ctx context.Context, key pa.BotKey, export *Export, t pa.Turn, state pa.TurnState) (*pa.RoutineRun, *pa.Routine, error) {
	if t.RoutineRunID == "" {
		return nil, nil, nil
	}
	ownerKey := routineOwnerKey(ctx, ar.o.Repository, key)
	ownerExport := export
	if ownerKey != key {
		loaded, err := ar.o.Repository.Export(ctx, ownerKey)
		if err != nil {
			return nil, nil, err
		}
		ownerExport = &loaded
	} else if export.Bot.Key == (pa.BotKey{}) {
		loaded, err := ar.o.Repository.Export(ctx, key)
		if err != nil {
			return nil, nil, err
		}
		*export = loaded
	}
	var run *pa.RoutineRun
	for _, v := range ownerExport.RoutineRuns {
		if v.ID == t.RoutineRunID {
			copy := v
			copy.State = state
			copy.NotStartedProved = false
			at := ar.o.Clock()
			copy.FinishedAt = &at
			copy.Published = state != pa.TurnUnknown
			run = &copy
			break
		}
	}
	if run == nil {
		return nil, nil, runtimeFailure(pa.NotFound, "routine_run")
	}
	var routine *pa.Routine
	if run.Source == "follow_up" {
		for _, d := range export.Routines {
			if d.ID == run.RoutineID && !d.Deleted {
				d.Deleted, d.Enabled = true, false
				d.AdvanceDefinitionVersion()
				routine = &d
				break
			}
		}
	}
	return run, routine, nil
}

func (ar *attemptRunner) finishOnceLocked(ctx context.Context, a *runtimeActor, t pa.Turn, state pa.TurnState, text, answer string, cause error, usage pa.ContextSample) error {
	bot, err := ar.o.Repository.Bot(ctx, a.key)
	if err != nil {
		return err
	}
	c, err := ar.o.Repository.Conversation(ctx, a.key, bot.ConversationID)
	if err != nil {
		return err
	}
	var export Export
	if state == pa.TurnSucceeded || t.State == pa.TurnRunning || t.State == pa.TurnWaitingPermission || t.State == pa.TurnUnknown {
		export, err = ar.o.Repository.Export(ctx, a.key)
		if err != nil {
			return err
		}
	}
	if state == pa.TurnSucceeded && t.Network != nil {
		if ar.o.NetworkCheck == nil {
			state, cause = pa.TurnUnknown, runtimeFailure(pa.Unsupported, "network_gate")
		} else if e := ar.o.NetworkCheck(ctx, t); e != nil {
			state, cause = pa.TurnUnknown, e
		}
	}
	if state == pa.TurnSucceeded {
		if err = pa.CheckFence(t.Fence, currentFence(bot, c)); err != nil {
			return err
		}
	}
	var clearLimitAgent pa.Agent
	var clearLimitProfile string
	if limit := turnEngineLimit(bot, export, t, cause); limit != nil {
		if bot.EngineLimit != nil && !limit.NewPeriod(bot.EngineLimit, ar.o.Clock()) && limit.ResetAt == nil {
			limit.ResetAt = bot.EngineLimit.ResetAt
		}
		bot.EngineLimit = limit
		if t.Origin == pa.BotRequestOrigin {
			answer = limit.RequestReply(replyLanguage(*ar.o), state == pa.TurnFailed)
		}
	} else if state == pa.TurnSucceeded && t.Origin != pa.CompactOrigin {
		agent, profile := turnIdentity(bot, export, t)
		if bot.EngineLimit.MatchesIdentity(agent, profile, bot.Agent, bot.LoginProfile) {
			bot.EngineLimit = nil
		}
		if agent.Valid() {
			clearLimitAgent, clearLimitProfile = agent, profile
		}
	}
	failure := ar.finishFailure(a, t, state, cause)
	chatState := state
	if failure != nil && (failure.Field == pa.RoutineRestartInterrupted || (state == pa.TurnUnknown && failure.Field == "acknowledged")) {
		// The process is closed. The execution receipt keeps EffectUnknown,
		// while the turn settles as failed so the chat queue is not blocked.
		chatState = pa.TurnFailed
	}
	if t, err = t.Finish(chatState, failure); err != nil {
		return err
	}
	if c.ActiveTurnID == t.ID {
		c.ActiveTurnID = ""
		c.ContextUsage = usage
	}
	messages, silentRoutine, err := ar.collectFinishMessages(a, bot, export, t, state, text)
	if err != nil {
		return err
	}
	permissions, permEvents, err := ar.settleFinishPermissions(export, t, state)
	if err != nil {
		return err
	}
	events := append([]pa.Event{{Fence: t.Fence, Kind: pa.TurnUpdated, Turn: &t}}, permEvents...)
	for i := range messages {
		events = append(events, pa.Event{Fence: t.Fence, Kind: pa.MessageCreated, Message: &messages[i]})
	}
	if state == pa.TurnSucceeded && len(messages) == 0 && text == "" && !hasNativeTurnReaction(export, bot, t) {
		trace := pa.Trace{TurnID: t.ID, Category: "no_visible_reply", Complete: true}
		events = append(events, pa.Event{Fence: t.Fence, Kind: pa.TraceUpdated, Trace: &trace})
	}
	run, routine, err := ar.resolveFinishRoutine(ctx, a.key, &export, t, state)
	if err != nil {
		return err
	}
	effect := pa.EffectDelivered
	if state == pa.TurnUnknown {
		effect = pa.EffectUnknown
	} else if state != pa.TurnSucceeded {
		effect = pa.EffectFailed
	}
	clearRest, clearProfile := pa.Agent(""), ""
	if len(t.Attempts) > 0 {
		last := t.Attempts[len(t.Attempts)-1]
		if state == pa.TurnSucceeded {
			clearRest = last.Agent
		}
		clearProfile = last.LoginProfile
	}
	cmd := runtimeCommand(a.key, pa.SendOperation, "runtime-finish-"+t.ID, t)
	m := Mutation{
		QuietCompletion: silentRoutine, ClearLoginProfile: clearProfile, ClearAgentRest: clearRest,
		ClearEngineLimitAgent: clearLimitAgent, ClearEngineLimitProfile: clearLimitProfile,
		Command: cmd, Conversation: &c, Turn: &t, Routine: routine, RoutineRun: run,
		Messages: messages, Permissions: permissions,
		Receipt: pa.Receipt{State: effect, ResourceID: t.ID}, Events: events,
	}
	if t.ExchangeID != "" && !t.ExchangeSupplement {
		p, err := collaborationRepo(ar.o.Repository)
		if err != nil {
			return err
		}
		if m, err = prepareMutation(ctx, *ar.o, bot, m); err != nil {
			return err
		}
		_, err = p.FinishExchange(ctx, m, answer)
		if err != nil {
			return err
		}
	} else if t.Room != nil {
		if err = ar.rooms.finishRoomTurn(ctx, bot, m, text); err != nil {
			return err
		}
	} else if _, err = mutateBot(ctx, *ar.o, bot, m); err != nil {
		return err
	}
	if t.DecisionExchangeID != "" {
		return ar.decisions.forwardDecision(ctx, bot.Key, t, answer)
	}
	return nil
}

// finishFailure is the failure a turn ends with, or nil when nothing failed.
// An unknown outcome keeps a planned restart's recovery marker, and a turn
// whose steer was in flight says so; other failures keep allowlisted
// diagnostics without changing their effect state.
func (ar *attemptRunner) finishFailure(a *runtimeActor, t pa.Turn, state pa.TurnState, cause error) *pa.Failure {
	if cause == nil {
		return nil
	}
	detail := executionFailureDetail(cause)
	if limit, _ := promptLimit(cause); limit != nil && limit.LimitCode() != "" {
		return &pa.Failure{Code: limit.LimitCode(), Detail: detail}
	}
	wasSteering := t.Steering
	field := "execution"
	if state == pa.TurnUnknown {
		retained := ar.pool.actorRetained(a)
		field = ar.pool.unknownField()
		if field == RestartField && !retained && a.sessionState.handle() == nil && !a.sessionState.isOpening() && !wasSteering {
			switch {
			case t.RoutineRunID != "" && t.StartedAt != nil:
				return &pa.Failure{Code: pa.ExecutionEffectUnknown, Field: pa.RoutineRestartInterrupted}
			case restartOrigin(t):
				field = RestartConfirmedField
			}
		}
	}
	// Preserve a planned restart's recovery marker. Other interruptions
	// retain allowlisted diagnostics without changing their effect state.
	if field == "execution" {
		field = executionFailureField(cause)
	}
	if state == pa.TurnUnknown && wasSteering {
		field = pa.SteerUnknownField
	}
	return &pa.Failure{Code: pa.Code(cause), Field: field, Detail: detail}
}

func turnEngineLimit(bot pa.Bot, export Export, t pa.Turn, cause error) *pa.EngineLimit {
	failure, _ := promptLimit(cause)
	if failure == nil || failure.LimitCode() == "" {
		return nil
	}
	agent, profile := turnIdentity(bot, export, t)
	return &pa.EngineLimit{Code: failure.LimitCode(), Agent: agent, LoginProfile: pa.EngineLimitProfile(profile), ResetAt: failure.ResetAt}
}

func turnAgent(bot pa.Bot, export Export, t pa.Turn) pa.Agent {
	agent, _ := turnIdentity(bot, export, t)
	return agent
}

func turnIdentity(bot pa.Bot, export Export, t pa.Turn) (pa.Agent, string) {
	if len(t.Attempts) > 0 {
		last := t.Attempts[len(t.Attempts)-1]
		if last.Agent.Valid() {
			return last.Agent, last.LoginProfile
		}
	}
	for _, binding := range export.Bindings {
		if binding.Fence == t.Fence && binding.Agent.Valid() {
			return binding.Agent, binding.LoginProfile
		}
	}
	return bot.Agent, bot.LoginProfile
}

func activeAttemptIdentity(ctx context.Context, repo Repository, key pa.BotKey, bot pa.Bot, bindingID string, t pa.Turn) (pa.Agent, string) {
	if len(t.Attempts) > 0 {
		last := t.Attempts[len(t.Attempts)-1]
		if last.Agent.Valid() {
			return last.Agent, last.LoginProfile
		}
	}
	if bindingID != "" {
		if binding, err := repo.Binding(ctx, key, bindingID); err == nil && binding.Agent.Valid() {
			return binding.Agent, binding.LoginProfile
		}
	}
	return bot.Agent, bot.LoginProfile
}
