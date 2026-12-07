package configops

import (
	"context"
	"testing"

	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Antigravity's own list names "gemini-4-neon" and the thinking level apart;
// the saved legacy "gemini-4-neon-high" is the same choice and is admitted. A
// model the list does not offer is refused with the values it does, but only
// once the agent has answered, and only when a save introduces it.
func TestAntigravityModelsAreCheckedAgainstItsOwnList(t *testing.T) {
	s := New(Options{StateDir: t.TempDir()})
	s.modelCatalogNative = func(string) []mc.Model { return nil }
	s.modelCatalogProbe = func(_ context.Context, agent string) (pa.ConfigurationCatalog, error) {
		if agent != "antigravity" {
			return pa.ConfigurationCatalog{}, &pa.Failure{Code: pa.Disabled, Field: "model_catalog_bots"}
		}
		return pa.ConfigurationCatalog{Agent: pa.Gemini, Options: []pa.ConfigOption{{ID: "model", Category: "model", Current: "synthetic-neon", Choices: []pa.ConfigChoice{
			{Value: "synthetic-neon", Name: "Synthetic Neon"}, {Value: "synthetic-argon", Name: "Synthetic Argon"},
		}}}}, nil
	}
	if offered, _ := s.ModelOffered("antigravity", "synthetic-gone"); !offered {
		t.Fatal("refused before the agent answered: only its own list proves a model is gone")
	}
	s.modelCatalog().Wait()
	for model, want := range map[string]bool{"synthetic-neon": true, "synthetic-neon-high": true, "synthetic-gone": false} {
		offered, available := s.ModelOffered("antigravity", model)
		if offered != want || (!want && (len(available) != 2 || available[0] != "synthetic-neon")) {
			t.Errorf("%s: offered=%v available=%v", model, offered, available)
		}
	}
	if offered, _ := s.ModelOffered("codex", "an-alias"); !offered {
		t.Fatal("only Antigravity's list is authoritative")
	}

}
