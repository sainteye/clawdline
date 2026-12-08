package projectassistant

import (
	"context"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type stubDreamRepo struct {
	tag string
}

func (s stubDreamRepo) DreamMemory(context.Context, pa.BotKey) (pa.MemoryRevision, []pa.MemoryEntry, []string, error) {
	return pa.MemoryRevision{}, nil, []string{s.tag}, nil
}
func (s stubDreamRepo) DreamState(context.Context, pa.BotKey) (pa.DreamState, error) {
	return pa.DreamState{}, nil
}
func (s stubDreamRepo) SaveDreamState(context.Context, pa.BotKey, pa.DreamState) error { return nil }
func (s stubDreamRepo) DreamRun(context.Context, pa.BotKey, string) (pa.DreamRun, error) {
	return pa.DreamRun{ID: s.tag}, nil
}
func (s stubDreamRepo) DreamRuns(context.Context, pa.BotKey) ([]pa.DreamRun, error) {
	return []pa.DreamRun{{ID: s.tag}}, nil
}
func (s stubDreamRepo) ApplyDream(context.Context, DreamWrite) (pa.MemoryRevision, error) {
	return pa.MemoryRevision{}, nil
}

type stubRepoWithDreams struct {
	Repository
	stubDreamRepo
}

type stubHandoffRepo struct {
	tag string
}

func (s stubHandoffRepo) ReadHandoff(context.Context, pa.BotKey, string) (HandoffView, error) {
	return HandoffView{Card: &pa.HandoffCard{Text: s.tag}}, nil
}
func (s stubHandoffRepo) HandoffReplay(context.Context, pa.Command) (bool, error) { return false, nil }
func (s stubHandoffRepo) WriteHandoff(context.Context, HandoffWrite) (HandoffView, error) {
	return HandoffView{}, nil
}
func (s stubHandoffRepo) CommitHandoffInput(context.Context, Mutation, pa.Fence, *pa.HandoffRef) (pa.Receipt, error) {
	return pa.Receipt{}, nil
}
func (s stubHandoffRepo) HandoffForTurn(context.Context, pa.BotKey, string) (*pa.HandoffCard, error) {
	return nil, nil
}
func (s stubHandoffRepo) ClaimHandoffText(context.Context, pa.HandoffCard) (string, error) {
	return s.tag, nil
}

type stubRepoWithHandoffs struct {
	Repository
	stubHandoffRepo
}

func TestResolveDreamAndHandoffStoresPreferExplicitInjectionWithFallback(t *testing.T) {
	ctx := context.Background()
	key := pa.BotKey{MachineID: "m", BotID: "b"}

	// Explicit Dreams overrides Repository fallback.
	fallbackRepo := stubRepoWithDreams{stubDreamRepo: stubDreamRepo{tag: "fallback"}}
	explicitDreams := stubDreamRepo{tag: "explicit"}
	ds, ok := resolveDreamStore(ServiceOptions{Repository: fallbackRepo, Dreams: explicitDreams})
	if !ok {
		t.Fatal("expected resolveDreamStore to succeed with explicit Dreams")
	}
	if run, err := ds.DreamRun(ctx, key, "r1"); err != nil || run.ID != "explicit" {
		t.Fatalf("explicit Dreams did not take precedence: %+v %v", run, err)
	}
	dr, ok := resolveDreamRuns(ServiceOptions{Repository: fallbackRepo, Dreams: explicitDreams})
	if !ok {
		t.Fatal("expected resolveDreamRuns to succeed with explicit Dreams")
	}
	if runs, err := dr.DreamRuns(ctx, key); err != nil || len(runs) != 1 || runs[0].ID != "explicit" {
		t.Fatalf("explicit DreamRuns did not take precedence: %+v %v", runs, err)
	}

	// Nil Dreams falls back to Repository.(DreamStore) / DreamRuns.
	dsFallback, ok := resolveDreamStore(ServiceOptions{Repository: fallbackRepo})
	if !ok {
		t.Fatal("expected resolveDreamStore fallback to succeed")
	}
	if run, err := dsFallback.DreamRun(ctx, key, "r1"); err != nil || run.ID != "fallback" {
		t.Fatalf("fallback Dreams returned unexpected run: %+v %v", run, err)
	}
	if _, ok := resolveDreamStore(ServiceOptions{}); ok {
		t.Fatal("expected resolveDreamStore with neither explicit nor implementing repo to return false")
	}

	// Explicit Handoffs overrides Repository fallback.
	fallbackHandoffRepo := stubRepoWithHandoffs{stubHandoffRepo: stubHandoffRepo{tag: "fallback"}}
	explicitHandoffs := stubHandoffRepo{tag: "explicit"}
	h, ok := resolveHandoffs(explicitHandoffs, fallbackHandoffRepo)
	if !ok {
		t.Fatal("expected resolveHandoffs to succeed with explicit Handoffs")
	}
	if text, err := h.ClaimHandoffText(ctx, pa.HandoffCard{}); err != nil || text != "explicit" {
		t.Fatalf("explicit Handoffs did not take precedence: %q %v", text, err)
	}
	hFallback, ok := resolveHandoffs(nil, fallbackHandoffRepo)
	if !ok {
		t.Fatal("expected resolveHandoffs fallback to succeed")
	}
	if text, err := hFallback.ClaimHandoffText(ctx, pa.HandoffCard{}); err != nil || text != "fallback" {
		t.Fatalf("fallback Handoffs returned unexpected text: %q %v", text, err)
	}
	if _, ok := resolveHandoffs(nil, nil); ok {
		t.Fatal("expected resolveHandoffs with nil explicit and nil repo to return false")
	}
}
