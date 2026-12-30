package projectassistant

import (
	"testing"
	"time"
)

func TestEngineLimitActiveAndNewPeriodAfterReset(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)

	if (*EngineLimit)(nil).Active(now) {
		t.Fatal("nil limit must not be active")
	}
	if !(&EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode}).Active(now) {
		t.Fatal("limit without ResetAt must be active")
	}
	if !(&EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, ResetAt: &future}).Active(now) {
		t.Fatal("limit with future ResetAt must be active")
	}
	if (&EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, ResetAt: &now}).Active(now) {
		t.Fatal("limit at ResetAt must not be active")
	}
	if (&EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, ResetAt: &past}).Active(now) {
		t.Fatal("limit with past ResetAt must not be active")
	}

	previous := &EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, ResetAt: &past}
	nextNoReset := EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode}
	if !nextNoReset.NewPeriod(previous, now) {
		t.Fatal("limit arriving after previous ResetAt expired must start a new period even without ResetAt")
	}
	stillActive := &EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, ResetAt: &future}
	if nextNoReset.NewPeriod(stillActive, now) {
		t.Fatal("limit without ResetAt during an active period must not start a new period")
	}
	if !EngineLimitEqual(previous, &EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, ResetAt: &past}) {
		t.Fatal("identical limits must compare equal")
	}
	if EngineLimitEqual(previous, stillActive) {
		t.Fatal("different reset times must not compare equal")
	}
}
