package projectassistant

import (
	"testing"
	"time"
)

func TestRoutineDefinitionVersionSeparatesRuntimeTicksFromEdits(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	r := Routine{
		ID:             "r1",
		Key:            BotKey{MachineID: "m1", BotID: "b1"},
		Project:        ProjectScope{MachineID: "m1", ProjectID: "p1", CanonicalID: "c1"},
		ConversationID: "conv1",
		Name:           "Daily check",
		Instruction:    "Check status",
		TimeoutSeconds: 60,
		Enabled:        true,
	}
	var err error
	r, err = SetRoutineSchedule(r, Routine{}, []RoutineTrigger{{Type: "interval", Seconds: 60}}, now)
	if err != nil {
		t.Fatalf("SetRoutineSchedule: %v", err)
	}

	// Initial creation advances both Version and DefinitionVersion to 1.
	r.AdvanceDefinitionVersion()
	if r.Version != 1 || r.DefinitionVersion != 1 {
		t.Fatalf("after create = (v=%d, def=%d), want (1, 1)", r.Version, r.DefinitionVersion)
	}
	if err := ValidateRoutine(r); err != nil {
		t.Fatalf("ValidateRoutine after create: %v", err)
	}

	// Two scheduled fires advance Version to 3 while DefinitionVersion stays at 1.
	r.AdvanceRuntimeVersion()
	r.AdvanceRuntimeVersion()
	if r.Version != 3 || r.DefinitionVersion != 1 {
		t.Fatalf("after ticks = (v=%d, def=%d), want (3, 1)", r.Version, r.DefinitionVersion)
	}
	for _, rev := range []int64{1, 2, 3} {
		if !r.DefinitionRevisionMatches(rev) {
			t.Fatalf("DefinitionRevisionMatches(%d) = false, want true when def=1 and v=3", rev)
		}
	}
	for _, rev := range []int64{0, -1, 4} {
		if r.DefinitionRevisionMatches(rev) {
			t.Fatalf("DefinitionRevisionMatches(%d) = true, want false when def=1 and v=3", rev)
		}
	}

	// An edit to the definition advances both Version and DefinitionVersion to 4.
	r.AdvanceDefinitionVersion()
	if r.Version != 4 || r.DefinitionVersion != 4 {
		t.Fatalf("after edit = (v=%d, def=%d), want (4, 4)", r.Version, r.DefinitionVersion)
	}
	if r.DefinitionRevisionMatches(1) || r.DefinitionRevisionMatches(3) {
		t.Fatal("stale revisions before a definition edit must be rejected")
	}
	if !r.DefinitionRevisionMatches(4) {
		t.Fatal("current revision 4 must match")
	}

	// Legacy row written before DefinitionVersion existed (DefinitionVersion == 0).
	legacy := r
	legacy.Version = 5
	legacy.DefinitionVersion = 0
	if legacy.EffectiveDefinitionVersion() != 5 {
		t.Fatalf("legacy EffectiveDefinitionVersion = %d, want 5", legacy.EffectiveDefinitionVersion())
	}
	legacy.AdvanceRuntimeVersion()
	if legacy.Version != 6 || legacy.DefinitionVersion != 5 {
		t.Fatalf("legacy after tick = (v=%d, def=%d), want (6, 5)", legacy.Version, legacy.DefinitionVersion)
	}
	if !legacy.DefinitionRevisionMatches(5) {
		t.Fatal("legacy row revision captured before first tick must still match after tick")
	}

	// Corrupted DefinitionVersion > Version is rejected by ValidateRoutine.
	bad := r
	bad.DefinitionVersion = bad.Version + 1
	if err := ValidateRoutine(bad); err == nil {
		t.Fatal("ValidateRoutine should reject DefinitionVersion > Version")
	}
}
