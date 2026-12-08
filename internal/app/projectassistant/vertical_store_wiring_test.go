package projectassistant

import (
	"context"
	"sync"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type stubDreamRepo struct {
	tag         string
	runs        []pa.DreamRun
	applied     []DreamWrite
	appliedRev  pa.MemoryRevision
	runLookups  int
	runsLookups int
	memoryReads int
	memoryRev   pa.MemoryRevision
	memoryLive  []pa.MemoryEntry
}

func (s *stubDreamRepo) DreamMemory(context.Context, pa.BotKey) (pa.MemoryRevision, []pa.MemoryEntry, []string, error) {
	s.memoryReads++
	return s.memoryRev, s.memoryLive, []string{s.tag}, nil
}
func (s *stubDreamRepo) DreamState(context.Context, pa.BotKey) (pa.DreamState, error) {
	return pa.DreamState{}, nil
}
func (s *stubDreamRepo) SaveDreamState(context.Context, pa.BotKey, pa.DreamState) error { return nil }
func (s *stubDreamRepo) DreamRun(_ context.Context, _ pa.BotKey, id string) (pa.DreamRun, error) {
	s.runLookups++
	for _, r := range s.runs {
		if r.ID == id {
			return r, nil
		}
	}
	return pa.DreamRun{ID: s.tag}, nil
}
func (s *stubDreamRepo) DreamRuns(context.Context, pa.BotKey) ([]pa.DreamRun, error) {
	s.runsLookups++
	if len(s.runs) > 0 {
		return s.runs, nil
	}
	return []pa.DreamRun{{ID: s.tag}}, nil
}
func (s *stubDreamRepo) ApplyDream(_ context.Context, w DreamWrite) (pa.MemoryRevision, error) {
	s.applied = append(s.applied, w)
	if s.appliedRev.Revision != 0 {
		return s.appliedRev, nil
	}
	return pa.MemoryRevision{Revision: w.ExpectedRevision + 1}, nil
}

type stubHandoffRepo struct {
	mu            sync.Mutex
	tag           string
	store         *runtimeStore
	readCalls     int
	commitCalls   int
	turnLookups   int
	claimCalls    int
	lastCommitRef *pa.HandoffRef
}

func (s *stubHandoffRepo) ReadHandoff(context.Context, pa.BotKey, string) (HandoffView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readCalls++
	return HandoffView{Card: &pa.HandoffCard{Text: s.tag}}, nil
}
func (s *stubHandoffRepo) HandoffReplay(context.Context, pa.Command) (bool, error) { return false, nil }
func (s *stubHandoffRepo) WriteHandoff(context.Context, HandoffWrite) (HandoffView, error) {
	return HandoffView{}, nil
}
func (s *stubHandoffRepo) CommitHandoffInput(ctx context.Context, m Mutation, _ pa.Fence, ref *pa.HandoffRef) (pa.Receipt, error) {
	s.mu.Lock()
	s.commitCalls++
	s.lastCommitRef = ref
	st := s.store
	s.mu.Unlock()
	if st != nil {
		return st.Commit(ctx, m)
	}
	return m.Receipt, nil
}
func (s *stubHandoffRepo) HandoffForTurn(context.Context, pa.BotKey, string) (*pa.HandoffCard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnLookups++
	return nil, nil
}
func (s *stubHandoffRepo) ClaimHandoffText(context.Context, pa.HandoffCard) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimCalls++
	return s.tag, nil
}

type serviceRepoWithMemoryReader struct {
	*serviceRepo
}

func (r *serviceRepoWithMemoryReader) ReadMemory(_ context.Context, key pa.BotKey, _ string) (pa.MemoryViewState, pa.MemoryLayer, string, error) {
	return pa.MemoryViewState{Key: key, Project: r.bot.Project, Revision: 2},
		pa.MemoryLayer{Layer: "bot", Available: true, Revision: "2", Entries: []pa.MemoryRow{}},
		"", nil
}

func TestResolveDreamAndHandoffStoresGuardNilAndRequireExplicitInjection(t *testing.T) {
	ctx := context.Background()
	key := pa.BotKey{MachineID: "m", BotID: "b"}
	repo := &serviceRepo{receipts: map[string]pa.Receipt{}}
	dreams := &stubDreamRepo{tag: "explicit"}
	handoffs := &stubHandoffRepo{tag: "explicit"}

	// CombineDreamStore refuses nil Repository or nil DreamRepository so no
	// half-populated compositeDreamStore can panic on Bot()/DreamRun().
	if got := CombineDreamStore(nil, dreams); got != nil {
		t.Fatalf("CombineDreamStore(nil, dreams) = %#v, want nil", got)
	}
	if got := CombineDreamStore(repo, nil); got != nil {
		t.Fatalf("CombineDreamStore(repo, nil) = %#v, want nil", got)
	}
	if got := CombineDreamStore(nil, nil); got != nil {
		t.Fatalf("CombineDreamStore(nil, nil) = %#v, want nil", got)
	}
	combined := CombineDreamStore(repo, dreams)
	if combined == nil {
		t.Fatal("CombineDreamStore(repo, dreams) returned nil")
	}
	if _, err := combined.Bot(ctx, key); err != nil {
		t.Fatalf("combined.Bot failed: %v", err)
	}
	if run, err := combined.DreamRun(ctx, key, "r1"); err != nil || run.ID != "explicit" {
		t.Fatalf("combined.DreamRun = %+v %v", run, err)
	}

	// resolveDreamStore requires BOTH Repository and Dreams.
	if ds, ok := resolveDreamStore(ServiceOptions{Dreams: dreams}); ok || ds != nil {
		t.Fatalf("resolveDreamStore with nil Repository = (%#v, %v), want (nil, false)", ds, ok)
	}
	if ds, ok := resolveDreamStore(ServiceOptions{Repository: repo}); ok || ds != nil {
		t.Fatalf("resolveDreamStore with nil Dreams = (%#v, %v), want (nil, false)", ds, ok)
	}
	if ds, ok := resolveDreamStore(ServiceOptions{}); ok || ds != nil {
		t.Fatalf("resolveDreamStore with empty opts = (%#v, %v), want (nil, false)", ds, ok)
	}
	ds, ok := resolveDreamStore(ServiceOptions{Repository: repo, Dreams: dreams})
	if !ok || ds == nil {
		t.Fatal("expected resolveDreamStore to succeed when both Repository and Dreams are set")
	}
	if _, err := ds.Bot(ctx, key); err != nil {
		t.Fatalf("ds.Bot failed: %v", err)
	}
	if run, err := ds.DreamRun(ctx, key, "r1"); err != nil || run.ID != "explicit" {
		t.Fatalf("ds.DreamRun = %+v %v", run, err)
	}

	// resolveDreamRuns and resolveHandoffs require explicit injection.
	if dr, ok := resolveDreamRuns(ServiceOptions{Repository: repo}); ok || dr != nil {
		t.Fatalf("resolveDreamRuns without Dreams = (%#v, %v), want (nil, false)", dr, ok)
	}
	dr, ok := resolveDreamRuns(ServiceOptions{Dreams: dreams})
	if !ok || dr == nil {
		t.Fatal("expected resolveDreamRuns to succeed with explicit Dreams")
	}
	if runs, err := dr.DreamRuns(ctx, key); err != nil || len(runs) != 1 || runs[0].ID != "explicit" {
		t.Fatalf("dr.DreamRuns = %+v %v", runs, err)
	}
	if h, ok := resolveHandoffs(nil); ok || h != nil {
		t.Fatalf("resolveHandoffs(nil) = (%#v, %v), want (nil, false)", h, ok)
	}
	h, ok := resolveHandoffs(handoffs)
	if !ok || h == nil {
		t.Fatal("expected resolveHandoffs to succeed with explicit Handoffs")
	}
	if text, err := h.ClaimHandoffText(ctx, pa.HandoffCard{}); err != nil || text != "explicit" {
		t.Fatalf("h.ClaimHandoffText = %q %v", text, err)
	}
}

func TestServiceEndToEndUsesInjectedDreamAndHandoffStores(t *testing.T) {
	ctx := t.Context()
	f := newServiceFixture(t)
	dreams := &stubDreamRepo{
		tag:        "dream-injected",
		memoryRev:  pa.MemoryRevision{Revision: 4},
		memoryLive: []pa.MemoryEntry{{ID: "entry-1", Revision: 4, Text: "Prefers dark mode"}},
		runs: []pa.DreamRun{{
			ID:       "run-1",
			At:       time.Unix(1700000100, 0).UTC(),
			Revision: 4,
			Created:  []string{"entry-1"},
			Added:    []string{"Prefers dark mode"},
		}},
	}
	handoffs := &stubHandoffRepo{tag: "handoff-injected"}

	opts := f.s.opts
	opts.Repository = &serviceRepoWithMemoryReader{serviceRepo: f.repo}
	opts.Dreams = dreams
	opts.Handoffs = handoffs
	svc, err := NewService(opts)
	if err != nil {
		t.Fatal(err)
	}
	f.s = svc
	bot := f.create(t)

	// Service.ReadHandoff delegates to injected Handoffs store.
	hv, err := svc.ReadHandoff(ctx, bot.Key, bot.ConversationID)
	if err != nil {
		t.Fatalf("ReadHandoff: %v", err)
	}
	if hv.Card == nil || hv.Card.Text != "handoff-injected" || handoffs.readCalls != 1 {
		t.Fatalf("ReadHandoff did not use injected Handoffs: view=%+v calls=%d", hv, handoffs.readCalls)
	}

	// Service.ReadMemory reads DreamRuns from injected Dreams store.
	mv, err := svc.ReadMemory(ctx, MemoryReadRequest{Key: bot.Key, ConversationID: bot.ConversationID})
	if err != nil {
		t.Fatalf("ReadMemory: %v", err)
	}
	if mv.View.Dreams == nil || len(mv.View.Dreams.Runs) != 1 || mv.View.Dreams.Runs[0].ID != "run-1" || dreams.runsLookups != 1 {
		t.Fatalf("ReadMemory did not use injected Dreams: dreams=%+v lookups=%d", mv.View.Dreams, dreams.runsLookups)
	}

	// Service.UndoDream composes Repository + injected Dreams store.
	rev, err := svc.UndoDream(ctx, pa.Command{Key: bot.Key, Operation: pa.MemorySaveOperation, IdempotencyKey: "undo-run-1"}, "run-1")
	if err != nil {
		t.Fatalf("UndoDream: %v", err)
	}
	if rev.Revision != 5 || dreams.runLookups != 1 || dreams.memoryReads != 1 || len(dreams.applied) != 1 || dreams.applied[0].Undo != "run-1" {
		t.Fatalf("UndoDream did not use injected Dreams: rev=%+v runLookups=%d memoryReads=%d applied=%+v", rev, dreams.runLookups, dreams.memoryReads, dreams.applied)
	}

	// Without explicit Dreams/Handoffs, Service refuses with Unsupported rather than panicking.
	opts.Dreams = nil
	opts.Handoffs = nil
	bare, err := NewService(opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bare.ReadHandoff(ctx, bot.Key, bot.ConversationID); pa.Code(err) != pa.Unsupported {
		t.Fatalf("ReadHandoff without store = %v, want Unsupported", err)
	}
	if _, err := bare.UndoDream(ctx, pa.Command{Key: bot.Key, Operation: pa.MemorySaveOperation, IdempotencyKey: "undo-none"}, "run-1"); pa.Code(err) != pa.Unsupported {
		t.Fatalf("UndoDream without store = %v, want Unsupported", err)
	}
	bareMem, err := bare.ReadMemory(ctx, MemoryReadRequest{Key: bot.Key, ConversationID: bot.ConversationID})
	if err != nil || bareMem.View.Dreams != nil {
		t.Fatalf("ReadMemory without Dreams = (%+v, %v), want nil Dreams", bareMem.View.Dreams, err)
	}
}

func TestEngineEndToEndUsesInjectedHandoffStore(t *testing.T) {
	f := newRuntimeFixture(t)
	handoffs := &stubHandoffRepo{tag: "engine-handoff", store: f.store}
	f.r.o.Handoffs = handoffs

	rec, err := f.submit(t, "Hello with handoff store", "handoff-engine-1")
	if err != nil {
		t.Fatalf("Submit with injected Handoffs: %v", err)
	}
	q := receivePrompt(t, f.provider)
	if q.Turn.ID != rec.ResourceID {
		t.Fatalf("prompt turn=%s want %s", q.Turn.ID, rec.ResourceID)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Done."}
	awaitTurn(t, f, rec.ResourceID, pa.TurnSucceeded)

	handoffs.mu.Lock()
	commits, lookups := handoffs.commitCalls, handoffs.turnLookups
	handoffs.mu.Unlock()
	if commits != 1 || lookups == 0 {
		t.Fatalf("Engine did not use injected Handoffs store: commitCalls=%d turnLookups=%d", commits, lookups)
	}

	// Submitting a handoff ref when Engine has no Handoffs store returns Unsupported.
	f.r.o.Handoffs = nil
	ref := &pa.HandoffRef{ID: "card-1", Revision: 1}
	_, err = f.r.Submit(t.Context(), Submission{
		Command:        pa.Command{Key: f.key, Operation: pa.SendOperation, IdempotencyKey: "handoff-no-store", ContentHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		Message:        pa.SendMessage{Fence: f.fence(), Text: "Adopt card", Handoff: ref},
		Feature:        pa.FeatureState{Enabled: true},
		Source:         f.source,
		AuthorityCheck: func(context.Context) error { return nil },
	})
	if pa.Code(err) != pa.Unsupported {
		t.Fatalf("Submit with Handoff ref and nil Engine Handoffs = %v, want Unsupported", err)
	}
}
