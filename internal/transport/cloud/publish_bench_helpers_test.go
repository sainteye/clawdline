package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/publish"
)

type fixedRouter struct {
	mu     sync.Mutex
	body   string
	status int
	calls  int
}

func (r *fixedRouter) Do(_ context.Context, _ cloudops.LocalRequest) (cloudops.LocalResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	status := r.status
	if status == 0 {
		status = http.StatusOK
	}
	return cloudops.LocalResponse{Status: status, Body: []byte(r.body), ContentType: "application/json"}, nil
}

type collector struct {
	mu  sync.Mutex
	out []cloudport.SnapshotFrame
}

func (c *collector) publishFrame(_ context.Context, out cloudport.SnapshotFrame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, out)
	return nil
}

func (c *collector) payload(t *testing.T, channel string) map[string]any {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.out) - 1; i >= 0; i-- {
		if c.out[i].Channel != channel {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(c.out[i].Payload, &body); err != nil {
			t.Fatalf("%s carried unreadable JSON: %v", channel, err)
		}
		return body
	}
	t.Fatalf("nothing was published on %s", channel)
	return nil
}

const completeScan = `{"at":17,"scan":{"complete":true},"sessions":[
  {"id":"%19","assistant":"claude","tty":"ttys001",
   "source":{"freshness":"current","observed_at":4,"provenance":"tmux"},
   "closeability":{"state":"open","observed_at":1,"session_generation":2,"source":{"freshness":"fresh","observed_at":3}}}]}`

type workingRow struct {
	id, state, verb string
	activity        int64
	reply           int64
	tokens          int
	agents          int
}

func (r workingRow) row(clock int) map[string]any {
	agents := make([]any, 0, r.agents)
	for i := 0; i < r.agents; i++ {
		agents = append(agents, map[string]any{"id": fmt.Sprintf("a%d", i), "state": "running"})
	}
	line := fmt.Sprintf("%s… (%dm %ds · ↓ %d tokens)", r.verb, clock/60, clock%60, r.tokens)
	if r.state != "working" {
		line = ""
	}
	activity := map[string]any{"at": r.activity, "known": true, "evidence": "transcript"}
	if r.reply > 0 {
		activity["reply_at"] = r.reply
	}
	return map[string]any{
		"id": r.id, "assistant": "claude", "tty": "tty" + r.id[1:], "backend": "tmux",
		"state": r.state, "work_state": "working", "line": line, "working_since": 1000,
		"activity": activity,
		"agents":   agents, "agents_reading": map[string]any{"state": "complete"},
		"source": map[string]any{"freshness": "current", "observed_at": 1000 + clock, "provenance": "tmux"},
	}
}

func scanOf(at int, rows []workingRow) []byte {
	sessions := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		sessions = append(sessions, r.row(at))
	}
	body, _ := json.Marshal(map[string]any{"at": 1000 + at, "scan": map[string]any{"complete": true}, "sessions": sessions})
	return body
}

func drivenPublisher(out *collector, body *[]byte, now *time.Time) *publish.Publisher {
	p := &publish.Publisher{
		Descriptor: publish.Descriptor{MachineID: "mac-01", MachineName: "Test machine", Platform: "darwin", Version: "0.0.1-test"},
		Router:     &fixedRouter{status: 503},
		Publish:    out.publishFrame,
		Sessions:   func(context.Context) ([]byte, bool) { return *body, true },
		Now:        func() time.Time { return *now },
	}
	return p
}
