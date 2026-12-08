package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
)

// The task row says how the briefing's typing went and why a task that never
// started failed, as stable codes; a task with no briefing carries neither.
func TestTheTaskRowSummarizesTheBriefing(t *testing.T) {
	srv := intOrchServer(t)
	s := orchestratorhttp.New(orchestratorhttp.Runtime{Broker: OrchestratorBroker(srv)})
	entered := time.Unix(1000, 0)
	last := time.Unix(1300, 0)
	row := s.TaskRow(context.Background(), orchestrator.Record{
		ID:        "t",
		Assistant: "claude",
		State:     orchestrator.StateSpawnFailed,
		RecordBriefingState: brokerstate.RecordBriefingState{
			SpawnError: "terminal: held after enter",
			Briefing:   &orchestrator.Briefing{ShownAt: entered, EnteredAt: entered, HeldSince: entered, Enters: 2, LastEnterAt: last, CoveredAt: last, ResumedAt: last},
		},
	})
	body, _ := json.Marshal(row)
	var got struct {
		Briefing           map[string]any `json:"briefing"`
		SpawnFailureReason string         `json:"spawn_failure_reason"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"attempts": float64(3), "last_attempt_at": float64(1300), "blocked": "dialog", "deferred_by_restart": true}
	if len(got.Briefing) != len(want) {
		t.Fatalf("briefing = %v, want %v", got.Briefing, want)
	}
	for k, v := range want {
		if got.Briefing[k] != v {
			t.Fatalf("briefing = %v, want %v", got.Briefing, want)
		}
	}
	if got.SpawnFailureReason != "dialog_unanswered" {
		t.Fatalf("spawn_failure_reason = %q", got.SpawnFailureReason)
	}

	row = s.TaskRow(context.Background(), orchestrator.Record{ID: "t", Assistant: "claude", State: orchestrator.StateBriefed})
	body, _ = json.Marshal(row)
	var plain map[string]json.RawMessage
	_ = json.Unmarshal(body, &plain)
	if _, ok := plain["briefing"]; ok {
		t.Fatalf("a task with no briefing carries one: %s", body)
	}
	if _, ok := plain["spawn_failure_reason"]; ok {
		t.Fatalf("a running task carries a failure reason: %s", body)
	}
}
