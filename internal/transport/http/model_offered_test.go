package http

import (
	"errors"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Antigravity's own list names "gemini-4-neon" and the thinking level apart;
// the saved legacy "gemini-4-neon-high" is the same choice and is admitted. A
// model the list does not offer is refused with the values it does, but only
// once the agent has answered, and only when a save introduces it.
func TestDispatchModelAdmissionChecksOnlyNewChoices(t *testing.T) {
	s := &Server{}
	WithConfigOps(ConfigOpsHooks{ModelOffered: func(_, model string) (bool, []string) {
		return model != "synthetic-gone", []string{"synthetic-neon", "synthetic-argon"}
	}})(s)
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
