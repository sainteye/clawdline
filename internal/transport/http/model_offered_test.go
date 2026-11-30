package http

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Antigravity's own list names "gemini-4-neon" and the thinking level apart;
// the saved legacy "gemini-4-neon-high" is the same choice and is admitted. A
// model the list does not offer is refused with the values it does, but only
// once the agent has answered, and only when a save introduces it.
func TestAntigravityModelsAreCheckedAgainstItsOwnListBeforeTheyAreSaved(t *testing.T) {
	s := &Server{cfg: config.Config{Dir: filepath.Join(t.TempDir(), "next")}}
	s.modelCatalogNative = func(string) []mc.Model { return nil }
	s.modelCatalogProbe = func(_ context.Context, agent string) (pa.ConfigurationCatalog, error) {
		if agent != "antigravity" {
			return pa.ConfigurationCatalog{}, &pa.Failure{Code: pa.Disabled, Field: "model_catalog_bots"}
		}
		return pa.ConfigurationCatalog{Agent: pa.Gemini, Options: []pa.ConfigOption{{ID: "model", Category: "model", Current: "synthetic-neon", Choices: []pa.ConfigChoice{
			{Value: "synthetic-neon", Name: "Synthetic Neon"}, {Value: "synthetic-argon", Name: "Synthetic Argon"},
		}}}}, nil
	}
	if offered, _ := s.modelOffered("antigravity", "synthetic-gone"); !offered {
		t.Fatal("refused before the agent answered: only its own list proves a model is gone")
	}
	s.modelCatalog().Wait()
	for model, want := range map[string]bool{"synthetic-neon": true, "synthetic-neon-high": true, "synthetic-gone": false} {
		offered, available := s.modelOffered("antigravity", model)
		if offered != want || (!want && (len(available) != 2 || available[0] != "synthetic-neon")) {
			t.Errorf("%s: offered=%v available=%v", model, offered, available)
		}
	}
	if offered, _ := s.modelOffered("codex", "an-alias"); !offered {
		t.Fatal("only Antigravity's list is authoritative")
	}

	gone := pa.DispatchRuleAgent{Agent: pa.Gemini, Model: "synthetic-gone"}
	neon := pa.DispatchRuleAgent{Agent: pa.Gemini, Model: "synthetic-neon-high"}
	rules := func(a pa.DispatchRuleAgent) pa.SharedSettings {
		return pa.SharedSettings{Rules: []pa.DispatchRule{{ID: "r1", Kind: "small bugs", Agents: []pa.DispatchRuleAgent{a}}}}
	}
	var f *pa.Failure
	if err := s.newDispatchModelsOffered(pa.SharedSettings{}, rules(gone)); !errors.As(err, &f) || f.Field != "dispatch_rule_model" || f.Allowed != "synthetic-neon, synthetic-argon" {
		t.Fatalf("new unoffered rule model: %v", err)
	}
	if err := s.newDispatchModelsOffered(pa.SharedSettings{}, pa.SharedSettings{Default: &gone}); !errors.As(err, &f) || f.Field != "default_model" {
		t.Fatalf("new unoffered default: %v", err)
	}
	if err := s.newDispatchModelsOffered(pa.SharedSettings{}, rules(neon)); err != nil {
		t.Fatalf("offered composite refused: %v", err)
	}
	if err := s.newDispatchModelsOffered(rules(gone), rules(gone)); err != nil {
		t.Fatalf("an already-saved model blocked an unrelated edit: %v", err)
	}
}
