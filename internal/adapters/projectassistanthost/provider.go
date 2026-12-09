package projectassistanthost

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type lazyProvider struct {
	mu      sync.Mutex
	factory func() (app.Provider, error)
	p       app.Provider
	err     error
	tried   bool
}

func (p *lazyProvider) get() (app.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.tried {
		p.tried = true
		if p.factory == nil {
			p.err = failure(pa.AdapterNotFound, "native_provider")
		} else {
			p.p, p.err = p.factory()
		}
		if p.p == nil && p.err == nil {
			p.err = failure(pa.AdapterNotFound, "native_provider")
		}
	}
	return p.p, p.err
}
func (p *lazyProvider) Capabilities(ctx context.Context, b pa.Bot) (pa.Capabilities, error) {
	provider, e := p.get()
	if e != nil {
		return pa.Capabilities{}, e
	}
	return provider.Capabilities(ctx, b)
}
func (p *lazyProvider) Open(ctx context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	provider, e := p.get()
	if e != nil {
		return nil, e
	}
	return provider.Open(ctx, q, sink)
}

type nativeWorkCaps struct {
	leadBots          bool
	sharedMemory      bool
	charter           bool
	playbooks         bool
	leadCharter       bool
	leadProjectMemory bool
	conflicts         bool
	chat              bool
	team              bool
	routines          bool
	memoryRead        bool
	memoryEdit        bool
	output            bool
	artifacts         bool
	background        bool
	dispatch          bool
	workRead          bool
	workControl       bool
	browser           bool
}

// NativeWork binds one opened turn's allowed host tool surface without exposing
// a serializable actor, credential, or arbitrary-Fence signing entry point.
type NativeWork struct {
	scope           *toolScope
	turnID          string
	turnFence       pa.Fence
	restartReadOnly bool
	peerRequest     bool
	// memoryCard is true in a turn answering another Bot or handling a
	// correlated Bot reply: edit_memory there proposes a memory card for the
	// person instead of writing.
	memoryCard      bool
	discoveryWorker bool
	// discoveryOff marks a Bot turn that would offer discover_project if the
	// person had enabled the Discovery tool for this Bot.
	discoveryOff bool
	hiddenTools  map[string]bool
	caps         nativeWorkCaps
	computer     *boundComputer
	devServers   *boundDevServers
	discovery    func(context.Context, app.DiscoveryRequest) (any, error)
	// Source command handlers may use the existing card path. This function
	// is private and is never exposed as an approval tool to the model.
	approveSource func(context.Context, pa.PermissionAction, []pa.PermissionOption) (pa.PermissionOption, error)
	// dispatchHook lets unit tests intercept dispatch_work without booting a full Host.
	dispatchHook func(context.Context, string, string, string, []string, string, string, string, bool) (pa.WorkLink, error)
}

// ToolVisible reports whether name should be advertised in MCP tools/list for
// this turn. Host call-time checks still enforce the same boundaries.
func (w NativeWork) ToolVisible(name string) bool {
	if w.discoveryWorker {
		switch name {
		case "record_discovery", "send_file", "publish_artifact":
			return true
		case "browser_status", "browser_command":
			return w.caps.browser
		default:
			return false
		}
	}
	if w.restartReadOnly {
		switch name {
		case "work_status", "read_memory", "search_memory", "list_artifacts":
			return true
		default:
			return false
		}
	}
	return !w.hiddenTools[name]
}

func (w NativeWork) DevServersAvailable(ctx context.Context) error {
	if w.devServers == nil {
		return failure(pa.Unsupported, "server_tools")
	}
	return w.devServers.available(ctx)
}

func (w NativeWork) PublishDevServers(ctx context.Context, publish func() error) error {
	if w.devServers == nil {
		return failure(pa.Unsupported, "server_publication")
	}
	return w.devServers.publish(ctx, publish)
}

func (w NativeWork) DevServers(ctx context.Context, q app.DevServerRequest) (app.DevServerResult, error) {
	if w.devServers == nil {
		return app.DevServerResult{}, failure(pa.Unsupported, "server_tools")
	}
	return w.devServers.call(ctx, q)
}

func (w NativeWork) BackgroundAvailable() bool {
	return w.caps.background && w.scope != nil
}

func (w NativeWork) Dispatch(ctx context.Context, id, title, brief string, claims []string) (pa.WorkLink, error) {
	return w.DispatchToProject(ctx, id, title, brief, claims, "")
}
func (w NativeWork) DispatchToProject(ctx context.Context, id, title, brief string, claims []string, project string) (pa.WorkLink, error) {
	return w.DispatchWithPersona(ctx, id, title, brief, claims, project, "")
}
func (w NativeWork) DispatchWithPersona(ctx context.Context, id, title, brief string, claims []string, project, persona string) (pa.WorkLink, error) {
	return w.DispatchWithBoard(ctx, id, title, brief, claims, project, persona, "")
}
func (w NativeWork) DispatchWithBoard(ctx context.Context, id, title, brief string, claims []string, project, persona, boardItemID string) (pa.WorkLink, error) {
	return w.dispatchWork(ctx, id, title, brief, claims, project, persona, boardItemID, false)
}
func (w NativeWork) DispatchWithCompletion(ctx context.Context, id, title, brief string, claims []string, project, persona, boardItemID string) (pa.WorkLink, error) {
	return w.dispatchWork(ctx, id, title, brief, claims, project, persona, boardItemID, true)
}

// MemoryNeedsPerson reports that a successful edit_memory in this turn
// created a memory card for the person rather than changing memory.
func (w NativeWork) MemoryNeedsPerson() bool { return w.memoryCard }

type sendWriteContextKey struct{}

type workLifetime struct {
	backgroundBriefTurnID string

	extensions func(context.Context) error
	closed     atomic.Bool
	sending    atomic.Bool
	used       atomic.Bool
	mu         sync.Mutex
	unregister func()
	stop       func() bool
	once       sync.Once
	// sealed ends with this provider execution. It revokes the signed work
	// actor and cancels native operations that listen to it.
	sealed context.Context
	seal   context.CancelFunc
}

// Only the context of the bounded Send write is non-reentrant. Independent
// native consumers may wait for the memory lock without blocking Send.
func (l *workLifetime) insideSend(ctx context.Context) bool {
	return l.sending.Load() && ctx.Value(sendWriteContextKey{}) == l
}

func (l *workLifetime) invalidate() {
	if l.seal != nil {
		l.seal()
	}
	if l.closed.Swap(true) {
		return
	}
	l.mu.Lock()
	unregister, stop := l.unregister, l.stop
	l.unregister = nil
	l.stop = nil
	l.mu.Unlock()
	if stop != nil {
		stop()
	}
	if unregister != nil {
		l.once.Do(unregister)
	}
}
func (l *workLifetime) registered(unregister func()) {
	l.mu.Lock()
	closed := l.closed.Load()
	if !closed {
		l.unregister = unregister
	}
	l.mu.Unlock()
	if closed && unregister != nil {
		l.once.Do(unregister)
	}
}
func (l *workLifetime) watching(stop func() bool) {
	l.mu.Lock()
	closed := l.closed.Load()
	if !closed {
		l.stop = stop
	}
	l.mu.Unlock()
	if closed {
		stop()
	}
}

type ownedProvider struct {
	h *Host
	p app.Provider
}

func (p *ownedProvider) Capabilities(ctx context.Context, b pa.Bot) (pa.Capabilities, error) {
	return p.p.Capabilities(ctx, b)
}
func (p *ownedProvider) Open(ctx context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	life, tools, err := p.h.tools(ctx, q)
	if err != nil {
		return nil, &app.OpenNotStarted{Cause: err}
	}
	q.Tools = tools
	q.ScratchDir = tools.scope.q.ScratchDir
	if len(q.Bot.Extensions.Skills)+len(q.Bot.Extensions.Connectors) > 0 {
		if p.h.o.Extensions == nil {
			life.invalidate()
			return nil, &app.OpenNotStarted{Cause: failure(pa.Unsupported, "bot_extensions")}
		}
		q.Extensions, err = p.h.capturedExtensions(ctx, q)
		if err != nil {
			life.invalidate()
			return nil, &app.OpenNotStarted{Cause: err}
		}
		life.extensions = func(ctx context.Context) error {
			if _, e := p.h.capturedExtensions(ctx, q); e != nil {
				return e
			}
			for _, connector := range q.Extensions.Connectors {
				if connector.Credential != nil {
					value, e := connector.Credential(ctx)
					for i := range value {
						value[i] = 0
					}
					if e != nil {
						return e
					}
				}
			}
			return nil
		}
	}
	if p.h.o.NativeWork != nil {
		unregister, registerErr := p.h.o.NativeWork(ctx, q, tools)
		life.registered(unregister)
		err = registerErr
		if err == nil && unregister == nil {
			err = failure(pa.Invalid, "native_work_unregister")
		}
	}
	if err != nil {
		life.invalidate()
		return nil, &app.OpenNotStarted{Cause: err}
	}
	if life.closed.Load() || ctx.Err() != nil {
		life.invalidate()
		return nil, &app.OpenNotStarted{Cause: failure(pa.Revoked, "native_work_lifetime")}
	}
	session, err := p.p.Open(ctx, q, func(ctx context.Context, e app.ProtocolEvent) error {
		life.used.Store(true)
		if life.closed.Load() {
			return failure(pa.Revoked, "native_event_lifetime")
		}
		if life.insideSend(ctx) {
			return failure(pa.ExecutionEffectUnknown, "native_event_during_send")
		}
		if life.extensions != nil {
			if err := life.extensions(ctx); err != nil {
				return err
			}
		}
		return sink(ctx, e)
	})
	if err != nil {
		// Seal first: a concurrent call either recorded used before this seal, or
		// sees closed and cannot reach an effect. Checking used before sealing races.
		life.invalidate()
		var refusal *app.PreSendRefusal
		if errors.As(err, &refusal) && life.used.Load() {
			err = errors.Join(failure(pa.ExecutionEffectUnknown, "open_effects"), err)
		}
		if session != nil {
			return wrapSession(session, life), err
		}
		return nil, err
	}
	if session == nil {
		life.invalidate()
		return nil, failure(pa.ExecutionEffectUnknown, "missing_session")
	}
	p.h.registerAgent(session.SessionID(), q, tools, life)
	return wrapSession(session, life), nil
}

type ownedSession struct {
	app.ProviderSession
	life *workLifetime
}

// NativeContext must cross the same sealed lifetime as native tools. Embedding
// ProviderSession alone hides this optional provider capability.
func (s *ownedSession) NativeContext() app.NativeContextState {
	if s.life.closed.Load() {
		return app.NativeContextState{}
	}
	reader, ok := s.ProviderSession.(app.NativeContextReader)
	if !ok {
		return app.NativeContextState{}
	}
	state := reader.NativeContext()
	if s.life.closed.Load() {
		return app.NativeContextState{}
	}
	return state
}

// Send is a bounded write inside the engine memory lock. A provider must defer
// tool callbacks to its independent consumer/Wait, never await a journal here.
func (s *ownedSession) Send(ctx context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	if s.life.extensions != nil {
		if e := s.life.extensions(ctx); e != nil {
			return nil, e
		}
	}
	if s.life.backgroundBriefTurnID != "" && q.Turn.ID == s.life.backgroundBriefTurnID {
		q.Text = "This background task was assigned by your owning Bot. Skip the opening acknowledgement. Report your result in this thread.\n\n" + q.Text
	}
	s.life.sending.Store(true)
	defer s.life.sending.Store(false)
	return s.ProviderSession.Send(context.WithValue(ctx, sendWriteContextKey{}, s.life), q)
}

func (s *ownedSession) SupportsSteering(images bool) bool {
	steerer, ok := s.ProviderSession.(app.SteeringSession)
	return ok && !s.life.closed.Load() && steerer.SupportsSteering(images)
}

// Steer forwards Send now to a native session that can take it.
func (s *ownedSession) Steer(ctx context.Context, q app.PromptRequest) (app.SteerOutcome, error) {
	// Both refusals here come before the native session saw the text.
	if s.life.extensions != nil {
		if e := s.life.extensions(ctx); e != nil {
			return "", app.SteerRefused(e)
		}
	}
	if steerer, ok := s.ProviderSession.(app.SteeringSession); ok {
		return steerer.Steer(ctx, q)
	}
	return "", app.SteerRefused(failure(pa.Unsupported, app.SteeringField))
}
func (s *ownedSession) UsesHookSteering() bool {
	if s.life.closed.Load() {
		return false
	}
	hs, ok := s.ProviderSession.(app.HookSteeringSession)
	return ok && hs.UsesHookSteering()
}

func (s *ownedSession) SetSteerPuller(fn func(context.Context) ([]app.PromptRequest, error)) {
	hs, ok := s.ProviderSession.(app.HookSteeringSession)
	if !ok {
		return
	}
	if fn == nil {
		hs.SetSteerPuller(nil)
		return
	}
	hs.SetSteerPuller(func(ctx context.Context) ([]app.PromptRequest, error) {
		if s.life.closed.Load() {
			return nil, nil
		}
		if s.life.extensions != nil {
			if e := s.life.extensions(ctx); e != nil {
				return nil, e
			}
		}
		return fn(ctx)
	})
}

func (s *ownedSession) Close(ctx context.Context) error {
	s.life.invalidate()
	return s.ProviderSession.Close(ctx)
}

type measuredSession struct {
	*ownedSession
	usage func() app.SessionUsage
}

func (s *measuredSession) Usage() app.SessionUsage { return s.usage() }
func wrapSession(session app.ProviderSession, life *workLifetime) app.ProviderSession {
	owned := &ownedSession{ProviderSession: session, life: life}
	if measured, ok := session.(interface{ Usage() app.SessionUsage }); ok {
		return &measuredSession{ownedSession: owned, usage: measured.Usage}
	}
	return owned
}

func (h *Host) prepareOutputEvent(ctx context.Context, ticket *pa.RoomTicket, event *app.ProtocolEvent, check func() error) error {
	if ticket != nil {
		picture, err := h.stageRoomOutputPicture(ctx, *ticket, *event.Output)
		if err != nil {
			return err
		}
		event.RoomPicture = picture
	}
	return check()
}

// stageRoomOutputPicture keeps the verified snapshot under the room's key so
// room history can still render it after the member or its own files are gone.
// A staged picture can only be downloaded once a committed room line names it.
func (h *Host) stageRoomOutputPicture(ctx context.Context, ticket pa.RoomTicket, out pa.Output) (*pa.Attachment, error) {
	pictures := roomPictures(h.o)
	if pictures == nil {
		return nil, nil
	}
	data, mediaType, err := h.o.Outputs.Picture(ctx, ticket.Member, out)
	if err != nil || data == nil {
		return nil, err
	}
	if err = h.rooms.Admit(ctx, ticket); err != nil {
		return nil, err
	}
	picture, err := pictures.Put(ticket.Group, mediaType, data)
	if err != nil {
		return nil, err
	}
	return &picture, nil
}

// botTabKept answers a Bot's release: the tab stays the Bot's, and the person
// takes it over from the Bot's chat.
var botTabKept = json.RawMessage(`{"kept":true,"note":"The tab stays yours so the person can take it over from your chat's browser and hand it back. Tell them what to do there; use close when you no longer need the tab."}`)

// Narrowing a live selection revokes its application-managed capabilities now.
// Additions remain a next-generation change and never enter an old session.
func (h *Host) capturedExtensions(ctx context.Context, q app.OpenRequest) (app.NativeExtensions, error) {
	if h.o.Extensions == nil {
		return app.NativeExtensions{}, failure(pa.Unsupported, "bot_extensions")
	}
	current, e := h.store.Bot(ctx, q.Bot.Key)
	if e != nil {
		return app.NativeExtensions{}, e
	}
	primary := q.PrimaryAgent
	if primary == "" {
		primary = q.Bot.Agent
	}
	if current.Project != q.Bot.Project || current.Agent != primary {
		return app.NativeExtensions{}, failure(pa.Revoked, "extension_scope")
	}
	for index, refs := range [][]pa.ExtensionRef{q.Bot.Extensions.Skills, q.Bot.Extensions.Connectors} {
		now := current.Extensions.Skills
		if index == 1 {
			now = current.Extensions.Connectors
		}
		for _, ref := range refs {
			found := false
			for _, allowed := range now {
				if ref == allowed {
					found = true
					break
				}
			}
			if !found {
				return app.NativeExtensions{}, failure(pa.Revoked, "selected_extension")
			}
		}
	}
	return h.o.Extensions.Resolve(ctx, q.Bot, q.Directory)
}

func (s *ownedSession) UnconfirmedProcesses() []int {
	return app.UnconfirmedProcessesOf(s.ProviderSession)
}

// dispatchScope checks the dispatch_work mode: a Root is whole ownership
// handed to an independent Session, so only a turn with the person's authority
// (a direct message, a room assignment or a verified local request chain) may
// open one.
func dispatchScope(ctx context.Context, person bool) error {
	if mode := pa.DispatchChoiceFrom(ctx).Mode; mode != "" && (mode != pa.DispatchModeRoot || !person) {
		return failure(pa.ScopeDenied, "dispatch_root_origin")
	}
	return nil
}

// peerMemoryEdit refuses what a turn carrying another Bot's request or
// correlated reply may not change. Text from another Bot never becomes memory
// on a Bot's own say: a new short fact becomes a card the person saves with
// one press, any other change waits for the person's own chat, and a request
// from another machine's Bot keeps memory refused outright.
func peerMemoryEdit(origin pa.TurnOrigin, card bool, edit app.MemoryEdit) error {
	if pa.IsPeerRequest(origin) && !card {
		return failure(pa.ScopeDenied, "bot_reply_memory")
	}
	if card && (edit.Append == "" || edit.Old != "" || edit.New != "" || edit.Delete || edit.Note != nil) {
		if origin == pa.BotRequestOrigin {
			return failure(pa.ScopeDenied, "bot_request_memory_card_append_only")
		}
		return failure(pa.ScopeDenied, "bot_reply_memory_card_append_only")
	}
	return nil
}

// writeMemory changes the Bot's memory, or in a turn answering another Bot or
// handling a correlated Bot reply puts the new fact on a memory card for the
// person instead.
func writeMemory(ctx context.Context, r *app.Engine, card bool, q app.OpenRequest, turnID, id string, edit app.MemoryEdit) error {
	if card {
		_, err := r.Decisions.ProposeMemory(ctx, q.Binding.Fence, turnID, edit.Append)
		return err
	}
	_, err := r.MemoryTools.EditMemory(ctx, q.Bot.Key, turnID, id, edit)
	return err
}
