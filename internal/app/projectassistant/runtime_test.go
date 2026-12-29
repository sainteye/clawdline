package projectassistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// This behavioral repository double enforces CAS, atomic idempotency and event
// shape. PA-03 integration must repeat these cases against its SQLite adapter.
type runtimeStore struct {
	Repository
	mu           sync.Mutex
	bot          pa.Bot
	c            pa.Conversation
	turns        map[string]pa.Turn
	order        []string
	bindings     map[string]pa.ExecutionBinding
	messages     []pa.Message
	permissions  map[string]pa.PermissionOffer
	receipts     map[string]pa.Receipt
	events       []pa.Event
	work         []pa.WorkLink
	routineRuns  []pa.RoutineRun
	mutations    []Mutation
	failCommit   bool
	beforeCommit func(m Mutation)
}

func clone[T any](v T) T { b, _ := json.Marshal(v); var x T; _ = json.Unmarshal(b, &x); return x }
func receiptKey(c pa.Command) string {
	return c.Key.MachineID + ":" + c.Key.BotID + ":" + string(c.Operation) + ":" + c.IdempotencyKey
}
func (s *runtimeStore) Bot(context.Context, pa.BotKey) (pa.Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.bot), nil
}
func (s *runtimeStore) Conversation(context.Context, pa.BotKey, string) (pa.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c, nil
}
func (s *runtimeStore) Turn(_ context.Context, _ pa.BotKey, id string) (pa.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.turns[id]
	if !ok {
		return x, runtimeFailure(pa.NotFound, "turn")
	}
	return clone(x), nil
}
func (s *runtimeStore) Binding(_ context.Context, _ pa.BotKey, id string) (pa.ExecutionBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.bindings[id]
	if !ok {
		return x, runtimeFailure(pa.NotFound, "binding")
	}
	return x, nil
}
func (s *runtimeStore) Permission(_ context.Context, _ pa.BotKey, id string) (pa.PermissionOffer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.permissions[id]
	if !ok {
		return x, runtimeFailure(pa.NotFound, "permission")
	}
	return clone(x), nil
}
func (s *runtimeStore) PendingTurns(context.Context, pa.BotKey) ([]pa.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []pa.Turn
	for _, id := range s.order {
		x := s.turns[id]
		switch x.State {
		case pa.TurnQueued, pa.TurnAccepted, pa.TurnRunning, pa.TurnWaitingPermission, pa.TurnUnknown:
			out = append(out, clone(x))
		}
	}
	return pa.OrderQueue(out), nil
}
func (s *runtimeStore) Receipt(_ context.Context, c pa.Command) (*pa.Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x, ok := s.receipts[receiptKey(c)]; ok {
		return &x, nil
	}
	return nil, nil
}
func (s *runtimeStore) Commit(_ context.Context, m Mutation) (pa.Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failCommit {
		return pa.Receipt{}, runtimeFailure(pa.OutcomeUnknown, "injected_store_failure")
	}
	if s.beforeCommit != nil {
		s.beforeCommit(m)
	}
	if x, ok := s.receipts[receiptKey(m.Command)]; ok {
		if x.Command != m.Command {
			return x, runtimeFailure(pa.IdempotencyConflict, "receipt")
		}
		return x, nil
	}
	if m.ExpectedVersion != s.bot.Version || m.Bot == nil || m.Bot.Version != s.bot.Version+1 {
		return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "bot")
	}
	for i := range m.Events {
		m.Events[i].Seq = int64(len(s.events) + i + 1)
		e := m.Events[i]
		if err := pa.ValidateEvent(e); err != nil {
			return pa.Receipt{}, err
		}
	}
	s.bot = clone(*m.Bot)
	if m.Conversation != nil {
		s.c = *m.Conversation
	}
	for _, id := range m.AcknowledgeUnknown {
		s.turns[id] = s.turns[id].AcknowledgeUnknown()
	}
	if m.Turn != nil {
		if _, ok := s.turns[m.Turn.ID]; !ok {
			s.order = append(s.order, m.Turn.ID)
		}
		s.turns[m.Turn.ID] = clone(*m.Turn)
	}
	if m.Binding != nil {
		s.bindings[m.Binding.Fence.BindingID] = *m.Binding
	}
	for _, msg := range m.Messages {
		duplicate := false
		for _, old := range s.messages {
			if old.ID == msg.ID {
				duplicate = true
			}
		}
		if !duplicate {
			msg.Seq = int64(len(s.messages) + 1)
			s.messages = append(s.messages, msg)
		}
	}
	for _, p := range m.Permissions {
		s.permissions[p.ID] = clone(p)
	}
	s.work = append(s.work, clone(m.WorkLinks)...)
	s.events = append(s.events, clone(m.Events)...)
	s.receipts[receiptKey(m.Command)] = m.Receipt
	s.mutations = append(s.mutations, clone(m))
	return m.Receipt, nil
}
func (s *runtimeStore) Export(context.Context, pa.BotKey) (Export, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var turns []pa.Turn
	for _, id := range s.order {
		turns = append(turns, clone(s.turns[id]))
	}
	var bindings []pa.ExecutionBinding
	for _, b := range s.bindings {
		bindings = append(bindings, clone(b))
	}
	var permissions []pa.PermissionOffer
	for _, offer := range s.permissions {
		permissions = append(permissions, clone(offer))
	}
	return Export{Bot: clone(s.bot), Conversation: s.c, Messages: clone(s.messages), WorkLinks: clone(s.work), Turns: turns, Bindings: bindings, Permissions: permissions, RoutineRuns: clone(s.routineRuns)}, nil
}

type runtimeMemory struct {
	Memory
	mu       sync.Mutex
	current  pa.MemoryRevision
	snapshot pa.ContextSnapshot
	inside   atomic.Bool
}

func (m *runtimeMemory) Current(context.Context, pa.BotKey) (pa.MemoryRevision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return clone(m.current), nil
}
func (m *runtimeMemory) Snapshot(context.Context, pa.BotKey) (pa.ContextSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return clone(m.snapshot), nil
}
func (m *runtimeMemory) WithCurrent(_ context.Context, _ pa.BotKey, revision int64, f func(pa.ContextSnapshot) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if revision != m.current.Revision {
		return runtimeFailure(pa.ContextStale, "revision")
	}
	m.inside.Store(true)
	defer m.inside.Store(false)
	return f(clone(m.snapshot))
}

type runtimeResolver struct{ scope pa.ProjectScope }

func (r runtimeResolver) Resolve(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error) {
	return pa.ProjectResolution{Scope: r.scope, Directory: "/scripted-project", Available: true, Current: true}, nil
}

type runtimeBridge struct {
	store *runtimeStore
	WorkBridge
	calls   atomic.Int64
	failure error
}

func (b *runtimeBridge) Dispatch(_ context.Context, q pa.WorkRequest) (pa.WorkLink, error) {
	b.calls.Add(1)
	if b.failure != nil {
		return pa.WorkLink{}, b.failure
	}
	link := pa.WorkLink{ID: "broker-link", TaskID: "owned-task", Fence: q.Actor.Fence, TurnID: q.TurnID, State: pa.WorkAccepted}
	if b.store != nil {
		b.store.mu.Lock()
		b.store.work = append(b.store.work, link)
		b.store.mu.Unlock()
	}
	return link, nil
}

type runtimeProvider struct {
	mu       sync.Mutex
	opens    []OpenRequest
	sessions []*runtimeSession
	sent     chan PromptRequest
	memory   *runtimeMemory
	sendErr  error
	capsErr  error
	// refuseResume answers a resuming open as a native side that cannot load
	// the session (its transcript moved).
	refuseResume bool
	// onCapabilities runs inside every capability read, the slow step
	// before a turn starts.
	onCapabilities func()
	// wrap, when set, decorates each opened session (for optional ports).
	wrap func(*runtimeSession) ProviderSession
}

func (p *runtimeProvider) Capabilities(_ context.Context, b pa.Bot) (pa.Capabilities, error) {
	if p.onCapabilities != nil {
		p.onCapabilities()
	}
	return pa.Capabilities{Key: b.Key, Project: b.Project, Agent: b.Agent, CLIVersion: "scripted", AdapterVersion: "scripted", Evidence: "scripted-only", ReadOnlyEnforced: true, NativeMemory: pa.NativeMemoryDisabled, NativeMemoryVerified: true, Resume: true}, p.capsErr
}
func (p *runtimeProvider) Open(_ context.Context, q OpenRequest, sink func(context.Context, ProtocolEvent) error) (ProviderSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if q.Resume && p.refuseResume {
		p.opens = append(p.opens, q)
		return nil, runtimeFailure(pa.ResumeUnsupported, "native_session_missing")
	}
	s := &runtimeSession{p: p, sink: sink, q: q, reply: make(chan PromptResult, 1), err: make(chan error, 1), cancel: make(chan struct{}), answered: make(chan string, 1)}
	p.opens = append(p.opens, q)
	p.sessions = append(p.sessions, s)
	if p.wrap != nil {
		return p.wrap(s), nil
	}
	return s, nil
}
func (p *runtimeProvider) session() *runtimeSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[len(p.sessions)-1]
}
func (p *runtimeProvider) count() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.opens) }

type runtimeSession struct {
	p          *runtimeProvider
	sink       func(context.Context, ProtocolEvent) error
	q          OpenRequest
	reply      chan PromptResult
	err        chan error
	cancel     chan struct{}
	once       sync.Once
	answered   chan string
	sendInside bool
	waitInside bool
}

func (s *runtimeSession) SessionID() string { return "native-session" }
func (s *runtimeSession) Send(_ context.Context, q PromptRequest) (PendingPrompt, error) {
	s.sendInside = s.p.memory.inside.Load()
	s.p.sent <- q
	if s.p.sendErr != nil {
		return nil, s.p.sendErr
	}
	return s, nil
}
func (s *runtimeSession) Wait(ctx context.Context) (PromptResult, error) {
	s.waitInside = s.p.memory.inside.Load()
	select {
	case q := <-s.reply:
		return q, nil
	case e := <-s.err:
		return PromptResult{}, e
	case <-ctx.Done():
		return PromptResult{}, ctx.Err()
	case <-s.cancel:
		return PromptResult{}, runtimeFailure(pa.ExecutionEffectUnknown, "cancelled")
	}
}
func (s *runtimeSession) Answer(_ context.Context, _ string, option string) error {
	s.answered <- option
	return nil
}
func (s *runtimeSession) Cancel(context.Context) error {
	s.once.Do(func() { close(s.cancel) })
	return nil
}
func (s *runtimeSession) Close(context.Context) error { return nil }

type runtimeFixture struct {
	r        *Engine
	store    *runtimeStore
	memory   *runtimeMemory
	provider *runtimeProvider
	source   pa.SourceStatus
	key      pa.BotKey
	scope    pa.ProjectScope
	seq      atomic.Int64
	revoked  atomic.Bool
}

func newRuntimeFixture(t *testing.T) *runtimeFixture {
	t.Helper()
	f := &runtimeFixture{key: pa.BotKey{MachineID: "machine", BotID: "bot"}, scope: pa.ProjectScope{MachineID: "machine", ProjectID: "project", CanonicalID: "repo", Kind: pa.RepositoryProject}}
	f.store = &runtimeStore{bot: pa.Bot{Key: f.key, Project: f.scope, ConversationID: "chat", Version: 1, Agent: pa.Codex, Instructions: pa.InstructionSnapshot{Revision: 1, Text: "fixed"}}, c: pa.Conversation{Key: f.key, ID: "chat"}, turns: map[string]pa.Turn{}, bindings: map[string]pa.ExecutionBinding{}, permissions: map[string]pa.PermissionOffer{}, receipts: map[string]pa.Receipt{}}
	m := pa.MemoryRevision{Key: f.key, Project: f.scope, Revision: 1}
	f.memory = &runtimeMemory{current: m, snapshot: pa.ContextSnapshot{Memory: m, ProvenanceComplete: true}}
	f.provider = &runtimeProvider{sent: make(chan PromptRequest, pa.MaxAutomationBacklog), memory: f.memory}
	f.source = pa.SourceStatus{MachineID: "machine", State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive}
	var err error
	f.r, err = NewRuntime(RuntimeOptions{Repository: f.store, Memory: f.memory, WorkBridge: &runtimeBridge{store: f.store}, ProjectResolver: runtimeResolver{f.scope}, Provider: f.provider, Clock: time.Now, ID: func() string { return fmt.Sprint(f.seq.Add(1)) }, Authorize: func(context.Context, pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
		s := f.source
		if f.revoked.Load() {
			s.State = pa.SourceRevoked
		}
		return pa.FeatureState{Enabled: true}, s, nil
	}, Limits: RuntimeLimits{MaxBots: 2, PromptTimeout: time.Second * 5, CleanupTimeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = f.r.Disable(context.Background(), pa.ProjectSelection{MachineID: "machine", ProjectID: "project"})
	})
	return f
}
func (f *runtimeFixture) submit(t *testing.T, text, id string) (pa.Receipt, error) {
	t.Helper()
	f.store.mu.Lock()
	fence := currentFence(f.store.bot, f.store.c)
	f.store.mu.Unlock()
	return f.r.Submit(context.Background(), Submission{Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: id, ContentHash: strings.Repeat("a", 64)}, Message: pa.SendMessage{Fence: fence, Text: text}, Feature: pa.FeatureState{Enabled: true}, Source: f.source})
}
func receivePrompt(t *testing.T, p *runtimeProvider) PromptRequest {
	t.Helper()
	select {
	case q := <-p.sent:
		return q
	case <-time.After(time.Second * 3):
		t.Fatal("prompt not sent")
		return PromptRequest{}
	}
}
func eventually(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second * 3)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not become true")
}
func awaitTurn(t *testing.T, f *runtimeFixture, id string, state pa.TurnState) {
	t.Helper()
	eventually(t, func() bool { x, _ := f.store.Turn(context.Background(), f.key, id); return x.State == state })
}

func TestRuntimeLazySerialDurableAdmission(t *testing.T) {
	f := newRuntimeFixture(t)
	if f.provider.count() != 0 {
		t.Fatal("constructor launched process")
	}
	a, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	if q.Turn.ID != a.ResourceID {
		t.Fatal("receipt is not accepted turn")
	}
	b, err := f.submit(t, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	if f.provider.count() != 1 {
		t.Fatal("queued turn launched concurrent process")
	}
	f.provider.session().reply <- PromptResult{FinalText: "first"}
	awaitTurn(t, f, a.ResourceID, pa.TurnSucceeded)
	q2 := receivePrompt(t, f.provider)
	if q2.Text != "two" || q2.Turn.Fence.Generation <= q.Turn.Fence.Generation {
		t.Fatalf("bad queued continuation: %+v", q2)
	}
	f.provider.session().reply <- PromptResult{FinalText: "second"}
	awaitTurn(t, f, b.ResourceID, pa.TurnSucceeded)
	f.provider.mu.Lock()
	for _, s := range f.provider.sessions {
		if !s.sendInside || s.waitInside {
			t.Fatal("memory lock covers wrong phase")
		}
	}
	f.provider.mu.Unlock()
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	if len(f.store.messages) != 4 {
		t.Fatalf("messages=%d", len(f.store.messages))
	}
}

func TestRuntimePermissionAndExplicitReplyWhilePromptPending(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	s := f.provider.session()
	offer := pa.PermissionOffer{ID: "offer", Fence: q.Turn.Fence, TurnID: q.Turn.ID, NativeRequestID: "7", ExpiresAt: time.Now().Add(time.Minute), Options: []pa.PermissionOption{{ID: "once", Kind: pa.AllowOnce, Allow: true, ReadOnly: true}, {ID: "always", Kind: pa.AllowAlways, Allow: true, ReadOnly: true}}}
	if err = s.sink(context.Background(), ProtocolEvent{ID: "offer", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	// Always allow is a valid answer since 2026-11-14 (Codync); this test
	// answers once.
	answer := AnswerRequest{Command: pa.Command{Key: f.key, Operation: pa.AnswerOperation, IdempotencyKey: "answer", ContentHash: strings.Repeat("b", 64)}, Answer: pa.PermissionAnswer{Fence: q.Turn.Fence, TurnID: q.Turn.ID, OfferID: "offer", OptionID: "once"}}
	answered, err := f.r.Answer(context.Background(), answer)
	if err != nil {
		t.Fatal(err)
	}
	if answered.State != pa.EffectDelivered {
		t.Fatalf("a delivered answer reported %s", answered.State)
	}
	select {
	case option := <-s.answered:
		if option != "once" {
			t.Fatal(option)
		}
	default:
		t.Fatal("permission blocked by prompt")
	}
	e := ProtocolEvent{ID: "visible", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Message: "explicit"}
	if err = s.sink(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if err = s.sink(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	second := e
	second.ID = "visible-result"
	second.Message = "second result"
	if err = s.sink(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if err = s.sink(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	s.reply <- PromptResult{FinalText: "duplicate fallback"}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	if len(f.store.messages) != 3 || f.store.messages[1].Text != "explicit" || f.store.messages[2].Text != "second result" {
		t.Fatalf("reply=%+v", f.store.messages)
	}
}

func TestRuntimeStopCancelsQueueAndRejectsLateEvents(t *testing.T) {
	f := newRuntimeFixture(t)
	a, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	s := f.provider.session()
	b, err := f.submit(t, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.r.Stop(context.Background(), StopRequest{Command: pa.Command{Key: f.key, Operation: pa.StopOperation, IdempotencyKey: "stop", ContentHash: strings.Repeat("c", 64)}, Fence: q.Turn.Fence, TurnID: q.Turn.ID})
	if err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, a.ResourceID, pa.TurnUnknown)
	awaitTurn(t, f, b.ResourceID, pa.TurnCancelled)
	if err = s.sink(context.Background(), ProtocolEvent{ID: "late", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Message: "late"}); err == nil {
		t.Fatal("late event accepted")
	}
}

func TestRuntimeForgetStartsFilteredBindingAndNextInstructionSnapshot(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	first := receivePrompt(t, f.provider)
	s := f.provider.session()
	f.store.mu.Lock()
	f.store.bot.Instructions = pa.InstructionSnapshot{Revision: 2, Text: "new fixed"}
	f.store.bot.Version++
	f.store.mu.Unlock()
	f.memory.mu.Lock()
	f.memory.current.Revision = 2
	f.memory.current.ForgottenThrough = 2
	f.memory.current.ForgottenSourceIDs = []string{"old"}
	f.memory.snapshot = pa.ContextSnapshot{Memory: f.memory.current, ProvenanceComplete: true}
	f.memory.mu.Unlock()
	s.reply <- PromptResult{FinalText: "done"}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	rec, err = f.submit(t, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	second := receivePrompt(t, f.provider)
	if second.Turn.Instructions.Revision != 2 || second.Turn.MemoryRevision != 2 || second.Context.Text != "" {
		t.Fatalf("snapshot=%+v", second)
	}
	if first.Handoff == nil || second.Handoff == nil || second.Handoff.Identity != second.Turn.Fence || second.Handoff.Instructions != second.Turn.Instructions {
		t.Fatal("fresh binding did not receive its captured handoff", first.Handoff, second.Handoff)
	}
	if _, err := second.Handoff.Opening(second.Turn, second.Context); err != nil {
		t.Fatal(err)
	}

	f.provider.mu.Lock()
	open := f.provider.opens[len(f.provider.opens)-1]
	f.provider.mu.Unlock()
	if open.Resume || open.Binding.Fence.BindingID == first.Turn.Fence.BindingID {
		t.Fatal("forgotten opaque session resumed")
	}
	f.provider.session().reply <- PromptResult{}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
}

func TestRuntimeUnknownWritesAndRestartNeverReplay(t *testing.T) {
	f := newRuntimeFixture(t)
	f.provider.sendErr = runtimeFailure(pa.ExecutionEffectUnknown, "partial_stdin")
	rec, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	awaitTurn(t, f, rec.ResourceID, pa.TurnUnknown)
	replayed, err := f.submit(t, "one", "one")
	if err != nil || replayed.ID != rec.ID {
		t.Fatalf("replay=%+v %v", replayed, err)
	}
	if err = f.r.Recover(context.Background(), f.key); err != nil {
		t.Fatal(err)
	}
	if f.provider.count() != 1 {
		t.Fatal("unknown prompt replayed")
	}
}

func TestRuntimeAdmissionRefusesCapabilityAndPersistenceFailure(t *testing.T) {
	f := newRuntimeFixture(t)
	f.provider.capsErr = runtimeFailure(pa.MemoryIsolationUnverified, "native_memory")
	if _, err := f.submit(t, "one", "one"); pa.Code(err) != pa.MemoryIsolationUnverified {
		t.Fatal(err)
	}
	f.provider.capsErr = nil
	f.store.mu.Lock()
	f.store.failCommit = true
	f.store.mu.Unlock()
	if _, err := f.submit(t, "one", "one"); err == nil {
		t.Fatal("durable failure acknowledged")
	}
	if f.provider.count() != 0 {
		t.Fatal("failed accept launched process")
	}
}

func TestRuntimeFreshRevocationPreventsIncomingEffects(t *testing.T) {
	f := newRuntimeFixture(t)
	_, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	f.revoked.Store(true)
	if err = f.provider.session().sink(context.Background(), ProtocolEvent{ID: "revoked", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Message: "forbidden"}); pa.Code(err) != pa.Revoked {
		t.Fatal(err)
	}
}

func TestRuntimeLongQueueCanBeStoppedBeforeNativeExecution(t *testing.T) {
	f := newRuntimeFixture(t)
	if _, err := f.submit(t, "active", "active"); err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	for i := range 25 {
		if _, err := f.submit(t, "queued", fmt.Sprint(i)); err != nil {
			t.Fatal(i, err)
		}
	}
	f.store.mu.Lock()
	fence := currentFence(f.store.bot, f.store.c)
	f.store.mu.Unlock()
	if _, err := f.r.Stop(context.Background(), StopRequest{Command: pa.Command{Key: f.key, Operation: pa.StopOperation, IdempotencyKey: "stop-all", ContentHash: strings.Repeat("d", 64)}, Fence: fence}); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { f.r.mu.Lock(); defer f.r.mu.Unlock(); return len(f.r.actors) == 0 })
	if f.provider.count() != 1 {
		t.Fatal("stopped queue launched another process")
	}
}

func TestRuntimeRecoverRunningTurnBecomesUnknownWithoutProcess(t *testing.T) {
	f := newRuntimeFixture(t)
	fence := pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat", BindingID: "old", Generation: 1}
	f.store.mu.Lock()
	f.store.c.BindingID = "old"
	f.store.c.Generation = 1
	f.store.c.ActiveTurnID = "interrupted"
	f.store.turns["interrupted"] = pa.Turn{ID: "interrupted", Fence: fence, State: pa.TurnRunning}
	f.store.order = []string{"interrupted"}
	f.store.bindings["old"] = pa.ExecutionBinding{Fence: fence, Agent: pa.Codex, NativeSessionID: "opaque", MemoryRevision: 1, InstructionRevision: 1}
	f.store.mu.Unlock()
	if err := f.r.Recover(context.Background(), f.key); err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, "interrupted", pa.TurnUnknown)
	if f.provider.count() != 0 {
		t.Fatal("interrupted native prompt replayed")
	}
}

func TestRuntimeActiveBotSlotsRefuseBeforePersistence(t *testing.T) {
	f := newRuntimeFixture(t)
	f.r.o.Limits.MaxBots = 1
	foreign, err := f.r.acquire(pa.BotKey{MachineID: "machine", BotID: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.submit(t, "full", "one"); pa.Code(err) != pa.CapacityFull {
		t.Fatal(err)
	}
	f.store.mu.Lock()
	n := len(f.store.turns)
	f.store.mu.Unlock()
	if n != 0 {
		t.Fatal("capacity refusal persisted orphan work")
	}
	f.r.release(foreign)
}

func TestRuntimeWorkBridgeUnknownNeverDispatchesTwice(t *testing.T) {
	f := newRuntimeFixture(t)
	bridge := f.r.o.WorkBridge.(*runtimeBridge)
	bridge.failure = runtimeFailure(pa.OutcomeUnknown, "broker_after_accept")
	_, err := f.submit(t, "change it", "one")
	if err != nil {
		t.Fatal(err)
	}
	prompt := receivePrompt(t, f.provider)
	q := pa.WorkRequest{Actor: pa.AssistantExecutionActor{CapabilityID: "host-issued", Fence: prompt.Turn.Fence, ExpiresAt: time.Now().Add(time.Minute), Operations: []pa.ActorOperation{pa.DispatchWork}}, Command: pa.Command{Key: f.key, Operation: pa.DispatchOperation, IdempotencyKey: "dispatch", ContentHash: strings.Repeat("e", 64)}, TurnID: prompt.Turn.ID, Brief: "Change in isolated checkout", Claims: []string{"owned.go"}}
	if _, err = f.r.DispatchWork(context.Background(), q); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatal(err)
	}
	if _, err = f.r.DispatchWork(context.Background(), q); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatal(err)
	}
	// The same key and content is handed back to the bridge, which owns the
	// broker facts: it recovers an accepted task and refuses an unknown
	// admission (TestWorkBridgeDoesNotReplayPreparedUnknownWithoutBrokerTask).
	// The Engine never writes a second receipt or invents another key.
	if bridge.calls.Load() != 2 {
		t.Fatalf("bridge calls = %d, want the original and one same-key inspection", bridge.calls.Load())
	}
}

func TestRuntimeWorkBridgeKeepsPersistedLink(t *testing.T) {
	f := newRuntimeFixture(t)
	_, err := f.submit(t, "change it", "one")
	if err != nil {
		t.Fatal(err)
	}
	prompt := receivePrompt(t, f.provider)
	q := pa.WorkRequest{Actor: pa.AssistantExecutionActor{CapabilityID: "host-issued", Fence: prompt.Turn.Fence, ExpiresAt: time.Now().Add(time.Minute), Operations: []pa.ActorOperation{pa.DispatchWork}}, Command: pa.Command{Key: f.key, Operation: pa.DispatchOperation, IdempotencyKey: "dispatch", ContentHash: strings.Repeat("f", 64)}, TurnID: prompt.Turn.ID, Brief: "Change in isolated checkout", Claims: []string{"owned.go"}}
	link, err := f.r.DispatchWork(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	if len(f.store.work) != 1 || f.store.work[0].ID != link.ID || link.TaskID != "owned-task" {
		t.Fatal("missing broker link")
	}
}

type projectedRuntimeBridge struct {
	WorkBridge
	store      *runtimeStore
	projection func(pa.WorkLink) *pa.WorkLink
}

func (b projectedRuntimeBridge) Dispatch(_ context.Context, q pa.WorkRequest) (pa.WorkLink, error) {
	link := pa.WorkLink{ID: "persisted", TaskID: "task", Fence: q.Actor.Fence, TurnID: q.TurnID, State: pa.WorkAccepted}
	if projected := b.projection(link); projected != nil {
		b.store.mu.Lock()
		b.store.work = append(b.store.work, *projected)
		b.store.mu.Unlock()
	}
	return link, nil
}
func TestRuntimeWorkBridgeChecksPersistedOwnerAndReturnsAdvancedState(t *testing.T) {
	for _, mode := range []string{"missing", "foreign task", "advanced"} {
		t.Run(mode, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.r.o.WorkBridge = projectedRuntimeBridge{store: f.store, projection: func(link pa.WorkLink) *pa.WorkLink {
				switch mode {
				case "missing":
					return nil
				case "foreign task":
					link.TaskID = "foreign"
				case "advanced":
					link.State = pa.WorkCompleted
				}
				return &link
			}}
			if _, e := f.submit(t, "work", "one"); e != nil {
				t.Fatal(e)
			}
			prompt := receivePrompt(t, f.provider)
			q := pa.WorkRequest{Actor: pa.AssistantExecutionActor{CapabilityID: "host-issued", Fence: prompt.Turn.Fence, ExpiresAt: time.Now().Add(time.Minute), Operations: []pa.ActorOperation{pa.DispatchWork}}, Command: pa.Command{Key: f.key, Operation: pa.DispatchOperation, IdempotencyKey: "work", ContentHash: strings.Repeat("f", 64)}, TurnID: prompt.Turn.ID, Brief: "Change owned.go", Claims: []string{"owned.go"}}
			link, e := f.r.DispatchWork(context.Background(), q)
			switch mode {
			case "missing":
				if pa.Code(e) != pa.OutcomeUnknown {
					t.Fatal(e)
				}
			case "foreign task":
				if pa.Code(e) != pa.ScopeDenied {
					t.Fatal(e)
				}
			case "advanced":
				if e != nil || link.State != pa.WorkCompleted {
					t.Fatal(link, e)
				}
			}
			f.store.mu.Lock()
			defer f.store.mu.Unlock()
			for _, event := range f.store.events {
				if event.Kind == pa.WorkUpdated {
					t.Fatal("Engine projected a second bridge-owned work event")
				}
			}
		})
	}
}

func TestRuntimeAutoReadAnswersOnlyVerifiedOnceOption(t *testing.T) {
	f := newRuntimeFixture(t)
	f.store.mu.Lock()
	f.store.bot.PermissionPolicy = pa.AutoRead
	f.store.mu.Unlock()
	_, err := f.submit(t, "read", "one")
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	s := f.provider.session()
	offer := pa.PermissionOffer{ID: "read", Fence: q.Turn.Fence, TurnID: q.Turn.ID, NativeRequestID: "read", ExpiresAt: time.Now().Add(time.Minute), Options: []pa.PermissionOption{{ID: "always", Kind: pa.AllowAlways, Allow: true, ReadOnly: true}, {ID: "write", Kind: pa.AllowOnce, Allow: true}, {ID: "read-once", Kind: pa.AllowOnce, Allow: true, ReadOnly: true}}}
	if err = s.sink(context.Background(), ProtocolEvent{ID: "read", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	select {
	case option := <-s.answered:
		if option != "read-once" {
			t.Fatal(option)
		}
	default:
		t.Fatal("read policy did not answer")
	}
}

func (f *runtimeFixture) submitQuote(t *testing.T, text, id, quote string) (pa.Receipt, error) {
	t.Helper()
	f.store.mu.Lock()
	fence := currentFence(f.store.bot, f.store.c)
	f.store.mu.Unlock()
	return f.r.Submit(context.Background(), Submission{Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: id, ContentHash: strings.Repeat("a", 64)}, Message: pa.SendMessage{Fence: fence, Text: text, QuoteMessageID: quote}, Feature: pa.FeatureState{Enabled: true}, Source: f.source})
}

func TestRuntimeQuoteReachesProviderWithoutChangingStoredUserText(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "first", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	f.provider.session().reply <- PromptResult{FinalText: "precise quoted body"}
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)
	second, err := f.submitQuote(t, "explain this", "two", "reply-"+first.ResourceID)
	if err != nil {
		t.Fatal(err)
	}
	prompt := receivePrompt(t, f.provider)
	if prompt.Quote == nil || prompt.Quote.Text != "precise quoted body" || prompt.Text != "explain this" {
		t.Fatalf("quote not provided separately: %+v", prompt)
	}
	f.store.mu.Lock()
	for _, m := range f.store.messages {
		if m.TurnID == second.ResourceID && m.Kind == pa.UserMessage && m.Text != "explain this" {
			t.Fatal("user text changed")
		}
	}
	f.store.mu.Unlock()
	f.provider.session().reply <- PromptResult{FinalText: "done"}
	awaitTurn(t, f, second.ResourceID, pa.TurnSucceeded)
}

func TestRuntimeForgetRejectsQuoteBeforeAnotherProcess(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "first", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	f.provider.session().reply <- PromptResult{FinalText: "old body"}
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)
	f.memory.mu.Lock()
	f.memory.current.Revision = 2
	f.memory.current.ForgottenThrough = 2
	f.memory.snapshot = pa.ContextSnapshot{Memory: f.memory.current, ProvenanceComplete: true}
	f.memory.mu.Unlock()
	if _, err = f.submitQuote(t, "quote", "two", "reply-"+first.ResourceID); pa.Code(err) != pa.ContextStale {
		t.Fatal(err)
	}
	if f.provider.count() != 1 {
		t.Fatal("forgotten quote launched provider")
	}
}

func TestRuntimeQuoteWithUnknownWriteNeverReplays(t *testing.T) {
	f := newRuntimeFixture(t)
	first, err := f.submit(t, "first", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	f.provider.session().reply <- PromptResult{FinalText: "reference"}
	awaitTurn(t, f, first.ResourceID, pa.TurnSucceeded)
	f.provider.sendErr = runtimeFailure(pa.ExecutionEffectUnknown, "partial_stdin")
	second, err := f.submitQuote(t, "quote", "two", "reply-"+first.ResourceID)
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	awaitTurn(t, f, second.ResourceID, pa.TurnUnknown)
	if _, err = f.submitQuote(t, "quote", "two", "reply-"+first.ResourceID); err != nil {
		t.Fatal(err)
	}
	if f.provider.count() != 2 {
		t.Fatal("quote unknown effect replayed")
	}
}

func TestRuntimeStopTerminatesPendingPermissionInSameMutation(t *testing.T) {
	f := newRuntimeFixture(t)
	_, err := f.submit(t, "read", "one")
	if err != nil {
		t.Fatal(err)
	}
	prompt := receivePrompt(t, f.provider)
	s := f.provider.session()
	offer := pa.PermissionOffer{ID: "pending-stop", Fence: prompt.Turn.Fence, TurnID: prompt.Turn.ID, NativeRequestID: "native-stop", ExpiresAt: time.Now().Add(time.Minute), Options: []pa.PermissionOption{{ID: "reject", Kind: pa.RejectOnce}}}
	if err = s.sink(context.Background(), ProtocolEvent{ID: offer.ID, Fence: offer.Fence, TurnID: offer.TurnID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	stop := StopRequest{Command: pa.Command{Key: f.key, Operation: pa.StopOperation, IdempotencyKey: "stop-permission", ContentHash: strings.Repeat("b", 64)}, Fence: prompt.Turn.Fence, TurnID: prompt.Turn.ID}
	first, err := f.r.Stop(context.Background(), stop)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.r.Stop(context.Background(), stop)
	if err != nil || first.ID != second.ID {
		t.Fatalf("repeated stop=%v %v", second, err)
	}
	f.store.mu.Lock()
	stored := f.store.permissions[offer.ID]
	active := f.store.c.ActiveTurnID
	atomic := false
	for _, m := range f.store.mutations {
		if m.Turn != nil && m.Turn.ID == prompt.Turn.ID && m.Turn.State == pa.TurnUnknown && m.Conversation != nil && m.Conversation.ActiveTurnID == "" {
			for _, p := range m.Permissions {
				if p.ID == offer.ID && p.State == pa.PermissionUnknown {
					for _, e := range m.Events {
						if e.Kind == pa.PermissionAnswered && e.Permission != nil && e.Permission.ID == offer.ID {
							atomic = true
						}
					}
				}
			}
		}
	}
	pending := 0
	for _, p := range f.store.permissions {
		if p.State == pa.PermissionPending {
			pending++
		}
	}
	f.store.mu.Unlock()
	if stored.State != pa.PermissionUnknown || active != "" || !atomic || pending != 0 {
		t.Fatalf("terminal aggregate not atomic: state=%s active=%s atomic=%v pending=%d", stored.State, active, atomic, pending)
	}
	answer := AnswerRequest{Command: pa.Command{Key: f.key, Operation: pa.AnswerOperation, IdempotencyKey: "late-answer", ContentHash: strings.Repeat("c", 64)}, Answer: pa.PermissionAnswer{Fence: offer.Fence, OfferID: offer.ID, TurnID: offer.TurnID, OptionID: "reject"}}
	if _, err = f.r.Answer(context.Background(), answer); err == nil {
		t.Fatal("late answer reactivated permission")
	}
	if err = s.sink(context.Background(), ProtocolEvent{ID: "late-native", Fence: offer.Fence, TurnID: offer.TurnID, Permission: &offer}); err == nil {
		t.Fatal("late event reactivated permission")
	}
	select {
	case <-s.answered:
		t.Fatal("stop produced an extra permission answer")
	default:
	}
}

func TestRuntimeKnownCompletionCancelsOnlyStillPendingPermissions(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "read", "one")
	if err != nil {
		t.Fatal(err)
	}
	prompt := receivePrompt(t, f.provider)
	s := f.provider.session()
	makeOffer := func(id string, expiry time.Time) pa.PermissionOffer {
		return pa.PermissionOffer{ID: id, Fence: prompt.Turn.Fence, TurnID: prompt.Turn.ID, NativeRequestID: id, ExpiresAt: expiry, Options: []pa.PermissionOption{{ID: "reject", Kind: pa.RejectOnce}}}
	}
	for _, offer := range []pa.PermissionOffer{makeOffer("pending", time.Now().Add(time.Minute)), makeOffer("expired", time.Now().Add(-time.Minute)), makeOffer("resolved", time.Now().Add(time.Minute))} {
		p := offer
		if err = s.sink(context.Background(), ProtocolEvent{ID: p.ID, Fence: p.Fence, TurnID: p.TurnID, Permission: &p}); err != nil {
			t.Fatal(err)
		}
	}
	answer := AnswerRequest{Command: pa.Command{Key: f.key, Operation: pa.AnswerOperation, IdempotencyKey: "resolve-one", ContentHash: strings.Repeat("d", 64)}, Answer: pa.PermissionAnswer{Fence: prompt.Turn.Fence, OfferID: "resolved", TurnID: prompt.Turn.ID, OptionID: "reject"}}
	if _, err = f.r.Answer(context.Background(), answer); err != nil {
		t.Fatal(err)
	}
	<-s.answered
	f.store.mu.Lock()
	prior := makeOffer("already-unknown", time.Now().Add(time.Minute))
	prior.State = pa.PermissionUnknown
	prior.SelectedOptionID = "reject"
	f.store.permissions[prior.ID] = prior
	f.store.mu.Unlock()
	s.reply <- PromptResult{FinalText: "done"}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	for id, want := range map[string]pa.PermissionState{"pending": pa.PermissionCancelled, "expired": pa.PermissionExpired, "resolved": pa.PermissionResolved, "already-unknown": pa.PermissionUnknown} {
		if f.store.permissions[id].State != want {
			t.Fatalf("%s state=%s want=%s", id, f.store.permissions[id].State, want)
		}
	}
	if f.store.permissions["already-unknown"].SelectedOptionID != "reject" {
		t.Fatal("prior unknown answer overwritten")
	}
	select {
	case <-s.answered:
		t.Fatal("completion sent extra native permission answer")
	default:
	}
}

func TestRuntimeDeadlineClearsPermissionWaitAndRetainsUnknownTurn(t *testing.T) {
	f := newRuntimeFixture(t)
	f.r.o.Limits.PromptTimeout = 600 * time.Millisecond
	rec, err := f.submit(t, "deadline", "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	prompt := receivePrompt(t, f.provider)
	s := f.provider.session()
	offer := pa.PermissionOffer{ID: "pending-deadline", Fence: prompt.Turn.Fence, TurnID: prompt.Turn.ID, NativeRequestID: "deadline-native",
		ExpiresAt: prompt.Turn.StartedAt.Add(300 * time.Millisecond), Options: []pa.PermissionOption{{ID: "once", Kind: pa.AllowOnce, Allow: true}}}
	if err := s.sink(context.Background(), ProtocolEvent{ID: offer.ID, Fence: offer.Fence, TurnID: offer.TurnID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, rec.ResourceID, pa.TurnUnknown)
	f.store.mu.Lock()
	stored, turn, active := f.store.permissions[offer.ID], f.store.turns[offer.TurnID], f.store.c.ActiveTurnID
	f.store.mu.Unlock()
	if stored.State != pa.PermissionExpired || stored.SelectedOptionID != "" || active != "" || turn.Failure == nil || turn.Failure.Field != "prompt_timeout" {
		t.Fatalf("expired permission or timed-out turn did not settle: permission=%s active=%s failure=%v", stored.State, active, turn.Failure)
	}
	select {
	case <-s.answered:
		t.Fatal("expiry selected an option")
	default:
	}
}

// On 2026-11-14 a Bot whose native transcript had moved (its configuration
// changed to the person's own) failed every send with pa_unsupported. As in
// Codync, a session that cannot be loaded is replaced by a new one that gets
// the filtered history and memory.
func TestASessionThatCannotBeLoadedIsReplacedByAFilteredOne(t *testing.T) {
	f := newRuntimeFixture(t)
	rec, err := f.submit(t, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	f.provider.session().reply <- PromptResult{FinalText: "done"}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
	f.provider.mu.Lock()
	f.provider.refuseResume = true
	f.provider.mu.Unlock()
	rec, err = f.submit(t, "two", "two")
	if err != nil {
		t.Fatal(err)
	}
	second := receivePrompt(t, f.provider)
	f.provider.mu.Lock()
	opens := append([]OpenRequest(nil), f.provider.opens...)
	f.provider.mu.Unlock()
	if len(opens) != 3 || !opens[1].Resume || opens[2].Resume || opens[2].Binding.NativeSessionID != "" {
		t.Fatalf("opens=%+v", opens)
	}
	if second.Handoff == nil {
		t.Fatal("the replacement session did not receive the filtered history")
	}
	f.provider.session().reply <- PromptResult{FinalText: "again"}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)
}

type runtimeAttachments map[string][]byte

func (r runtimeAttachments) Read(_ pa.BotKey, a pa.Attachment) ([]byte, error) {
	data, ok := r[a.ID]
	if !ok {
		return nil, runtimeFailure(pa.NotFound, "attachment")
	}
	return data, nil
}

func TestPicturesSentWithAMessageReachThePrompt(t *testing.T) {
	f := newRuntimeFixture(t)
	picture := []byte("picture bytes")
	id := strings.Repeat("a", 64)
	f.r.o.Attachments = runtimeAttachments{id: picture}
	_, err := f.r.Submit(context.Background(), Submission{Command: pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "pictures", ContentHash: strings.Repeat("c", 64)},
		Message: pa.SendMessage{Fence: pa.Fence{Key: f.key, Project: f.scope, ConversationID: "chat"}, Text: "", Attachments: []pa.Attachment{{ID: id, MediaType: "image/png", Bytes: int64(len(picture))}}},
		Feature: pa.FeatureState{Enabled: true}, Source: f.source})
	if err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	if len(q.Images) != 1 || q.Images[0].MediaType != "image/png" || string(q.Images[0].Data) != string(picture) {
		t.Fatalf("prompt pictures: %+v", q.Images)
	}
}

// As in Codync, a turn a restart cut off within the last hour is resumed with
// the resume prompt, shown as a notice; an older one stays unknown.
func TestARestartResumesARecentInterruptedTurn(t *testing.T) {
	for _, age := range []time.Duration{0, 2 * time.Hour} {
		f := newRuntimeFixture(t)
		rec, err := f.submit(t, "one", "one")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		closeWithLegacyRestart(t, f, rec.ResourceID, RestartConfirmedField)
		options := f.r.o
		options.Clock = func() time.Time { return time.Now().Add(age) }
		restarted, err := NewRuntime(options)
		if err != nil {
			t.Fatal(err)
		}
		if err = restarted.Recover(context.Background(), f.key); err != nil {
			t.Fatal(err)
		}
		if age > 0 {
			awaitTurn(t, f, rec.ResourceID, pa.TurnUnknown)
			time.Sleep(200 * time.Millisecond)
			if f.provider.count() != 1 {
				t.Fatal("a stale interrupted turn was resumed")
			}
			continue
		}
		resumed := receivePrompt(t, f.provider)
		if resumed.Text != resumePrompt {
			t.Fatalf("resume prompt=%q", resumed.Text)
		}
		f.store.mu.Lock()
		old := f.store.turns[rec.ResourceID].State
		notice := false
		for _, m := range f.store.messages {
			notice = notice || m.Kind == pa.NoticeMessage && m.Text == resumePrompt
		}
		f.store.mu.Unlock()
		if old != pa.TurnUnknown || !notice {
			t.Fatalf("interrupted turn=%s notice=%v", old, notice)
		}
	}
}

func TestRestartContinuesBeforeQueuedHumanMessages(t *testing.T) {
	f := newRuntimeFixture(t)
	original, err := f.submit(t, "first request", "first")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	next, err := f.submit(t, "next request", "next")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.r.CloseForRestart(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, original.ResourceID, pa.TurnRunning)
	awaitTurn(t, f, next.ResourceID, pa.TurnQueued)
	r, err := NewRuntime(f.r.o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	if err = r.Recover(t.Context(), f.key); err != nil {
		t.Fatal(err)
	}
	resumed := receivePrompt(t, f.provider)
	if resumed.Turn.ID != original.ResourceID || !strings.HasPrefix(resumed.Text, restartOriginalPrompt) {
		t.Fatalf("first prompt after restart = %q", resumed.Text)
	}
	awaitTurn(t, f, original.ResourceID, pa.TurnRunning)
	if err = r.Recover(t.Context(), f.key); err != nil {
		t.Fatal(err)
	}
	f.provider.session().reply <- PromptResult{FinalText: "first request resolved"}
	continued := receivePrompt(t, f.provider)
	if continued.Turn.ID != next.ResourceID || continued.Text != "next request" {
		t.Fatalf("queued message = %+v", continued)
	}
	f.provider.session().reply <- PromptResult{FinalText: "next request resolved"}
	awaitTurn(t, f, next.ResourceID, pa.TurnSucceeded)
	if f.provider.count() != 3 {
		t.Fatalf("sent %d prompts", f.provider.count())
	}
}

func TestRestartDoesNotReplayAnInterruptedContinuation(t *testing.T) {
	f := newRuntimeFixture(t)
	original, err := f.submit(t, "first request", "first")
	if err != nil {
		t.Fatal(err)
	}
	receivePrompt(t, f.provider)
	queued, err := f.submit(t, "next request", "next")
	if err != nil {
		t.Fatal(err)
	}
	r := f.r
	for boot := range 2 {
		if err = r.CloseForRestart(t.Context()); err != nil {
			t.Fatal(err)
		}
		r, err = NewRuntime(f.r.o)
		if err != nil {
			t.Fatal(err)
		}
		runtime := r
		t.Cleanup(func() { _ = runtime.Close(context.Background()) })
		if err = r.Recover(t.Context(), f.key); err != nil {
			t.Fatal(err)
		}
		if boot == 0 {
			q := receivePrompt(t, f.provider)
			if q.Turn.ID != original.ResourceID || q.Turn.RestartAttempts != 1 {
				t.Fatalf("wrong recovery turn: %+v", q.Turn)
			}
		}
	}
	eventually(t, func() bool { return r.Usage().ActiveActors == 0 })
	awaitTurn(t, f, original.ResourceID, pa.TurnUnknown)
	awaitTurn(t, f, queued.ResourceID, pa.TurnQueued)
	if f.provider.count() != 2 {
		t.Fatalf("the second restart sent another prompt: %d", f.provider.count())
	}
}

// The daemon's shutdown records the turn it cut off with RestartField; the
// next start resumes that one and leaves other unknown turns to the person.
func TestAStartResumesOnlyATurnTheShutdownCutOff(t *testing.T) {
	for _, field := range []string{RestartConfirmedField, RestartField, "execution"} {
		f := newRuntimeFixture(t)
		rec, err := f.submit(t, "one", "one")
		if err != nil {
			t.Fatal(err)
		}
		receivePrompt(t, f.provider)
		closeWithLegacyRestart(t, f, rec.ResourceID, field)
		options := f.r.o
		restarted, err := NewRuntime(options)
		if err != nil {
			t.Fatal(err)
		}
		if err = restarted.ResumeInterrupted(context.Background(), f.key); err != nil {
			t.Fatal(err)
		}
		if field != RestartConfirmedField {
			time.Sleep(200 * time.Millisecond)
			if f.provider.count() != 1 {
				t.Fatal("an unknown turn that no shutdown cut off was resumed")
			}
			awaitTurn(t, f, rec.ResourceID, pa.TurnUnknown)
			continue
		}
		if resumed := receivePrompt(t, f.provider); resumed.Text != resumePrompt {
			t.Fatalf("resume prompt=%q", resumed.Text)
		}
	}
}

// As Codync's "Approve automatically", an Approve Bot allows each request with
// the agent's allow-once option, a write as well as a read, never a standing
// allow.
func TestRuntimeApproveAnswersEachRequestOnce(t *testing.T) {
	f := newRuntimeFixture(t)
	f.store.mu.Lock()
	f.store.bot.PermissionPolicy = pa.Approve
	f.store.mu.Unlock()
	if _, err := f.submit(t, "write", "one"); err != nil {
		t.Fatal(err)
	}
	q := receivePrompt(t, f.provider)
	s := f.provider.session()
	offer := pa.PermissionOffer{ID: "write", Fence: q.Turn.Fence, TurnID: q.Turn.ID, NativeRequestID: "write", ExpiresAt: time.Now().Add(time.Minute), Options: []pa.PermissionOption{{ID: "always", Kind: pa.AllowAlways, Allow: true}, {ID: "write-once", Kind: pa.AllowOnce, Allow: true}, {ID: "reject", Kind: pa.RejectOnce}}}
	if err := s.sink(context.Background(), ProtocolEvent{ID: "write", Fence: q.Turn.Fence, TurnID: q.Turn.ID, Permission: &offer}); err != nil {
		t.Fatal(err)
	}
	select {
	case option := <-s.answered:
		if option != "write-once" {
			t.Fatal(option)
		}
	default:
		t.Fatal("approve policy did not answer")
	}
}

// On 2026-11-15 a phone's message failed with pa_stale_version before it
// ran: the phone recorded its read position while the turn was preparing,
// which moved the Bot's version under the start. A write that changes nothing
// the turn depends on no longer fails the start.
func TestRuntimeStartSurvivesAnUnrelatedBotWrite(t *testing.T) {
	f := newRuntimeFixture(t)
	var calls atomic.Int64
	f.provider.onCapabilities = func() {
		// The first read is admission; the second is the start's preparation.
		if calls.Add(1) != 2 {
			return
		}
		f.store.mu.Lock()
		f.store.bot.Version++
		f.store.mu.Unlock()
	}
	a, err := f.submit(t, "read while preparing", "read-while-preparing")
	if err != nil {
		t.Fatal(err)
	}
	if q := receivePrompt(t, f.provider); q.Turn.ID != a.ResourceID {
		t.Fatal("a different turn started")
	}
	awaitTurn(t, f, a.ResourceID, pa.TurnRunning)
}

// A write that changes what the turn depends on still refuses the start.
func TestRuntimeStartRefusesChangedInstructions(t *testing.T) {
	f := newRuntimeFixture(t)
	var calls atomic.Int64
	f.provider.onCapabilities = func() {
		// The first read is admission; the second is the start's preparation.
		if calls.Add(1) != 2 {
			return
		}
		f.store.mu.Lock()
		f.store.bot.Instructions = pa.InstructionSnapshot{Revision: 2, Text: "changed"}
		f.store.bot.Version++
		f.store.mu.Unlock()
	}
	a, err := f.submit(t, "instructions changed while preparing", "instructions-changed")
	if err != nil {
		t.Fatal(err)
	}
	awaitTurn(t, f, a.ResourceID, pa.TurnFailed)
	if got, _ := f.store.Turn(context.Background(), f.key, a.ResourceID); got.Failure == nil || got.Failure.Code != pa.StaleVersion {
		t.Fatalf("changed instructions started a turn: %+v", got.Failure)
	}
}

// The same read-position write during admission's capability read no longer
// refuses the message itself.
func TestRuntimeAdmissionSurvivesAnUnrelatedBotWrite(t *testing.T) {
	f := newRuntimeFixture(t)
	var calls atomic.Int64
	f.provider.onCapabilities = func() {
		if calls.Add(1) != 1 {
			return
		}
		f.store.mu.Lock()
		f.store.bot.Version++
		f.store.mu.Unlock()
	}
	a, err := f.submit(t, "read while admitting", "read-while-admitting")
	if err != nil {
		t.Fatal(err)
	}
	if q := receivePrompt(t, f.provider); q.Turn.ID != a.ResourceID {
		t.Fatal("a different turn started")
	}
}

// A concurrent unrelated Bot write (such as an isolated routine worker
// mirroring a publication into the parent chat) can bump Bot.Version between
// currentForStart and Commit; starting the turn must re-read and retry instead
// of failing the queued user turn with pa_stale_version.
func TestRuntimeStartRetriesConcurrentUnrelatedCommitVersionBump(t *testing.T) {
	f := newRuntimeFixture(t)
	var bumped atomic.Bool
	f.store.beforeCommit = func(m Mutation) {
		if strings.HasPrefix(m.Command.IdempotencyKey, "runtime-start-") && bumped.CompareAndSwap(false, true) {
			f.store.bot.Version++
			f.store.c.LastMessageSeq++
			f.store.c.Version++
		}
	}
	a, err := f.submit(t, "message while routine mirrors", "start-concurrent-bump")
	if err != nil {
		t.Fatal(err)
	}
	if q := receivePrompt(t, f.provider); q.Turn.ID != a.ResourceID {
		t.Fatal("a different turn started")
	}
	awaitTurn(t, f, a.ResourceID, pa.TurnRunning)
	if !bumped.Load() {
		t.Fatal("concurrent version bump hook did not fire")
	}
	c, err := f.store.Conversation(context.Background(), f.key, f.store.bot.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	if c.LastMessageSeq < 2 {
		t.Fatalf("retry lost concurrent LastMessageSeq bump: got %d", c.LastMessageSeq)
	}
}
