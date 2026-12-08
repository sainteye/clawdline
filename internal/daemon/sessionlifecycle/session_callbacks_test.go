package sessionlifecycle

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

func TestCallbackRowsDistinguishQueueExecutionAndCompletion(t *testing.T) {
	r := brokerstate.Record{ID: "task", Title: "Build the dev", CreatedAt: time.Unix(10, 0), State: model.StateBriefed, Callback: &model.Callback{Argv: []string{"go", "test", "./..."}, Dir: "/repo", StartedAt: time.Unix(12, 0)}}
	if got := callbackShell(r, nil); got.State != "running" || got.Kind != "callback" || got.Command != "go test ./..." || got.StartedAt != 12 {
		t.Fatalf("%+v", got)
	}
	if got := callbackShell(r, map[string]heavySlotPlace{"task": daemonports.NewSessionLifecycleHeavyPlace("", "queued")}); got.State != "queued" {
		t.Fatalf("%+v", got)
	}
	r.State = model.StateFailure
	if got := callbackShell(r, nil); got.State != "failure" {
		t.Fatalf("%+v", got)
	}
}
