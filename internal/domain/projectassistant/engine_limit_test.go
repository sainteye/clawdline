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
	workLimit := &EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, LoginProfile: EngineLimitProfile("work")}
	defaultLimit := &EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode, LoginProfile: EngineLimitProfile("")}
	legacyLimit := &EngineLimit{Code: EngineQuotaExhausted, Agent: ClaudeCode}

	if !workLimit.MatchesIdentity(ClaudeCode, "work", ClaudeCode, "work") {
		t.Fatal("recorded work profile must match work")
	}
	if workLimit.MatchesIdentity(ClaudeCode, "", ClaudeCode, "work") {
		t.Fatal("recorded work profile must not match default profile")
	}
	if !defaultLimit.MatchesIdentity(ClaudeCode, "", ClaudeCode, "work") {
		t.Fatal("recorded default fallback profile must match default profile on a work-primary Bot")
	}
	if defaultLimit.MatchesIdentity(ClaudeCode, "work", ClaudeCode, "work") {
		t.Fatal("recorded default fallback profile must not match work primary profile")
	}
	if !legacyLimit.MatchesIdentity(ClaudeCode, "work", ClaudeCode, "work") {
		t.Fatal("legacy limit matching bot agent must fall back to bot login profile")
	}
	if legacyLimit.MatchesIdentity(ClaudeCode, "", ClaudeCode, "work") {
		t.Fatal("legacy limit matching bot agent must not match a different profile")
	}
	if !legacyLimit.MatchesIdentity(ClaudeCode, "", Codex, "work") {
		t.Fatal("legacy fallback limit on another agent must match default profile")
	}
	if !defaultLimit.NewPeriod(workLimit, now) {
		t.Fatal("limit on a different login profile must start a new period")
	}
}
