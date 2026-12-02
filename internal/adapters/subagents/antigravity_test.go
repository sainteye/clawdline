package subagents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const (
	testAgyParent = "10000000-0000-4000-8000-000000000001"
	testAgySub1   = "20000000-0000-4000-8000-000000000001"
	testAgySub2   = "20000000-0000-4000-8000-000000000002"
	testAgyOther  = "30000000-0000-4000-8000-000000000009"
)

func agyFixture(t *testing.T, appDir string, backend session.Backend) (string, session.Session, string, string) {
	t.Helper()
	home := t.TempDir()
	row := session.Session{
		Assistant:      session.AssistantAntigravity,
		Backend:        backend,
		CWD:            "/fixture/project",
		ConversationID: testAgyParent,
	}
	parent, ok := transcript.AntigravityPathForApp(home, appDir, testAgyParent)
	if !ok {
		t.Fatal("failed to compose antigravity path")
	}
	if err := os.MkdirAll(filepath.Dir(parent), 0o700); err != nil {
		t.Fatal(err)
	}
	brainDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(parent))))
	return home, row, parent, brainDir
}

func agyRow(step int, src, typ, status string, at time.Time, content string, tools []map[string]any) string {
	m := map[string]any{
		"step_index": step,
		"source":     src,
		"type":       typ,
		"status":     status,
		"created_at": at.UTC().Format(time.RFC3339Nano),
	}
	if content != "" {
		m["content"] = content
	}
	if len(tools) > 0 {
		m["tool_calls"] = tools
	}
	b, _ := json.Marshal(m)
	return string(b) + "\n"
}

func agySpawnResult(subID string) string {
	return fmt.Sprintf("Created the following subagent:\n{\n  \"conversationId\": \"%s\",\n  \"logAbsoluteUri\": \"file:///tmp/transcript.jsonl\"\n}\nThe subagent will send you a message when it has completed its task.", subID)
}

func writeAgySubLog(t *testing.T, brainDir, subID, body string) string {
	t.Helper()
	p := filepath.Join(brainDir, subID, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAntigravityMissingAndEmptyRecords(t *testing.T) {
	r := New(t.TempDir())
	got := r.ForSession(session.Session{
		Assistant:      session.AssistantAntigravity,
		Backend:        session.BackendOwned,
		ConversationID: testAgyParent,
	})
	if got.AgentReading.State != session.AgentsUnknown || got.AgentReading.Reason != session.AgentsNoRecord {
		t.Fatalf("missing record reading=%+v, want unknown/no_record", got.AgentReading)
	}

	home, row, parent, _ := agyFixture(t, "antigravity-acp", session.BackendOwned)
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	if err := os.WriteFile(parent, []byte(agyRow(0, "USER_EXPLICIT", "USER_INPUT", "DONE", base, "<USER_REQUEST>\nhello\n</USER_REQUEST>", nil)), 0o600); err != nil {
		t.Fatal(err)
	}
	r = New(home)
	r.Now = func() time.Time { return base.Add(time.Minute) }
	got = r.ForSession(row)
	if got.AgentReading.State != session.AgentsComplete || len(got.Agents) != 0 {
		t.Fatalf("empty spawns reading=%+v agents=%+v, want complete with none", got.AgentReading, got.Agents)
	}
}

func TestAntigravitySubagentLifecycleAndStableBeat(t *testing.T) {
	home, row, parent, brainDir := agyFixture(t, "antigravity-acp", session.BackendOwned)
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	parentBody := agyRow(0, "USER_EXPLICIT", "USER_INPUT", "DONE", base, "<USER_REQUEST>\naudit\n</USER_REQUEST>", nil) +
		agyRow(1, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(time.Second), "", []map[string]any{
			{"name": "invoke_subagent", "args": map[string]any{"Role": "Layer 1 Auditor", "TypeName": "research", "Model": "inherit", "Prompt": "check layer 1"}},
			{"name": "invoke_subagent", "args": map[string]any{"Role": "Layer 2 Auditor", "TypeName": "self", "Model": "pro", "Prompt": "check layer 2"}},
			{"name": "read_file", "args": map[string]any{"Path": "/workspace/a.go"}},
		}) +
		agyRow(2, "MODEL", "GENERIC", "DONE", base.Add(2*time.Second), agySpawnResult(testAgySub1), nil) +
		agyRow(3, "MODEL", "GENERIC", "DONE", base.Add(3*time.Second), agySpawnResult(testAgySub2), nil) +
		agyRow(4, "MODEL", "GENERIC", "DONE", base.Add(4*time.Second), "file contents", nil)
	if err := os.WriteFile(parent, []byte(parentBody), 0o600); err != nil {
		t.Fatal(err)
	}

	writeAgySubLog(t, brainDir, testAgySub1,
		agyRow(0, "SYSTEM", "SYSTEM_MESSAGE", "DONE", base.Add(3*time.Second), "<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-02T10:00:03Z sender="+testAgyParent+" priority=HIGH content=check layer 1\n</SYSTEM_MESSAGE>", nil)+
			agyRow(1, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(10*time.Second), "", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "git grep foo"}},
			}),
	)
	writeAgySubLog(t, brainDir, testAgySub2,
		agyRow(0, "SYSTEM", "SYSTEM_MESSAGE", "DONE", base.Add(4*time.Second), "<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-02T10:00:04Z sender="+testAgyParent+" priority=HIGH content=check layer 2\n</SYSTEM_MESSAGE>", nil)+
			agyRow(1, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(12*time.Second), "", []map[string]any{
				{"name": "read_file", "args": map[string]any{"Path": "/workspace/b.go"}},
			}),
	)

	now := base.Add(30 * time.Second)
	r := New(home)
	r.Now = func() time.Time { return now }
	got := r.ForSession(row)
	if got.AgentReading.State != session.AgentsComplete || len(got.Agents) != 2 {
		t.Fatalf("got reading=%+v agents=%+v, want 2 running", got.AgentReading, got.Agents)
	}
	// Newest activity first (sub2 at +12s, sub1 at +10s).
	if got.Agents[0].ID != testAgySub2 || got.Agents[0].What != "Layer 2 Auditor" || got.Agents[0].Type != "self" || got.Agents[0].Model != "pro" || got.Agents[0].Doing != "read_file" || got.Agents[0].State != session.AgentRunning {
		t.Fatalf("agent[0]=%+v", got.Agents[0])
	}
	if got.Agents[1].ID != testAgySub1 || got.Agents[1].What != "Layer 1 Auditor" || got.Agents[1].Type != "research" || got.Agents[1].Model != "" || got.Agents[1].Doing != "run_command" || got.Agents[1].State != session.AgentRunning {
		t.Fatalf("agent[1]=%+v", got.Agents[1])
	}

	// Stable beat opens nothing.
	_ = r.ForSession(row)
	if cost := r.LastMeasurement(); cost.Opened != 0 {
		t.Fatalf("stable beat opened %d files, want 0", cost.Opened)
	}

	// Watchdog helper sees active subagent with in-flight tool and keeps it alive at now.
	activeAt, active := LatestActiveAntigravitySubagent(parent, testAgyParent, now, 3*time.Minute)
	if !active || !activeAt.Equal(now) {
		t.Fatalf("LatestActiveAntigravitySubagent=%v %v, want %v", activeAt, active, now)
	}

	// Sub1 completes via parent messages/ file before parent writes a SYSTEM_MESSAGE.
	msgDir := filepath.Join(brainDir, testAgyParent, ".system_generated", "messages")
	if err := os.MkdirAll(msgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	msgBody, _ := json.Marshal(map[string]any{
		"sender":    testAgySub1,
		"timestamp": base.Add(40 * time.Second).Format(time.RFC3339Nano),
		"content":   "Layer 1 audit complete\nAll checks clean.",
	})
	if err := os.WriteFile(filepath.Join(msgDir, "m1.json"), msgBody, 0o600); err != nil {
		t.Fatal(err)
	}
	now = base.Add(45 * time.Second)
	got = r.ForSession(row)
	if len(got.Agents) != 2 || got.Agents[0].ID != testAgySub2 || got.Agents[0].State != session.AgentRunning ||
		got.Agents[1].ID != testAgySub1 || got.Agents[1].State != session.AgentDone || got.Agents[1].Result != "Layer 1 audit complete" {
		t.Fatalf("after sub1 done: %+v", got.Agents)
	}

	// Force cancellation notice stops remaining running sub2.
	cancelBody, _ := json.Marshal(map[string]any{
		"sender":    "system",
		"timestamp": base.Add(50 * time.Second).Format(time.RFC3339Nano),
		"content":   "[Notice] All your subagents and background tasks have been stopped due to user force cancellation.",
	})
	// Advance mtime on msgDir so directory mtime change is guaranteed even on coarse filesystems.
	if err := os.WriteFile(filepath.Join(msgDir, "m2.json"), cancelBody, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(msgDir, future, future)
	now = base.Add(55 * time.Second)
	got = r.ForSession(row)
	if len(got.Agents) != 2 || got.Agents[0].ID != testAgySub2 || got.Agents[0].State != session.AgentFailed ||
		got.Agents[1].ID != testAgySub1 || got.Agents[1].State != session.AgentDone {
		t.Fatalf("after cancel: %+v", got.Agents)
	}

	// Watchdog helper sees no active subagent after both are finished/cancelled.
	if _, active := LatestActiveAntigravitySubagent(parent, testAgyParent, now, 3*time.Minute); active {
		t.Fatal("cancelled/done subagents still reported active")
	}

	// After settleWindow both drop off the live strip.
	now = base.Add(5 * time.Minute)
	got = r.ForSession(row)
	if len(got.Agents) != 0 || got.AgentReading.State != session.AgentsComplete {
		t.Fatalf("settled agents=%+v reading=%+v", got.Agents, got.AgentReading)
	}
}

func TestAntigravitySubagentRevivalAndKill(t *testing.T) {
	home, row, parent, brainDir := agyFixture(t, "antigravity-acp", session.BackendOwned)
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	body := agyRow(1, "MODEL", "PLANNER_RESPONSE", "DONE", base, "", []map[string]any{
		{"name": "invoke_subagent", "args": map[string]any{"Role": "Worker", "TypeName": "self"}},
	}) +
		agyRow(2, "MODEL", "GENERIC", "DONE", base.Add(time.Second), agySpawnResult(testAgySub1), nil) +
		agyRow(3, "SYSTEM", "SYSTEM_MESSAGE", "DONE", base.Add(10*time.Second),
			"<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-02T10:00:10Z sender="+testAgySub1+" priority=HIGH content=Initial report\n</SYSTEM_MESSAGE>", nil) +
		agyRow(4, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(20*time.Second), "", []map[string]any{
			{"name": "send_message", "args": map[string]any{"Recipient": testAgySub1, "Message": "continue"}},
		})
	if err := os.WriteFile(parent, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAgySubLog(t, brainDir, testAgySub1,
		agyRow(0, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(9*time.Second), "Initial report", nil),
	)

	r := New(home)
	r.Now = func() time.Time { return base.Add(25 * time.Second) }
	got := r.ForSession(row)
	if len(got.Agents) != 1 || got.Agents[0].State != session.AgentRunning {
		t.Fatalf("revived agent=%+v, want running", got.Agents)
	}

	// Explicit manage_subagents kill transitions it to failed.
	killRow := agyRow(5, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(30*time.Second), "", []map[string]any{
		{"name": "manage_subagents", "args": map[string]any{"Action": "kill", "ConversationIds": []string{testAgySub1}}},
	})
	f, err := os.OpenFile(parent, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(killRow)
	_ = f.Close()

	r.Now = func() time.Time { return base.Add(35 * time.Second) }
	got = r.ForSession(row)
	if len(got.Agents) != 1 || got.Agents[0].State != session.AgentFailed {
		t.Fatalf("killed agent=%+v, want failed", got.Agents)
	}
}

func TestAntigravityAgentPathRejectsUnownedAndSymlinkEscapes(t *testing.T) {
	home, row, parent, brainDir := agyFixture(t, "antigravity-acp", session.BackendOwned)
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	body := agyRow(1, "MODEL", "PLANNER_RESPONSE", "DONE", base, "", []map[string]any{
		{"name": "invoke_subagent", "args": map[string]any{"Role": "Owned", "TypeName": "research"}},
	}) + agyRow(2, "MODEL", "GENERIC", "DONE", base.Add(time.Second), agySpawnResult(testAgySub1), nil)
	if err := os.WriteFile(parent, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	subPath := writeAgySubLog(t, brainDir, testAgySub1, agyRow(0, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(2*time.Second), "hi", nil))
	writeAgySubLog(t, brainDir, testAgyOther, agyRow(0, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(2*time.Second), "foreign", nil))

	r := New(home)
	if got, ok := r.AgentPath(row, testAgySub1); !ok || got != subPath {
		t.Fatalf("owned subagent path=%q ok=%v, want %q", got, ok, subPath)
	}
	if _, ok := r.AgentPath(row, testAgyOther); ok {
		t.Fatal("unrelated conversation UUID was accepted as subagent")
	}
	if _, ok := r.AgentPath(row, testAgyParent); ok {
		t.Fatal("parent conversation UUID was accepted as its own subagent")
	}
	if _, ok := r.AgentPath(row, "../outside"); ok {
		t.Fatal("traversal path was accepted")
	}

	// Replace owned subagent transcript with symlink to outside file.
	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(subPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, subPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, ok := r.AgentPath(row, testAgySub1); ok {
		t.Fatal("symlink escape was accepted")
	}
}

func TestAntigravityWatchdogHelperTracksInFlightSubagentTools(t *testing.T) {
	_, _, parent, brainDir := agyFixture(t, "antigravity-acp", session.BackendOwned)
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	parentBody := agyRow(1, "MODEL", "PLANNER_RESPONSE", "DONE", base, "", []map[string]any{
		{"name": "invoke_subagent", "args": map[string]any{"Role": "Builder", "TypeName": "self"}},
	}) + agyRow(2, "MODEL", "GENERIC", "DONE", base.Add(time.Second), agySpawnResult(testAgySub1), nil)
	if err := os.WriteFile(parent, []byte(parentBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Subagent started a run_command 5 minutes ago and has not received its GENERIC result yet.
	subLog := writeAgySubLog(t, brainDir, testAgySub1,
		agyRow(0, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(2*time.Second), "", []map[string]any{
			{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./..."}},
		}),
	)
	now := base.Add(5 * time.Minute)
	activeAt, active := LatestActiveAntigravitySubagent(parent, testAgyParent, now, 3*time.Minute)
	if !active || !activeAt.Equal(now) {
		t.Fatalf("in-flight tool inside subagent did not keep watchdog paused: active=%v at=%v", active, activeAt)
	}

	// Once the tool returns and the subagent goes silent for 5 minutes with no pending tools, watchdog resumes.
	finishedTool := agyRow(0, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(2*time.Second), "", []map[string]any{
		{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./..."}},
	}) + agyRow(1, "MODEL", "GENERIC", "DONE", base.Add(10*time.Second), "ok", nil)
	if err := os.WriteFile(subLog, []byte(finishedTool), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, active := LatestActiveAntigravitySubagent(parent, testAgyParent, now, 3*time.Minute); active {
		t.Fatal("silent subagent with no pending tool kept watchdog paused past activeWindow")
	}

	// Even an in-flight tool is bounded by liveWindow (30m) so a wedged subagent cannot hold forever.
	if err := os.WriteFile(subLog, []byte(agyRow(0, "MODEL", "PLANNER_RESPONSE", "DONE", base.Add(2*time.Second), "", []map[string]any{
		{"name": "run_command", "args": map[string]any{"CommandLine": "hung"}},
	})), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, active := LatestActiveAntigravitySubagent(parent, testAgyParent, base.Add(35*time.Minute), 3*time.Minute); active {
		t.Fatal("subagent older than liveWindow still kept watchdog paused")
	}
}
