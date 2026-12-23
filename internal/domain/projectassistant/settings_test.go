package projectassistant

import (
	"reflect"
	"strings"
	"testing"
)

func TestRuntimeSettingsPreserveOmittedFieldsAndRotateAgentConfiguration(t *testing.T) {
	b := Bot{Agent: ClaudeCode, Name: "Synthetic", Appearance: Appearance{Shape: Blob, Color: EntryColor}, PermissionPolicy: Ask, Version: 1, Instructions: InstructionSnapshot{Revision: 1}, Notify: "off", RuntimeSettings: RuntimeSettings{Model: "synthetic", Options: map[string]string{"effort": "high"}}}
	edit := EditBot{ExpectedVersion: 1, Name: b.Name, Appearance: b.Appearance}
	old, err := ApplyEdit(b, edit)
	if err != nil || !SameRuntimeSettings(b.RuntimeSettings, old.RuntimeSettings) || old.Notify != "off" || old.Instructions.Revision != 1 {
		t.Fatalf("old client reset optional settings: %+v %v", old, err)
	}
	edit.Agent = Codex
	next, err := ApplyEdit(b, edit)
	if err != nil || next.Agent != Codex || next.Instructions.Revision != 2 || next.RuntimeSettings.Model != "" || next.Project != b.Project {
		t.Fatalf("Agent transition %+v %v", next, err)
	}
	options := RuntimeSettings{Model: "synthetic", Options: map[string]string{"effort": "low"}}
	edit.Agent = ""
	edit.RuntimeSettings = &options
	next, err = ApplyEdit(b, edit)
	if err != nil || next.Instructions.Revision != 2 || !reflect.DeepEqual(next.RuntimeSettings, options) {
		t.Fatalf("model transition %+v %v", next, err)
	}
	if NotifiableCompletion(b, Turn{State: TurnSucceeded}) {
		t.Fatal("disabled Bot notification remained eligible")
	}
	b.Notify = ""
	if !NotifiableCompletion(b, Turn{State: TurnSucceeded}) {
		t.Fatal("legacy notification default changed")
	}
	for _, bad := range []RuntimeSettings{{Model: strings.Repeat("x", MaxConfigurationValueBytes+1)}, {Options: map[string]string{"": "high"}}} {
		if ValidateRuntimeSettings(bad) == nil {
			t.Fatal("invalid setting admitted")
		}
	}
}

func TestApplyEditClearsEngineLimitOnlyWhenAgentOrLoginProfileChanges(t *testing.T) {
	limit := &EngineLimit{Code: EngineQuotaExhausted, Agent: Grok}
	b := Bot{
		Agent:            Grok,
		Name:             "Synthetic",
		Appearance:       Appearance{Shape: Blob, Color: EntryColor},
		PermissionPolicy: Ask,
		Version:          1,
		Instructions:     InstructionSnapshot{Revision: 1},
		EngineLimit:      limit,
	}

	renamed, err := ApplyEdit(b, EditBot{ExpectedVersion: 1, Name: "Renamed", Appearance: b.Appearance})
	if err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	if renamed.EngineLimit == nil || renamed.EngineLimit.Code != EngineQuotaExhausted || renamed.EngineLimit.Agent != Grok {
		t.Fatalf("rename should keep EngineLimit, got %+v", renamed.EngineLimit)
	}

	switchedAgent, err := ApplyEdit(b, EditBot{ExpectedVersion: 1, Name: b.Name, Appearance: b.Appearance, Agent: Codex})
	if err != nil {
		t.Fatalf("agent switch failed: %v", err)
	}
	if switchedAgent.EngineLimit != nil {
		t.Fatalf("agent switch left stale EngineLimit: %+v", switchedAgent.EngineLimit)
	}

	b.Agent = Codex
	b.EngineLimit = &EngineLimit{Code: EngineRateLimited, Agent: Codex}
	sameProfile := ""
	unchanged, err := ApplyEdit(b, EditBot{ExpectedVersion: 1, Name: b.Name, Appearance: b.Appearance, LoginProfile: &sameProfile})
	if err != nil {
		t.Fatalf("unchanged login profile failed: %v", err)
	}
	if unchanged.EngineLimit == nil {
		t.Fatal("unchanged login profile cleared EngineLimit")
	}

	altProfile := "0123456789abcdef0123456789abcdef"
	switchedProfile, err := ApplyEdit(b, EditBot{ExpectedVersion: 1, Name: b.Name, Appearance: b.Appearance, LoginProfile: &altProfile})
	if err != nil {
		t.Fatalf("login profile switch failed: %v", err)
	}
	if switchedProfile.EngineLimit != nil {
		t.Fatalf("login profile switch left stale EngineLimit: %+v", switchedProfile.EngineLimit)
	}
}
