package modelcatalog

import "testing"

func TestOffersSplitsEffortSuffixesOnlyAgainstTheAgentsOwnAnswer(t *testing.T) {
	agent := Catalog{Agent: Antigravity, Source: Agent, Models: []Model{{Value: "gemini-4-neon"}, {Value: "gemini-pro-orchestrator-neon"}}}
	for _, tc := range []struct {
		model          string
		offered, known bool
	}{
		{"gemini-4-neon", true, true},
		{"gemini-4-neon-high", true, true},
		{"gemini-4-neon/xhigh", true, true},
		{"gemini-pro-orchestrator-neon", true, true},
		{"gemini-4-neon-turbo", false, true},
		{"gemini-3-neon-high", false, true},
		{"-high", false, true},
	} {
		if offered, known := Offers(agent, tc.model); offered != tc.offered || known != tc.known {
			t.Errorf("Offers(%q)=%v,%v want %v,%v", tc.model, offered, known, tc.offered, tc.known)
		}
	}
	for _, c := range []Catalog{{Agent: Antigravity, Source: Native, Models: agent.Models}, {Agent: Antigravity, Source: Agent}} {
		if offered, known := Offers(c, "anything"); !offered || known {
			t.Errorf("unauthoritative catalog %+v refused or claimed knowledge", c)
		}
	}
	if got := Values(agent); len(got) != 2 || got[0] != "gemini-4-neon" {
		t.Fatal(got)
	}
}
