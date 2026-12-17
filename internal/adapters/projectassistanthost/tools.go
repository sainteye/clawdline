package projectassistanthost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// toolScope is what every native tool of one opened turn shares: the turn
// and binding it serves, the engine and work bridge it calls, and the
// lifetime that seals the tools when the turn ends. bound checks a call
// still belongs to that turn; journal records it before its effect.
type toolScope struct {
	h          *Host
	openCtx    context.Context
	q          app.OpenRequest
	deadline   time.Time
	bounded    bool
	taskOwner  pa.BotKey
	c          botsvc.AssistantCurrent
	turnID     string
	turn       pa.Turn
	r          *app.Engine
	b          *app.BrokerWorkBridge
	actor      pa.AssistantExecutionActor
	life       *workLifetime
	bound      func(context.Context) (context.Context, context.CancelFunc, error)
	journal    func(context.Context, string) error
	invocation atomic.Uint64
	peerSave   bool
	peerPause  bool
}

func (h *Host) tools(openCtx context.Context, q app.OpenRequest) (*workLifetime, NativeWork, error) {
	s, err := h.openToolScope(openCtx, q)
	if err != nil {
		return nil, NativeWork{}, err
	}
	if !pa.RestartReadOnlyTurn(s.turn) {
		s.q.ScratchDir, err = h.o.Outputs.Scratch(q.Bot.Key)
		if err != nil {
			s.life.invalidate()
			return nil, NativeWork{}, failure(pa.Invalid, "output_scratch")
		}
	}
	s.watchLifetime()
	tools := NativeWork{
		scope:     s,
		turnID:    s.turnID,
		turnFence: q.Binding.Fence,
	}
	if err := s.bindDiscoveryTool(&tools); err != nil {
		s.life.invalidate()
		return nil, NativeWork{}, err
	}
	if tools.discoveryWorker {
		s.bindOutputTool(&tools)
		s.bindBrowserTools(&tools)
		return s.life, tools, nil
	}
	turn := s.turn
	if pa.RestartReadOnlyTurn(turn) {
		return s.life, NativeWork{
			scope:           s,
			restartReadOnly: true,
			peerRequest:     pa.IsPeerRequest(turn.Origin),
			turnID:          s.turnID,
			turnFence:       q.Binding.Fence,
			caps: nativeWorkCaps{
				workRead:   true,
				memoryRead: true,
				artifacts:  true,
			},
		}, nil
	}
	// Only a same-machine exchange puts a card in this Bot's main chat. A
	// request from another machine's Bot keeps memory refused outright.
	tools.peerRequest = pa.IsPeerRequest(turn.Origin)
	tools.memoryCard = turn.Origin == pa.BotRequestOrigin || turn.Origin == pa.BotReplyOrigin
	s.bindLeadTools(&tools)
	s.bindSharedMemoryTool(&tools)
	s.bindCharterTool(&tools)
	s.bindLeadCharterTools(&tools)
	s.bindCharterConflictTool(&tools)
	s.bindSourceApproval(&tools)
	if err := s.bindServerTools(&tools); err != nil {
		s.life.invalidate()
		return nil, NativeWork{}, err
	}
	s.bindChatTools(&tools)
	s.bindTeamTools(&tools)
	s.bindRoutineTool(&tools)
	s.bindOutputTool(&tools)
	s.bindMemoryTools(&tools)
	s.bindBrowserTools(&tools)
	s.bindBackgroundTool(&tools)
	s.bindDispatchTools(&tools)
	s.bindWorkStatusTools(&tools)
	s.computeToolVisibility(&tools)
	s.bindComputerTools(&tools)
	return s.life, tools, nil
}

// openToolScope checks that the opened binding still owns the active turn
// and signs the work capability the turn may use.
func (h *Host) openToolScope(openCtx context.Context, q app.OpenRequest) (*toolScope, error) {
	deadline, bounded := openCtx.Deadline()
	taskOwner, err := h.store.BackgroundOwner(openCtx, q.Bot.Key)
	if err != nil {
		return nil, err
	}
	c, err := h.current(openCtx, q.Bot.Key)
	if err != nil {
		return nil, err
	}
	if c.Fence != q.Binding.Fence || c.ActiveTurnID == "" || c.BindingRevoked {
		return nil, failure(pa.StaleGeneration, "native_work_binding")
	}
	if err = c.Feature.CheckWrite(); err != nil {
		return nil, err
	}
	if err = pa.CheckSource(c.Source, true); err != nil {
		return nil, err
	}
	turnID := c.ActiveTurnID
	turn, err := h.store.Turn(openCtx, q.Bot.Key, turnID)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	r, a, b := h.engine, h.authority, h.bridge
	h.mu.Unlock()
	if r == nil || a == nil || b == nil {
		return nil, failure(pa.Disabled, "native_work")
	}
	// Signing occurs only from this actual provider Open. Every turn reads,
	// messages and closes the work its Bot dispatched; whether it may start
	// new work is the dispatch admission's decision, not the credential's.
	life := &workLifetime{}
	life.sealed, life.seal = context.WithCancel(openCtx)
	// A turn the authority will not sign for (no active work policy, a turn
	// it does not consider current) still runs as chat: the work tools then
	// carry no capability and the broker refuses them, which is logged.
	operations := []pa.ActorOperation{pa.ReadWork}
	if !pa.RestartReadOnlyTurn(turn) {
		operations = append(operations, pa.DispatchWork)
	}
	actor, err := a.IssueForTurn(openCtx, c.Fence, operations, turnID, life.sealed)
	if err != nil {
		log.Printf("project assistant: turn %s runs without a work capability: %v", turnID, err)
		actor = pa.AssistantExecutionActor{}
	}
	scope := &toolScope{h: h, openCtx: openCtx, q: q, deadline: deadline, bounded: bounded, taskOwner: taskOwner, c: c, turnID: turnID, turn: turn, r: r, b: b, actor: actor, life: life}
	if turn.Origin == pa.BotRequestOrigin {
		x, err := h.store.Exchange(openCtx, q.Bot.Key, turn.ExchangeID)
		if err == nil {
			scope.peerSave = x.AllowsRoutineCreation(q.Binding.Fence, turnID)
			scope.peerPause = x.AllowsRoutinePause(q.Binding.Fence, turnID)
		}
	}
	return scope, nil
}

// watchLifetime connects execution cancellation to the checks each tool call uses.
func (s *toolScope) watchLifetime() {
	h, openCtx, q, deadline, bounded, turnID, r := s.h, s.openCtx, s.q, s.deadline, s.bounded, s.turnID, s.r
	life := s.life
	if s.taskOwner.BotID != "" && pa.DirectUserTurn(s.turn) && turnID == pa.BackgroundBriefTurnID(q.Binding.Fence.ConversationID) {
		life.backgroundBriefTurnID = turnID
	}
	life.watching(context.AfterFunc(openCtx, life.invalidate))
	bound := func(ctx context.Context) (context.Context, context.CancelFunc, error) {
		life.used.Store(true)
		if life.insideSend(ctx) {
			return nil, nil, failure(pa.ExecutionEffectUnknown, "native_tool_during_send")
		}
		if life.sealed.Err() != nil {
			return nil, nil, failure(pa.Revoked, "native_work_lifetime")
		}
		var cancel context.CancelFunc
		if bounded {
			ctx, cancel = context.WithDeadline(ctx, deadline)
		} else {
			ctx, cancel = context.WithCancel(ctx)
		}
		stop := context.AfterFunc(life.sealed, cancel)
		finish := func() { stop(); cancel() }
		current, e := h.current(ctx, q.Bot.Key)
		if e == nil && (!current.Feature.Enabled || current.BindingRevoked) {
			e = failure(pa.Revoked, "native_work")
		}
		if e == nil {
			e = pa.CheckSource(current.Source, true)
		}
		if e == nil && (current.Fence != q.Binding.Fence || current.ActiveTurnID != turnID) {
			e = failure(pa.StaleGeneration, "native_work_turn")
		}
		if e == nil && s.taskOwner.BotID != "" {
			if ownerMem, memErr := h.store.Current(ctx, s.taskOwner); memErr != nil {
				e = memErr
			} else if ownerMem.Project == q.Bot.Project && ownerMem.ForgottenThrough != q.Binding.ForgottenThrough {
				e = failure(pa.ContextStale, "owner_memory_forgotten")
			}
		}
		if e == nil && (life.sealed.Err() != nil || ctx.Err() != nil) {
			e = failure(pa.Revoked, "native_work_lifetime")
		}
		if e != nil {
			finish()
			life.invalidate()
			return nil, nil, e
		}
		return ctx, finish, nil
	}
	// Each actual Host callback owns one invocation identity. IDs are independent
	// of model titles/content and stay fixed across the journal's commit attempt.
	invocation := &s.invocation
	journal := func(ctx context.Context, tool string) error {
		id := "host-" + q.Binding.Fence.BindingID + "-" + tool + "-" + strconv.FormatUint(invocation.Add(1), 10)
		if life.sealed.Err() != nil || life.insideSend(ctx) || ctx.Err() != nil {
			return failure(pa.Revoked, "native_work_journal_lifetime")
		}
		if tool == "teamAvailable" {
			return r.RecordToolDiscovery(ctx, q.Binding.Fence, turnID, id)
		}
		return r.RecordToolActivity(ctx, q.Binding.Fence, turnID, id)
	}
	s.bound = bound
	s.journal = journal
}

// bindLeadTools gives a direct turn of the lead Bot the tools that manage other Bots.
func (s *toolScope) bindLeadTools(tools *NativeWork) {
	if s.h.o.Lead.ManageBots != nil && s.taskOwner.BotID == "" && pa.DirectUserTurn(s.turn) {
		tools.caps.leadBots = true
	}
}

func (w NativeWork) authorizeLeadBot(ctx context.Context, key pa.BotKey, write bool) (app.Authority, error) {
	s := w.scope
	if key.MachineID != s.q.Bot.Key.MachineID {
		return app.Authority{}, failure(pa.ScopeDenied, "machine")
	}
	manager, err := s.r.ManagerContext(ctx, s.q.Binding.Fence, s.turnID)
	if err != nil {
		return app.Authority{}, err
	}
	if !manager.Caller.Lead {
		return app.Authority{}, failure(pa.ScopeDenied, "lead_role")
	}
	feature, source, err := s.h.background(ctx, key, write)
	principal := "lead-bot:" + s.q.Bot.Key.BotID
	return app.Authority{PrincipalID: principal, ReaderID: principal, CallerReaderID: s.turn.CallerReaderID, AuthorizationRevision: s.turnID, Feature: feature, Source: source}, err
}

func (w NativeWork) LeadBotAvailable(ctx context.Context) error {
	if !w.caps.leadBots || w.scope == nil {
		return failure(pa.ScopeDenied, "lead_user_turn")
	}
	ctx, done, err := w.scope.bound(ctx)
	if err != nil {
		return err
	}
	defer done()
	_, err = w.authorizeLeadBot(ctx, w.scope.q.Bot.Key, false)
	return err
}

func (w NativeWork) ManageBots(ctx context.Context, request app.LeadBotRequest) (json.RawMessage, error) {
	if !w.caps.leadBots || w.scope == nil {
		return nil, failure(pa.ScopeDenied, "lead_user_turn")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err := w.authorizeLeadBot(ctx, s.q.Bot.Key, request.Method != "GET"); err != nil {
		return nil, err
	}
	if err := s.journal(ctx, "manageBots"); err != nil {
		return nil, err
	}
	service, err := s.h.Service()
	if err != nil {
		return nil, err
	}
	return s.h.o.Lead.ManageBots(ctx, service.WithAuthority(w.authorizeLeadBot), s.q.Bot.Key, request)
}

// bindSourceApproval asks the person to approve a source action.
func (s *toolScope) bindSourceApproval(tools *NativeWork) {
	q, turnID, r, bound, journal := s.q, s.turnID, s.r, s.bound, s.journal
	tools.approveSource = func(ctx context.Context, action pa.PermissionAction, options []pa.PermissionOption) (pa.PermissionOption, error) {
		ctx, done, err := bound(ctx)
		if err != nil {
			return pa.PermissionOption{}, err
		}
		defer done()
		if err := journal(ctx, "source-approval"); err != nil {
			return pa.PermissionOption{}, err
		}
		return r.RequestSourcePermission(ctx, app.SourcePermissionRequest{Fence: q.Binding.Fence, TurnID: turnID, MemoryRevision: q.Binding.MemoryRevision, Action: action, Options: options})
	}
}

// bindChatTools enables the reaction, network and connector tools.
func (s *toolScope) bindChatTools(tools *NativeWork) {
	tools.caps.chat = true
}

func (w NativeWork) React(ctx context.Context, emoji, to string) (pa.Receipt, error) {
	if !w.caps.chat || w.scope == nil {
		return pa.Receipt{}, failure(pa.Unsupported, "reactions")
	}
	s := w.scope
	if to != "" {
		// A reaction always lands on the message this turn answers.
		return pa.Receipt{}, failure(pa.Invalid, "reaction_target")
	}
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.Receipt{}, e
	}
	defer cancel()
	if _, e = pa.ReactionEmoji(emoji); e != nil {
		return pa.Receipt{}, e
	}
	if e = s.journal(ctx, "react"); e != nil {
		return pa.Receipt{}, e
	}
	// Source policy and binding are checked again after the pre-effect journal.
	_, done, e := s.bound(ctx)
	if e != nil {
		return pa.Receipt{}, e
	}
	done()
	id := "native-react-" + s.turn.ID + "-" + strconv.FormatUint(s.invocation.Add(1), 10)
	hash := sha256.Sum256([]byte(emoji))
	result, e := s.h.store.React(ctx, app.ReactionWrite{ReactionRequest: app.ReactionRequest{Command: pa.Command{Key: s.q.Bot.Key, Operation: pa.ReactOperation, IdempotencyKey: id, ContentHash: hex.EncodeToString(hash[:])}, Fence: s.q.Binding.Fence, MessageID: s.turn.MessageID, Emoji: emoji, Present: true}, Actor: pa.ReactionActor{ID: "bot-" + s.q.Bot.Key.MachineID + "-" + s.q.Bot.Key.BotID, Kind: "bot", Bot: &s.q.Bot.Key, Name: s.q.Bot.Name}, NativeTurnID: s.turn.ID, NativeBot: &s.q.Bot, ReceiptID: s.h.o.ID(), EventID: s.h.o.ID()})
	if e != nil {
		return pa.Receipt{}, e
	}
	_, done, e = s.bound(ctx)
	if e != nil {
		return pa.Receipt{}, e
	}
	done()
	return result, nil
}

func (w NativeWork) CheckExtension(ctx context.Context, ref pa.ExtensionRef) error {
	if !w.caps.chat || w.scope == nil {
		return failure(pa.Unsupported, "bot_extensions")
	}
	s := w.scope
	ctx, done, e := s.bound(ctx)
	if e != nil {
		return e
	}
	defer done()
	if s.h.o.Extensions == nil {
		return failure(pa.Unsupported, "bot_extensions")
	}
	selected := false
	for _, v := range s.q.Bot.Extensions.Connectors {
		if v == ref {
			selected = true
		}
	}
	if !selected {
		return failure(pa.ScopeDenied, "selected_connector")
	}
	if e = s.journal(ctx, "connector"); e != nil {
		return e
	}
	_, e = s.h.capturedExtensions(ctx, s.q)
	return e
}

// bindTeamTools enables the tools that reach the Bot's team, other Bots, and the person.
func (s *toolScope) bindTeamTools(tools *NativeWork) {
	tools.caps.team = true
}

func (w NativeWork) TeamAvailable(ctx context.Context) error {
	if !w.caps.team || w.scope == nil {
		return failure(pa.Disabled, "manage_team")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return e
	}
	defer cancel()
	if e = s.journal(ctx, "teamAvailable"); e != nil {
		return e
	}
	_, e = s.r.ManagerContext(ctx, s.q.Binding.Fence, s.turnID)
	return e
}

func (w NativeWork) Team(ctx context.Context, action string, args json.RawMessage) (any, error) {
	if !w.caps.team || w.scope == nil {
		return nil, failure(pa.Disabled, "manage_team")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return nil, e
	}
	defer cancel()
	if e = s.journal(ctx, "team"); e != nil {
		return nil, e
	}
	s.h.mu.Lock()
	team := s.h.team
	s.h.mu.Unlock()
	if team == nil {
		return nil, failure(pa.Unsupported, "manage_team")
	}
	return team.Call(ctx, s.q.Binding.Fence, s.turnID, action, args)
}

func (s *toolScope) peerRoutineAvailable(action string) bool {
	switch action {
	case "list":
		return s.taskOwner.BotID == "" || s.peerPause
	case "save":
		return s.peerSave
	case "enable":
		return s.peerPause
	default:
		return false
	}
}

// bindRoutineTool enables the routine tool, which also reports a routine webhook's public status.
func (s *toolScope) bindRoutineTool(tools *NativeWork) {
	tools.caps.routines = true
}

func (w NativeWork) Routines(ctx context.Context, request app.RoutineRequest) (app.RoutineResult, error) {
	if !w.caps.routines || w.scope == nil {
		return app.RoutineResult{}, failure(pa.Disabled, "routine_tools")
	}
	s := w.scope
	if s.taskOwner.BotID != "" && s.turn.RoutineRunID != "" && request.Action != "read_progress" && request.Action != "save_progress" {
		return app.RoutineResult{}, failure(pa.ScopeDenied, "routine_worker_scope")
	}
	if pa.IsPeerRequest(s.turn.Origin) && !s.peerRoutineAvailable(request.Action) {
		return app.RoutineResult{}, failure(pa.ScopeDenied, "bot_request_tools")
	}
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return app.RoutineResult{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "routines"); e != nil {
		return app.RoutineResult{}, e
	}
	if request.Action != "webhook_status" {
		return s.r.Routines.Routine(ctx, s.q.Binding.Fence, s.turnID, request)
	}
	// Reuse the owning execution's hook read and keep credentials inside
	// the Host while waiting for the source worker outside the actor lock.
	request.Action = "hook"
	hook, e := s.r.Routines.Routine(ctx, s.q.Binding.Fence, s.turnID, request)
	if e != nil {
		return app.RoutineResult{}, e
	}
	result := app.RoutineResult{ID: hook.ID, Webhook: &app.RoutineWebhookStatus{PublicStatus: "not_ready"}}
	if s.h.o.Network.RoutineWebhookURL == nil {
		return result, nil
	}
	publicURL := s.h.o.Network.RoutineWebhookURL(ctx, hook.ID, hook.Hook.Key, true)
	current, e := s.r.Routines.Routine(ctx, s.q.Binding.Fence, s.turnID, request)
	if e != nil {
		return app.RoutineResult{}, e
	}
	if publicURL != "" && current.Hook.Key == hook.Hook.Key &&
		s.h.o.Network.RoutineWebhookURL(ctx, hook.ID, hook.Hook.Key, false) == publicURL {
		result.Webhook.PublicURL = publicURL
		result.Webhook.PublicStatus = "ready"
	}
	return result, nil
}

// bindMemoryTools enables artifact listing and the memory tools.
func (s *toolScope) bindMemoryTools(tools *NativeWork) {
	tools.caps.artifacts = true
	tools.caps.memoryRead = true
	tools.caps.memoryEdit = true
}

func (w NativeWork) memoryKey() pa.BotKey {
	if w.scope.taskOwner.BotID != "" {
		return w.scope.taskOwner
	}
	return w.scope.q.Bot.Key
}

func (w NativeWork) MemoryIndex(ctx context.Context) (app.MemoryIndex, error) {
	if !w.caps.memoryRead || w.scope == nil {
		return app.MemoryIndex{}, failure(pa.Disabled, "native_memory")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return app.MemoryIndex{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "memory"); e != nil {
		return app.MemoryIndex{}, e
	}
	return s.r.MemoryTools.MemoryIndex(ctx, w.memoryKey())
}

func (w NativeWork) Memory(ctx context.Context) ([]pa.MemoryEntry, error) {
	index, e := w.MemoryIndex(ctx)
	return index.Entries, e
}

func (w NativeWork) MemoryDetail(ctx context.Context, id string) (pa.MemoryDetail, error) {
	if !w.caps.memoryRead || w.scope == nil {
		return pa.MemoryDetail{}, failure(pa.Disabled, "native_memory")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.MemoryDetail{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "memory-detail"); e != nil {
		return pa.MemoryDetail{}, e
	}
	return s.r.MemoryTools.MemoryDetail(ctx, w.memoryKey(), id)
}

func (w NativeWork) EditMemory(ctx context.Context, id string, edit app.MemoryEdit) error {
	if !w.caps.memoryEdit || w.scope == nil {
		return failure(pa.Disabled, "native_memory")
	}
	s := w.scope
	if e := peerMemoryEdit(s.turn.Origin, w.memoryCard, edit); e != nil {
		return e
	}
	if s.taskOwner.BotID != "" && !w.memoryCard {
		return failure(pa.ScopeDenied, "background_worker_memory_write")
	}
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return e
	}
	defer cancel()
	if e = s.journal(ctx, "edit"); e != nil {
		return e
	}
	return writeMemory(ctx, s.r, w.memoryCard, s.q, s.turnID, id, edit)
}

// bindBrowserTools enables the browser tools, scoped to the binding that owns the tabs.
func (s *toolScope) bindBrowserTools(tools *NativeWork) {
	scoped := scopedBrowserTurn(s.turn) || tools.discoveryWorker
	browser := s.h.o.Browser
	if !browser.available(s.turn) || scoped && browser.ScopedCommand == nil {
		return
	}
	tools.caps.browser = true
}

// bindBackgroundTool lets a turn that may delegate start a background thread.
func (s *toolScope) bindBackgroundTool(tools *NativeWork) {
	if s.taskOwner.BotID == "" && pa.CanDelegateBackground(s.turn) {
		tools.caps.background = true
	}
}

func (w NativeWork) AddBackgroundWork(ctx context.Context, id, title, brief string) (pa.BackgroundTask, error) {
	if !w.BackgroundAvailable() {
		return pa.BackgroundTask{}, failure(pa.ScopeDenied, "background_origin")
	}
	s := w.scope
	ctx, cancel, err := s.bound(ctx)
	if err != nil {
		return pa.BackgroundTask{}, err
	}
	defer cancel()
	if err = pa.ValidateBackgroundBrief(title, brief); err != nil {
		return pa.BackgroundTask{}, err
	}
	if err = s.journal(ctx, "background"); err != nil {
		return pa.BackgroundTask{}, err
	}
	payload, _ := json.Marshal([3]string{s.turnID, title, brief})
	hash := sha256.Sum256(payload)
	command := pa.Command{
		Key: s.q.Bot.Key, Operation: pa.DispatchOperation, IdempotencyKey: "background-" + s.turnID + "-" + id,
		ContentHash: hex.EncodeToString(hash[:]),
	}
	return s.h.store.AdmitBackgroundTask(ctx, command, pa.BackgroundTask{
		ID: s.h.o.ID(), Fence: s.q.Binding.Fence, OriginTurnID: s.turnID,
		Title: title, Brief: brief, CreatedAt: s.h.o.Clock(),
	})
}

// bindDispatchTools enables the chat send tool and the tool that dispatches Board work.
func (s *toolScope) bindDispatchTools(tools *NativeWork) {
	tools.caps.dispatch = true
}

func (w NativeWork) DispatchKinds(ctx context.Context) []string {
	if !w.caps.dispatch || w.scope == nil || w.scope.h.o.DispatchPolicy == nil {
		return nil
	}
	p, err := w.scope.h.o.DispatchPolicy(ctx, w.scope.q.Bot.Key)
	if err != nil {
		return nil
	}
	return pa.DispatchKindsFor(p.Shared, w.scope.q.Bot.Project.ProjectID)
}

func (w NativeWork) SendMessage(ctx context.Context, id, text string) error {
	if !w.caps.dispatch || w.scope == nil {
		return failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return e
	}
	defer cancel()
	if e = s.journal(ctx, "send"); e != nil {
		return e
	}
	return s.r.Publish(ctx, app.ProtocolEvent{ID: id, Fence: s.q.Binding.Fence, TurnID: s.turnID, Message: text})
}

func (w NativeWork) NotifyPerson(ctx context.Context, id, text string) error {
	if !w.caps.dispatch || w.scope == nil {
		return failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return e
	}
	defer cancel()
	if e = s.journal(ctx, "notifyPerson"); e != nil {
		return e
	}
	return s.r.Publish(ctx, app.ProtocolEvent{ID: id, Fence: s.q.Binding.Fence, TurnID: s.turnID, Message: text, ForPerson: true})
}

func (w NativeWork) dispatchWork(ctx context.Context, id, title, brief string, claims []string, project, persona, boardItemID string, continueOnCompletion bool) (pa.WorkLink, error) {
	if w.dispatchHook != nil {
		return w.dispatchHook(ctx, id, title, brief, claims, project, persona, boardItemID, continueOnCompletion)
	}
	if !w.caps.dispatch || w.scope == nil {
		return pa.WorkLink{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	h, q, turn, turnID, r, c, actor, taskOwner, bound, journal := s.h, s.q, s.turn, s.turnID, s.r, s.c, s.actor, s.taskOwner, s.bound, s.journal
	ctx, cancel, e := bound(ctx)
	if e != nil {
		return pa.WorkLink{}, e
	}
	defer cancel()
	// A request from another machine has no dispatch authority.
	if turn.Origin == pa.NetworkRequestOrigin {
		return pa.WorkLink{}, failure(pa.ScopeDenied, "peer_dispatch")
	}
	// Read the turn's person authority now, not at open: a message the
	// person steered in while this reply ran upgrades it.
	exported, e := h.store.Export(ctx, q.Bot.Key)
	if e != nil {
		return pa.WorkLink{}, e
	}
	person := h.roomPersonAuthority(ctx, turn) || len(pa.PersonMessageIDs(turn, exported.Turns)) > 0
	approvedProject := ""
	if pa.DiscoveryHandoffWork(turn) != "" {
		proposal, item, err := h.discoveryHandoffProposal(ctx, turn)
		if err != nil {
			return pa.WorkLink{}, err
		}
		if item != boardItemID {
			return pa.WorkLink{}, failure(pa.ScopeDenied, "discovery_board_item")
		}
		if project == "" && proposal.ProjectID != q.Binding.Fence.Project.ProjectID {
			return pa.WorkLink{}, failure(pa.ScopeDenied, "discovery_project")
		}
		approvedProject = proposal.ProjectID
	}

	if e = dispatchScope(ctx, person || c.PeerRootAllowed || approvedProject != ""); e != nil {
		return pa.WorkLink{}, e
	}
	if !c.DispatchAllowed && !c.ProjectDispatchAllowed && !c.ProjectDispatchAskable {
		return pa.WorkLink{}, failure(pa.ScopeDenied, "dispatch_policy")
	}
	// The broker admits any Board item of the destination Project.
	if boardItemID != "" && !model.IsTaskID(boardItemID) {
		return pa.WorkLink{}, failure(pa.Invalid, "board_item_id")
	}
	if project != "" && (turn.Origin == pa.BotRequestOrigin || turn.Origin == pa.BotReplyOrigin || pa.WorkCompletionTask(turn) != "") {
		// Use the same target and receipt hash as an omitted project
		// when the registry resolves the name to this Bot's own Project.
		if folders, ok := h.o.Projects.(app.TeamProjectResolver); ok {
			if own, err := folders.ResolveTeamFolder(ctx, q.Bot.Key.MachineID, project); err == nil && own.Scope == q.Binding.Fence.Project {
				project = ""
			}
		}
	}
	var target pa.ProjectScope
	if project != "" {
		if !c.ProjectDispatchAllowed && (approvedProject != "" || !c.ProjectDispatchAskable) {
			if !person {
				// A peer-triggered reply or a routine can't request
				// a cross-Project approval on the person's behalf.
				return pa.WorkLink{}, failure(pa.ScopeDenied, "dispatch_project_direct")
			}
			return pa.WorkLink{}, failure(pa.ScopeDenied, "dispatch_project")
		}
		folders := h.o.Projects.(app.TeamProjectResolver)
		resolved, err := folders.ResolveTeamFolder(ctx, q.Bot.Key.MachineID, project)
		if err != nil {
			return pa.WorkLink{}, err
		}
		target = resolved.Scope
		if approvedProject != "" && target.ProjectID != approvedProject {
			return pa.WorkLink{}, failure(pa.ScopeDenied, "discovery_project")
		}
		if target.Kind != pa.RepositoryProject {
			return pa.WorkLink{}, failure(pa.ScopeDenied, "dispatch_project")
		}
		if err = pa.ValidateTarget(pa.ProjectSelection{MachineID: q.Bot.Key.MachineID, ProjectID: target.ProjectID}, resolved); err != nil {
			return pa.WorkLink{}, err
		}
		if !c.ProjectDispatchAllowed {
			ask := dispatchAsk{Fence: q.Binding.Fence, TurnID: turnID, MemoryRevision: q.Binding.MemoryRevision, BotName: q.Bot.Name, Key: id, Title: title, Claims: claims, Target: resolved}
			if err = askDispatch(ctx, h, r, ask); err != nil {
				return pa.WorkLink{}, err
			}
		}
	}
	choice := pa.DispatchChoiceFrom(ctx)
	if e = journal(ctx, "dispatch"); e != nil {
		return pa.WorkLink{}, e
	}
	payload, _ := json.Marshal(struct {
		Fence                pa.Fence
		Turn, Brief          string
		Claims               []string
		Title                string            `json:",omitempty"`
		TargetProject        pa.ProjectScope   `json:"target_project,omitzero"`
		Persona              string            `json:",omitempty"`
		BoardItemID          string            `json:"board_item_id,omitempty"`
		ContinueOnCompletion bool              `json:"continue_on_completion,omitempty"`
		Choice               pa.DispatchChoice `json:"choice,omitzero"`
	}{q.Binding.Fence, turnID, brief, claims, title, target, persona, boardItemID, continueOnCompletion, choice})
	hash := sha256.Sum256(payload)
	command := pa.Command{Key: q.Bot.Key, Operation: pa.DispatchOperation, IdempotencyKey: id, ContentHash: hex.EncodeToString(hash[:])}
	request := pa.WorkRequest{Actor: actor, Command: command, TurnID: turnID, Title: title, Brief: brief, Claims: slices.Clone(claims), TargetProject: target, Persona: persona, BoardItemID: boardItemID, ContinueOnCompletion: continueOnCompletion, Choice: choice, RequireKind: pa.DispatchKindRequired(ctx), PeerOrigin: pa.IsPeerRequest(turn.Origin) || taskOwner.BotID != ""}
	if taskOwner.BotID != "" {
		// A private thread worker dispatches for its owner's main chat.
		return h.dispatchPeerWork(ctx, r, c.WorkOwner, turn, request)
	}
	return r.DispatchWork(ctx, request)
}

// bindWorkStatusTools enables the tools that observe and control dispatched work.
func (s *toolScope) bindWorkStatusTools(tools *NativeWork) {
	tools.caps.workRead = true
	tools.caps.workControl = true
}

func (w NativeWork) Status(ctx context.Context, taskID string) (pa.WorkLink, error) {
	if !w.caps.workRead || w.scope == nil {
		return pa.WorkLink{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return pa.WorkLink{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "status"); e != nil {
		return pa.WorkLink{}, e
	}
	return s.b.Status(ctx, s.actor, taskID)
}

func (w NativeWork) WorkStatusWithSession(ctx context.Context, taskID string) (app.WorkStatusView, error) {
	if !w.caps.workRead || w.scope == nil {
		return app.WorkStatusView{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return app.WorkStatusView{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "status"); e != nil {
		return app.WorkStatusView{}, e
	}
	return s.b.StatusWithSession(ctx, s.actor, taskID)
}

func (w NativeWork) WorkReceipt(ctx context.Context, idempotencyKey string) (app.WorkReceipt, error) {
	if !w.caps.workRead || w.scope == nil {
		return app.WorkReceipt{}, failure(pa.Disabled, "native_work")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return app.WorkReceipt{}, e
	}
	defer cancel()
	if e = s.journal(ctx, "status"); e != nil {
		return app.WorkReceipt{}, e
	}
	return s.b.Receipt(ctx, s.actor, idempotencyKey)
}

func (s *toolScope) hideRoutineTools(tools *NativeWork, hide func(...string)) {
	if s.taskOwner.BotID != "" && s.turn.RoutineRunID != "" {
		// An isolated routine worker may read and update only its own routine's
		// progress note; definition mutations and follow_up stay on the parent Bot.
		hide("save_routine", "delete_routine", "enable_routine", "test_run_routine", "list_routines",
			"routine_hook", "routine_webhook_status", "rotate_routine_hook", "follow_up", "cancel_follow_up")
		return
	}
	if !tools.caps.routines || pa.IsPeerRequest(s.turn.Origin) {
		hide("delete_routine", "test_run_routine", "save_progress", "read_progress",
			"routine_hook", "routine_webhook_status", "rotate_routine_hook", "follow_up", "cancel_follow_up")
		for action, name := range map[string]string{"list": "list_routines", "save": "save_routine", "enable": "enable_routine"} {
			if !tools.caps.routines || !s.peerRoutineAvailable(action) {
				hide(name)
			}
		}
	} else if s.q.Binding.SessionSlot != "" {
		// Isolated routine runs refuse follow_up (routines.go), while cancel_follow_up
		// remains callable for pending reminders owned by the same Bot.
		hide("follow_up")
	}
}

// computeToolVisibility hides MCP tools from tools/list that are unconditionally
// unavailable or refused at call time for this turn's capabilities and origin,
// saving prompt schema tokens without relaxing any call-time Host enforcement.
func (s *toolScope) computeToolVisibility(tools *NativeWork) {
	h, q, turn := s.h, s.q, s.turn
	hidden := make(map[string]bool)
	hide := func(names ...string) {
		for _, n := range names {
			hidden[n] = true
		}
	}
	if !h.o.Browser.available(turn) || browserScope(q.Binding, turn) != nil {
		hide("browser_status", "browser_command")
	}
	if hostNetworkService(h) == nil || h.o.Network.Transport == nil || pa.IsPeerRequest(turn.Origin) || turn.Origin == pa.BotReplyOrigin {
		hide("network_bot")
	}
	if turn.Origin == pa.BotRequestOrigin {
		hide("publish_artifact")
	}
	if turn.Origin == pa.NetworkRequestOrigin {
		hide("send_file", "publish_artifact")
	}
	if turn.Room != nil || (q.Bot.Hidden && !pa.IsPeerRequest(turn.Origin) && turn.RoutineRunID == "") || turn.Origin == pa.NetworkRequestOrigin {
		hide("notify_person")
	}
	if turn.Origin == pa.NetworkRequestOrigin {
		hide("send_message", "ask_person")
	}
	s.hideRoutineTools(tools, hide)
	if turn.Origin == pa.NetworkRequestOrigin {
		hide("message_bot")
	}
	if !s.c.DispatchAllowed && !s.c.ProjectDispatchAllowed && !s.c.ProjectDispatchAskable || turn.Origin == pa.NetworkRequestOrigin || (s.taskOwner.BotID != "" && turn.RoutineRunID != "") {
		hide("dispatch_work", "list_projects")
	}
	if (pa.IsPeerRequest(turn.Origin) || s.taskOwner.BotID != "") && !tools.memoryCard {
		hide("edit_memory")
	}
	if len(hidden) > 0 {
		tools.hiddenTools = hidden
	}
}
