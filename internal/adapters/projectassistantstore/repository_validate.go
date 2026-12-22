package projectassistantstore

import (
	"reflect"
	"strings"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func validEffect(s pa.EffectState) bool {
	switch s {
	case pa.EffectAccepted, pa.EffectExecuting, pa.EffectUnknown, pa.EffectDelivered, pa.EffectObserved, pa.EffectRead, pa.EffectFailed:
		return true
	}
	return false
}
func applyMutation(a *aggregate, m app.Mutation) error {
	if m.Bot != nil {
		b := *m.Bot
		if b.Key != m.Command.Key {
			return failure(pa.ScopeDenied, "bot")
		}
		if m.ExpectedVersion > 0 && (b.Project != a.Bot.Project || b.ConversationID != a.Bot.ConversationID) {
			return failure(pa.ScopeDenied, "immutable_bot")
		}
		if m.ExpectedVersion > 0 && (!b.CreatedAt.Equal(a.Bot.CreatedAt) || b.Instructions.Revision < a.Bot.Instructions.Revision || (b.Instructions != a.Bot.Instructions || b.Agent != a.Bot.Agent) && b.Instructions.Revision <= a.Bot.Instructions.Revision) {
			return failure(pa.StaleVersion, "bot_instructions")
		}
		if m.ExpectedVersion > 0 && b.Agent != a.Bot.Agent {
			for id, binding := range a.Bindings {
				if binding.Agent == a.Bot.Agent && binding.PrimarySupersededAt == 0 {
					binding.PrimarySupersededAt = b.Instructions.Revision
					a.Bindings[id] = binding
				}
			}
		}
		if m.ExpectedVersion > 0 && (b.Agent != a.Bot.Agent || b.LoginProfile != a.Bot.LoginProfile) {
			b.EngineLimit = nil
		}
		b.SettingsVersion = a.Bot.SettingsVersion
		previous, proposed := a.Bot, b
		previous.Version, proposed.Version = 0, 0
		previous.EngineLimit, proposed.EngineLimit = nil, nil
		previous.UpdatedAt, proposed.UpdatedAt = time.Time{}, time.Time{}
		if m.ExpectedVersion > 0 && !reflect.DeepEqual(previous, proposed) {
			b.SettingsVersion = max(1, a.Bot.SettingsVersion) + 1
		}
		a.Bot = b
	}
	a.Bot.Version = m.ExpectedVersion + 1
	if m.Conversation != nil {
		if m.ExpectedVersion > 0 && m.Conversation.ID != a.Conversation.ID {
			return failure(pa.ScopeDenied, "conversation")
		}
		if m.Conversation.Generation < a.Conversation.Generation || m.Conversation.LastMessageSeq < a.Conversation.LastMessageSeq {
			return failure(pa.StaleGeneration, "conversation")
		}
		if m.ExpectedVersion > 0 && m.Conversation.BindingID != a.Conversation.BindingID && m.Conversation.Generation <= a.Conversation.Generation {
			return failure(pa.StaleGeneration, "binding_generation")
		}
		if m.Conversation.SessionResetGeneration < a.Conversation.SessionResetGeneration ||
			m.Conversation.SessionResetGeneration > m.Conversation.Generation ||
			m.Conversation.SessionResetAfter < a.Conversation.SessionResetAfter ||
			m.Conversation.SessionResetAfter > m.Conversation.LastMessageSeq {
			return failure(pa.StaleGeneration, "session_boundary")
		}
		a.Conversation = *m.Conversation
	}
	if a.Memory.Revision == 0 {
		a.Memory = pa.MemoryRevision{Key: a.Bot.Key, Project: a.Bot.Project, Revision: 1}
	}
	if m.Binding != nil {
		b := *m.Binding
		old, exists := a.Bindings[b.Fence.BindingID]
		if b.PrimarySupersededAt != 0 && (!exists || b.PrimarySupersededAt != old.PrimarySupersededAt) {
			return failure(pa.ScopeDenied, "binding_primary_history")
		}
		if exists {
			b.PrimarySupersededAt = old.PrimarySupersededAt
		}
		if old, ok := a.Bindings[b.Fence.BindingID]; ok && (old.Fence != b.Fence || old.Agent != b.Agent || old.SessionSlot != b.SessionSlot || old.Revoked && !b.Revoked) {
			return failure(pa.StaleGeneration, "binding")
		}
		a.Bindings[b.Fence.BindingID] = b
	}
	for _, id := range m.AcknowledgeUnknown {
		t, ok := a.Turns[id]
		if !ok || t.State != pa.TurnUnknown || t.Fence.ConversationID != a.Conversation.ID || a.Conversation.ActiveTurnID == id {
			return failure(pa.StaleVersion, "inspect_interrupted_turn")
		}
		a.Turns[id] = t.AcknowledgeUnknown()
	}
	previous := turnStateBefore(*a, m.Turn)
	if m.Turn != nil {
		if err := applyTurnMutation(a, m, *m.Turn); err != nil {
			return err
		}
	}
	if msg := m.QueuedMessageEdit; msg != nil {
		t := a.Turns[msg.TurnID]
		if m.Command.Operation != pa.QueueEditOperation || m.Turn == nil || m.Turn.ID != t.ID ||
			t.State != pa.TurnQueued || t.QueueEditID != "" || msg.ID != t.MessageID || msg.Kind != pa.UserMessage ||
			msg.Seq < 1 || msg.Seq > int64(len(a.Messages)) {
			return failure(pa.ScopeDenied, "queued_message")
		}
		old := a.Messages[msg.Seq-1]
		old.Text = msg.Text
		if !reflect.DeepEqual(old, *msg) {
			return failure(pa.ScopeDenied, "queued_message")
		}
		a.Messages[msg.Seq-1] = *msg
	}
	if err := appendMessages(a, m, previous); err != nil {
		return err
	}
	a.Conversation.LastMessageSeq = int64(len(a.Messages))
	for _, p := range m.Permissions {
		// Only a pending offer changes state, except that an answer recorded as
		// unknown before its native write becomes resolved once delivered.
		delivered := func(old pa.PermissionOffer) bool {
			return old.State == pa.PermissionUnknown && p.State == pa.PermissionResolved && old.SelectedOptionID == p.SelectedOptionID
		}
		if old, ok := a.Permissions[p.ID]; ok && (old.Fence != p.Fence || old.TurnID != p.TurnID || old.NativeRequestID != p.NativeRequestID || !reflect.DeepEqual(old.Options, p.Options) || old.State != pa.PermissionPending && old.State != p.State && !delivered(old)) {
			return failure(pa.StaleVersion, "permission")
		}
		a.Permissions[p.ID] = p
	}
	for _, w := range m.WorkLinks {
		if old, ok := a.WorkLinks[w.ID]; ok && (old.Fence != w.Fence || old.TurnID != w.TurnID || old.TaskID != w.TaskID) {
			return failure(pa.ScopeDenied, "work")
		}
		// WorkLink is a projection of trusted application/broker facts, not
		// an authorization to replay the dispatch. Later evidence may resolve
		// an unknown result or attach a Board link. The original command's
		// unknown receipt remains immutable and is still checked before this
		// mutation; scope, task ownership and aggregate CAS remain enforced.
		a.WorkLinks[w.ID] = w
	}
	// Memory changes require the provenance-aware Save/Forget entry points.
	if m.Memory != nil && !reflect.DeepEqual(*m.Memory, a.Memory) {
		return failure(pa.Invalid, "use_memory_port")
	}
	return nil
}
func validateStoredBotSettings(b pa.Bot) error {
	if b.BackgroundThreads < 0 || b.BackgroundThreads > pa.MaxBackgroundThreads {
		return failure(pa.Invalid, "background_threads")
	}
	if err := pa.ValidateRuntimeSettings(b.RuntimeSettings); err != nil {
		return err
	}
	if b.Notify != "" && b.Notify != "on" && b.Notify != "off" {
		return failure(pa.Invalid, "notify")
	}
	if b.WorkReview != "" && b.WorkReview != "on" && b.WorkReview != "off" {
		return failure(pa.Invalid, "work_review")
	}
	if !b.ReplyInput.Valid() {
		return failure(pa.Invalid, "reply_input")
	}
	return nil
}

func applyTurnMutation(a *aggregate, m app.Mutation, t pa.Turn) error {
	// A rollback can leave a newer reason in storage. Validate new values
	// only, so touching this turn or another one can preserve old data.
	old, exists := a.Turns[t.ID]
	if t.SteerFallback != old.SteerFallback && (!t.SteerFallback.Valid() || t.SteerFallback != "" && t.State != pa.TurnQueued) {
		return failure(pa.Invalid, "steer_fallback")
	}
	if exists {
		if old.Origin != t.Origin || old.ExchangeID != t.ExchangeID || old.Hops != t.Hops {
			return failure(pa.ScopeDenied, "turn_origin")
		}
		if m.Command.Operation == pa.QueueEditOperation {
			if t.State != pa.TurnQueued || old.State != pa.TurnQueued || old.StartedAt != nil ||
				(old.QueueEditID == "") == (t.QueueEditID == "") {
				return failure(pa.StaleVersion, "queue_edit")
			}
		} else if t.State == pa.TurnQueued && t.QueueEditID != old.QueueEditID ||
			t.State != pa.TurnQueued && t.QueueEditID != "" ||
			old.QueueEditID != "" && (t.State == pa.TurnRunning || t.State == pa.TurnSucceeded) {
			return failure(pa.StaleVersion, "queue_edit")
		}
		if err := checkAttemptAppend(old, t); err != nil {
			return err
		}
		capture := old.State == pa.TurnQueued && t.State == pa.TurnRunning
		switching := old.State == pa.TurnRunning && t.State == pa.TurnRunning && pa.SafeAttemptClosed(old) && len(t.Attempts) == len(old.Attempts)+1 && t.Attempts[len(t.Attempts)-1].Stage == pa.AttemptOpening
		if old.Fence.Key != t.Fence.Key || old.Fence.Project != t.Fence.Project || old.Fence.ConversationID != t.Fence.ConversationID || old.MessageID != t.MessageID || old.RoutineRunID != t.RoutineRunID || old.IdempotencyKey != t.IdempotencyKey || !capture && ((!switching && old.Fence != t.Fence) || old.Instructions != t.Instructions || old.MemoryRevision != t.MemoryRevision) {
			return failure(pa.ScopeDenied, "turn_snapshot")
		}
		if (capture || switching) && (t.Fence.BindingID != a.Conversation.BindingID || t.Fence.Generation != a.Conversation.Generation || t.Instructions != a.Bot.Instructions || t.MemoryRevision != a.Memory.Revision) {
			return failure(pa.ContextStale, "turn_capture")
		}
		retryNotStarted := m.RoutineNotStarted && m.RoutineRun != nil && m.RoutineRun.ID == t.RoutineRunID && old.State == pa.TurnRunning && t.State == pa.TurnQueued && m.RoutineRun.NotStartedProved && m.RoutineRun.State == pa.TurnQueued && len(old.Attempts) == 0
		routineRetry := old.State == pa.TurnRunning && t.State == pa.TurnQueued
		restart := (old.State == pa.TurnRunning || old.State == pa.TurnWaitingPermission) && pa.RestartRecoveryQueued(t) && t.RestartAttempts == old.RestartAttempts+1 && a.Conversation.ActiveTurnID == ""
		if !pa.TurnMoveAllowed(old, t) || routineRetry && !retryNotStarted && !restart ||
			(t.RestartAttempts != old.RestartAttempts || t.RestartFrom != old.RestartFrom) && !restart || restart && t.RestartFrom != old.Fence {
			return failure(pa.StaleVersion, "turn_state")
		}
		// The running turn may end while the agent answers a steer, so a
		// joined turn names any turn of this conversation that started.
		joined := old.State == pa.TurnQueued && t.State == pa.TurnSucceeded
		target, found := a.Turns[t.JoinedTurnID]
		if joined && (t.JoinedTurnID == t.ID || !found || target.StartedAt == nil || target.Fence.ConversationID != t.Fence.ConversationID) || !joined && t.JoinedTurnID != old.JoinedTurnID {
			return failure(pa.ScopeDenied, "turn_joined")
		}
	} else if t.RestartAttempts != 0 || t.RestartFrom != (pa.Fence{}) {
		return failure(pa.Invalid, "restart_attempts")
	}
	a.Turns[t.ID] = t
	return nil
}

func validateAggregate(a aggregate) error {
	if err := validateAggregateHeader(a); err != nil {
		return err
	}
	check := aggregateFenceChecker(a)
	if err := validateAggregateBindings(a, check); err != nil {
		return err
	}
	if err := validateAggregateTurns(a, check); err != nil {
		return err
	}
	ids, messageFacts, err := validateAggregateMessages(a, check)
	if err != nil {
		return err
	}
	if err := validateAggregateTurnMessagesAndContext(a, messageFacts); err != nil {
		return err
	}
	if err := validateAggregatePermissionsAndWork(a, check, ids); err != nil {
		return err
	}
	return validateAggregateMemoryAndCursors(a)
}

func aggregateFenceChecker(a aggregate) func(pa.Fence) error {
	b, c := a.Bot, a.Conversation
	return func(f pa.Fence) error {
		if f.Key != b.Key || f.Project != b.Project || f.ConversationID != c.ID {
			return failure(pa.ScopeDenied, "fact")
		}
		if f.Generation < 0 || f.Generation > c.Generation {
			return failure(pa.StaleGeneration, "fact")
		}
		if f.BindingID == "" {
			if f.Generation != 0 {
				return failure(pa.Invalid, "binding")
			}
			return nil
		}
		binding, ok := a.Bindings[f.BindingID]
		if !ok || binding.Fence != f {
			return failure(pa.ScopeDenied, "binding")
		}
		return nil
	}
}

func validateAggregateHeader(a aggregate) error {
	if a.BackgroundOwner != nil && (a.BackgroundOwner.MachineID != a.Bot.Key.MachineID ||
		*a.BackgroundOwner == a.Bot.Key || a.BackgroundOwner.BotID == "" || !a.Bot.Hidden || a.Bot.ManageTeam) {
		return failure(pa.ScopeDenied, "background_owner")
	}
	for id, t := range a.ArtifactTitles {
		if id != t.ArtifactID || !pa.ArtifactTitle(t.Title) || t.Version < 2 {
			return failure(pa.Invalid, "artifact_title")
		}
		found := false
		for i := len(a.Messages) - 1; i >= 0; i-- {
			o := a.Messages[i].Output
			if o != nil && o.ArtifactID == id {
				found = o.ID == t.OutputID
				break
			}
		}
		if !found {
			return failure(pa.ScopeDenied, "artifact_title")
		}
	}
	b := a.Bot
	if err := validateStoredBotSettings(b); err != nil {
		return err
	}
	if b.Key.MachineID == "" || b.Key.BotID == "" || b.Project.MachineID != b.Key.MachineID || b.ConversationID == "" || b.Version < 1 {
		return failure(pa.Invalid, "bot")
	}
	if err := pa.ValidateCreate(pa.CreateBot{Target: pa.ProjectSelection{MachineID: b.Key.MachineID, ProjectID: b.Project.ProjectID}, Name: b.Name, Appearance: b.Appearance, Agent: b.Agent, PermissionPolicy: b.PermissionPolicy, Mode: b.Mode, FallbackAgents: b.FallbackAgents.Agents(), Instructions: b.Instructions.Text}, pa.ProjectResolution{Scope: b.Project, Directory: "host-resolved", Current: true, Available: true}); err != nil {
		return err
	}
	if len(b.FallbackSteps.Steps()) > 0 && len(b.FallbackAgents.Agents()) > 0 {
		return failure(pa.Invalid, "fallback_conflict")
	}
	if err := pa.ValidateFallbackSteps(pa.FallbackStep{Agent: b.Agent, LoginProfile: b.LoginProfile}, b.FallbackSteps.Steps()); err != nil {
		return err
	}
	if b.Instructions.Revision < 1 {
		return failure(pa.Invalid, "instructions_revision")
	}
	if err := pa.ValidateCreatedBy(b); err != nil {
		return err
	}
	c := a.Conversation
	if c.Key != b.Key || c.ID != b.ConversationID || c.Generation < 0 || c.LastMessageSeq != int64(len(a.Messages)) {
		return failure(pa.ScopeDenied, "conversation")
	}
	if (c.Generation == 0) != (c.BindingID == "") {
		return failure(pa.Invalid, "generation")
	}
	return nil
}

func validateAggregateBindings(a aggregate, check func(pa.Fence) error) error {
	b, c := a.Bot, a.Conversation
	if c.MainBindingID != "" {
		main, ok := a.Bindings[c.MainBindingID]
		if !ok || main.SessionSlot != "" {
			return failure(pa.ScopeDenied, "main_binding")
		}
	}
	if c.BindingID != "" {
		binding, ok := a.Bindings[c.BindingID]
		if !ok || binding.Fence.Generation != c.Generation {
			return failure(pa.StaleGeneration, "current_binding")
		}
	}
	for id, binding := range a.Bindings {
		if binding.PrimarySupersededAt != 0 && (binding.PrimarySupersededAt <= binding.InstructionRevision || binding.PrimarySupersededAt > b.Instructions.Revision) {
			return failure(pa.ScopeDenied, "binding_primary_history")
		}
		if binding.Agent != b.Agent {
			qualified := binding.PrimarySupersededAt != 0
			for _, turn := range a.Turns {
				for _, fact := range turn.Attempts {
					if fact.Agent == binding.Agent && fact.Fence == binding.Fence {
						qualified = true
					}
				}
			}
			if !qualified {
				return failure(pa.ScopeDenied, "binding_attempt")
			}
		}
		f := binding.Fence
		if id == "" || id != f.BindingID || !binding.Agent.Valid() || f.Generation < 1 || binding.MemoryRevision < 1 || binding.MemoryRevision > a.Memory.Revision || binding.InstructionRevision < 1 || binding.InstructionRevision > b.Instructions.Revision || binding.ForgottenThrough < 0 || binding.ForgottenThrough > binding.MemoryRevision {
			return failure(pa.Invalid, "binding")
		}
		if err := check(f); err != nil {
			return err
		}
	}
	return nil
}

func validateAggregateTurns(a aggregate, check func(pa.Fence) error) error {
	c := a.Conversation
	for id, t := range a.Turns {
		if err := pa.ValidateRoomTurn(t); err != nil {
			return err
		}
		if err := pa.ValidateTurnOrigin(t); err != nil {
			return err
		}
		if err := validateQueuedInput(t); err != nil {
			return err
		}
		// Send now can join an existing conversation without its own snapshot.
		steerUnknown := t.State == pa.TurnUnknown && t.StartedAt == nil && t.Failure != nil && t.Failure.Field == pa.SteerUnknownField
		queued := t.State == pa.TurnQueued || t.State == pa.TurnAccepted || t.State == pa.TurnCancelled || t.State == pa.TurnFailed || t.JoinedTurnID != "" || steerUnknown
		if id == "" || id != t.ID || t.MessageID == "" || t.IdempotencyKey == "" || t.MemoryRevision < 0 || t.MemoryRevision > a.Memory.Revision || !queued && (t.MemoryRevision < 1 || t.Instructions.Revision < 1) {
			return failure(pa.Invalid, "turn")
		}
		if t.Failure != nil && len(t.Failure.Detail) > pa.MaxFailureDetailBytes {
			return failure(pa.CapacityFull, "failure_detail")
		}
		if err := check(t.Fence); err != nil {
			return err
		}
		if err := checkAttemptFacts(t); err != nil {
			return err
		}
		for _, fact := range t.Attempts {
			if err := check(fact.Fence); err != nil {
				return err
			}
			binding := a.Bindings[fact.Fence.BindingID]
			if binding.Agent != fact.Agent || fact.Fence.Generation > t.Fence.Generation {
				return failure(pa.ScopeDenied, "attempt_binding")
			}
		}

		switch t.State {
		case pa.TurnAccepted, pa.TurnQueued, pa.TurnRunning, pa.TurnWaitingPermission,
			pa.TurnSucceeded, pa.TurnFailed, pa.TurnCancelled, pa.TurnUnknown:
		default:
			return failure(pa.Invalid, "turn_state")
		}
	}
	if c.ActiveTurnID != "" {
		t, ok := a.Turns[c.ActiveTurnID]
		if !ok || t.Fence.BindingID != c.BindingID || t.Fence.Generation != c.Generation {
			return failure(pa.ScopeDenied, "active_turn")
		}
	}
	return nil
}

func validateAggregateMessages(a aggregate, check func(pa.Fence) error) (map[string]bool, map[string]pa.Message, error) {
	b, c := a.Bot, a.Conversation
	ids := map[string]bool{}
	messageFacts := map[string]pa.Message{}
	inputOwners := map[string]bool{}
	for i, msg := range a.Messages {
		if len(msg.Reactions) != 0 {
			return nil, nil, failure(pa.Invalid, "reaction_journal_metadata")
		}
		if msg.Exchange != nil {
			x := msg.Exchange
			self := pa.ExchangeEndpoint{Key: b.Key, ConversationID: c.ID}
			worker := a.BackgroundOwner != nil && *a.BackgroundOwner == x.Target.Key &&
				(x.Recipient() == self || x.FollowUpWorkerTurn(a.Turns[msg.TurnID]))
			if x.ParticipantProject(b.Key) != b.Project || x.Source != self && x.Target != self && !worker || x.Source.Key == x.Target.Key {
				return nil, nil, failure(pa.ScopeDenied, "exchange_projection")
			}
		}
		if msg.ID == "" || ids[msg.ID] || msg.Seq != int64(i+1) {
			return nil, nil, failure(pa.Invalid, "message")
		}
		if msg.QuoteMessageID != "" && !ids[msg.QuoteMessageID] {
			return nil, nil, failure(pa.ScopeDenied, "quote")
		}
		ids[msg.ID] = true
		messageFacts[msg.ID] = msg
		if err := check(msg.Fence); err != nil {
			return nil, nil, err
		}
		if msg.TurnID != "" {
			t, ok := a.Turns[msg.TurnID]
			if !ok || t.Fence.Key != msg.Fence.Key || t.Fence.Project != msg.Fence.Project || t.Fence.ConversationID != msg.Fence.ConversationID || (msg.Kind != pa.UserMessage && t.MessageID != msg.ID && !t.HasExecutionFence(msg.Fence)) || msg.Fence.Generation > t.Fence.Generation {
				return nil, nil, failure(pa.ScopeDenied, "message_turn")
			}
		}
		switch msg.Kind {
		case pa.UserMessage, pa.AssistantMessage, pa.WorkMessage, pa.NoticeMessage:
		default:
			return nil, nil, failure(pa.Invalid, "message_kind")
		}
		for _, file := range msg.Files {
			if msg.Kind != pa.UserMessage || inputOwners[file.ID] {
				return nil, nil, failure(pa.ScopeDenied, "input_owner")
			}
			inputOwners[file.ID] = true
			if err := pa.ValidateInput(file); err != nil {
				return nil, nil, err
			}
		}
		if err := pa.ValidateInputSend(msg.Text, msg.Attachments, inputIDs(msg.Files)); err != nil {
			return nil, nil, err
		}
		if msg.Output != nil {
			if msg.Kind != pa.AssistantMessage {
				return nil, nil, failure(pa.ScopeDenied, "output_message")
			}
			if err := pa.ValidateOutput(*msg.Output); err != nil {
				return nil, nil, err
			}
		}
	}
	return ids, messageFacts, nil
}

func validateAggregateTurnMessagesAndContext(a aggregate, messageFacts map[string]pa.Message) error {
	c := a.Conversation
	for _, t := range a.Turns {
		message, ok := messageFacts[t.MessageID]
		// A turn runs a person's message, or Clawdline's own resume notice
		// after a restart cut the previous turn off.
		if !ok || message.Kind != pa.UserMessage && message.Kind != pa.NoticeMessage || message.TurnID != t.ID {
			return failure(pa.ScopeDenied, "turn_message")
		}
	}
	if sample := c.ContextUsage; sample != (pa.ContextSample{}) {
		t, ok := a.Turns[sample.TurnID]
		if !ok || t.State != pa.TurnSucceeded || t.Room != nil || t.Fence.BindingID != sample.BindingID ||
			t.Fence.Generation != sample.Generation || t.MemoryRevision != sample.MemoryRevision ||
			sample.UsedTokens < 0 || sample.WindowTokens <= 0 {
			return failure(pa.Invalid, "context_usage")
		}
	}
	return nil
}

func validateAggregatePermissionsAndWork(a aggregate, check func(pa.Fence) error, ids map[string]bool) error {
	for id, p := range a.Permissions {
		if id == "" || id != p.ID || p.NativeRequestID == "" {
			return failure(pa.Invalid, "permission")
		}
		switch p.State {
		case pa.PermissionPending, pa.PermissionResolved, pa.PermissionExpired, pa.PermissionCancelled, pa.PermissionUnknown:
		default:
			return failure(pa.Invalid, "permission_state")
		}
		options := map[string]bool{}
		for _, option := range p.Options {
			if option.ID == "" || options[option.ID] {
				return failure(pa.Invalid, "permission_option")
			}
			options[option.ID] = true
		}
		if p.SelectedOptionID != "" && !options[p.SelectedOptionID] {
			return failure(pa.Invalid, "permission_selection")
		}
		if err := check(p.Fence); err != nil {
			return err
		}
		// A decision offer belongs to the chat, not to a turn: a peer
		// request's question is raised by a hidden worker's turn.
		if p.Kind == pa.DecisionOfferKind {
			if p.TurnID != "" || p.Decision == nil {
				return failure(pa.Invalid, "decision_offer")
			}
			continue
		}
		if p.Kind == pa.SecretHandoffOfferKind {
			if p.TurnID != "" || p.SecretHandoff == nil {
				return failure(pa.Invalid, "secret_handoff_offer")
			}
			continue
		}
		t, ok := a.Turns[p.TurnID]
		if !ok || !t.HasExecutionFence(p.Fence) || p.State == pa.PermissionPending && p.Fence != t.Fence {
			return failure(pa.ScopeDenied, "permission_turn")
		}
	}
	for id, w := range a.WorkLinks {
		if id == "" || id != w.ID || w.TaskID == "" {
			return failure(pa.Invalid, "work")
		}
		switch w.State {
		case pa.WorkAccepted, pa.WorkWaitingForPerson, pa.WorkAwaitingDispatcher, pa.WorkExecuting, pa.WorkFailed, pa.WorkCompleted, pa.WorkLanded, pa.WorkUnknown:
		default:
			return failure(pa.Invalid, "work_state")
		}
		if err := check(w.Fence); err != nil {
			return err
		}
		t, ok := a.Turns[w.TurnID]
		if !ok || !t.HasExecutionFence(w.Fence) {
			return failure(pa.ScopeDenied, "work_turn")
		}
		if w.ResultMessageID != "" && !ids[w.ResultMessageID] {
			return failure(pa.ScopeDenied, "work_message")
		}
	}
	return nil
}

func validateAggregateMemoryAndCursors(a aggregate) error {
	b, c := a.Bot, a.Conversation
	if a.Memory.Key != b.Key || a.Memory.Project != b.Project {
		return failure(pa.ScopeDenied, "memory")
	}
	forgotten := map[string]bool{}
	for _, id := range a.Memory.ForgottenSourceIDs {
		if strings.TrimSpace(id) == "" || forgotten[id] {
			return failure(pa.Invalid, "memory_tombstone")
		}
		forgotten[id] = true
	}
	if err := pa.CheckContext(pa.ContextSnapshot{Memory: a.Memory, ProvenanceComplete: true}, a.Memory); err != nil {
		return err
	}
	for id, entry := range a.Entries {
		if err := pa.ValidateMemoryContent(entry); err != nil {
			return err
		}
		if id != entry.ID || entry.Key != b.Key || entry.Project != b.Project || entry.Revision < 1 || entry.Revision > a.Memory.Revision {
			return failure(pa.ScopeDenied, "memory_entry")
		}
		for _, source := range entry.Sources {
			if source.ID == "" || source.Key != b.Key || source.Project != b.Project || source.Revision < 1 || source.Revision > entry.Revision {
				return failure(pa.ScopeDenied, "memory_source")
			}
		}
		if !entry.Forgotten && contains(a.Memory.ForgottenSourceIDs, id) {
			return failure(pa.ContextStale, "forgotten_entry")
		}
		if !entry.Forgotten {
			if err := pa.CheckContext(pa.ContextSnapshot{Memory: a.Memory, Text: entry.Text, Sources: entry.Sources, ProvenanceComplete: true}, a.Memory); err != nil {
				return err
			}
		}
	}
	for id, r := range a.ReadCursors {
		if id != r.ReaderID || r.Key != b.Key || r.ConversationID != c.ID || r.ReaderID == "" || r.MessageSeq < 0 || r.MessageSeq > c.LastMessageSeq {
			return failure(pa.ScopeDenied, "read_cursor")
		}
	}
	return nil
}

func validateQueuedInput(t pa.Turn) error {
	if t.QueueEditID != "" && (t.State != pa.TurnQueued || t.StartedAt != nil || t.Room != nil) {
		return failure(pa.Invalid, "queue_edit")
	}
	if t.Steering && (t.State != pa.TurnQueued || t.StartedAt != nil || t.QueueEditID != "") {
		return failure(pa.Invalid, "steer_state")
	}
	return nil
}
