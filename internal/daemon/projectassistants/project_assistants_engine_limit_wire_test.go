package projectassistants

import (
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestPAWireEngineLimitDropsExpiredReset(t *testing.T) {
	past := time.Now().UTC().Add(-time.Minute)
	future := time.Now().UTC().Truncate(time.Second).Add(time.Hour)

	if got := paWireEngineLimit(nil); got != nil {
		t.Fatalf("nil limit produced %+v", got)
	}
	if got := paWireEngineLimit(&pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.ClaudeCode, ResetAt: &past}); got != nil {
		t.Fatalf("expired limit stayed on wire: %+v", got)
	}
	active := paWireEngineLimit(&pa.EngineLimit{Code: pa.EngineRateLimited, Agent: pa.Codex, ResetAt: &future})
	if active == nil || active.Code != "engine_rate_limited" || active.Agent != "codex" || active.ResetAt != future.Format(time.RFC3339) {
		t.Fatalf("active limit mismatch: %+v", active)
	}
	noReset := paWireEngineLimit(&pa.EngineLimit{Code: pa.EngineQuotaExhausted, Agent: pa.ClaudeCode})
	if noReset == nil || noReset.ResetAt != "" {
		t.Fatalf("limit without reset_at mismatch: %+v", noReset)
	}
}
