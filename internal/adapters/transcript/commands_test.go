package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// commandFixture is the observed Bot case: a native Claude Code session that
// started background commands and ended its turn. One is still building, one
// exited with a failure code, and one was left behind when the native process
// was replaced, which Claude Code reports only as a task notification.
func commandFixture(t *testing.T) (s *Shells, transcript, tasks string, now time.Time) {
	t.Helper()
	root := t.TempDir()
	transcript = filepath.Join(root, "projects", "-p", "sess.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	at := func(ts string) m { return m{"timestamp": ts} }
	var b strings.Builder
	for _, row := range []any{
		claudeRow("assistant", []m{{"type": "tool_use", "id": "c1", "name": "Bash",
			"input": m{"command": "clawdline dev install --rev 107b44177", "run_in_background": true}}}),
		claudeRow("user", []m{{"type": "tool_result", "tool_use_id": "c1",
			"content": "Command running in background with ID: b0build. Output is being written to: /tmp/x"}}, at("2026-12-01T08:55:00Z")),
		claudeRow("assistant", []m{{"type": "tool_use", "id": "c2", "name": "Bash",
			"input": m{"command": "go test ./...", "description": "Run tests", "run_in_background": true}}}),
		claudeRow("user", []m{{"type": "tool_result", "tool_use_id": "c2",
			"content": "Command running in background with ID: b0fail"}}, at("2026-12-01T08:56:00Z")),
		claudeRow("assistant", []m{{"type": "tool_use", "id": "c3", "name": "Bash",
			"input": m{"command": "sleep 900", "run_in_background": true}}}),
		claudeRow("user", []m{{"type": "tool_result", "tool_use_id": "c3",
			"content": "Command running in background with ID: b0gone"}}, at("2026-12-01T08:57:00Z")),
		m{"type": "queue-operation", "operation": "enqueue", "timestamp": "2026-12-01T08:58:46Z",
			"content": "<task-notification>\n<task-id>b0gone</task-id>\n<tool-use-id>c3</tool-use-id>\n<status>stopped</status>\n<summary>Background shell command didn't finish before the previous session ended</summary>\n</task-notification>"},
		// Words that only mention a notification, inside the Bot's own reply,
		// end nothing.
		claudeRow("assistant", []m{{"type": "text", "text": "<task-notification><task-id>b0build</task-id><status>completed</status></task-notification>"}}),
	} {
		line, _ := jsonLine(row)
		b.WriteString(line)
	}
	if err := os.WriteFile(transcript, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s = NewShells()
	s.Root = filepath.Join(root, "tmp")
	s.Now = func() time.Time { return now }
	tasks = s.Folder(transcript)
	if err := os.MkdirAll(tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"b0build.output": "waiting for a heavy slot\n",
		"b0fail.output":  "FAIL ./internal/x\n[exited with code 3]\n",
		"b0gone.output":  "",
	} {
		file := filepath.Join(tasks, name)
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	return s, transcript, tasks, now
}

func TestBackgroundCommandsCarryTheirStartAndExitStatus(t *testing.T) {
	s, transcript, _, _ := commandFixture(t)
	got := s.Commands(transcript, 30*time.Minute)
	if len(got) != 3 {
		t.Fatalf("commands = %+v, want three", got)
	}
	byID := map[string]Command{}
	for _, c := range got {
		byID[c.ID] = c
	}
	build := byID["b0build"]
	if build.Ended || build.Command != "clawdline dev install --rev 107b44177" || build.Doing != "waiting for a heavy slot" ||
		!build.Started.Equal(time.Date(2026, 12, 1, 8, 55, 0, 0, time.UTC)) {
		t.Errorf("the running build = %+v", build)
	}
	fail := byID["b0fail"]
	if !fail.Ended || fail.ExitCode == nil || *fail.ExitCode != 3 || fail.Stopped || fail.What != "Run tests" {
		t.Errorf("the failed test run = %+v", fail)
	}
	gone := byID["b0gone"]
	if !gone.Ended || !gone.Stopped || gone.ExitCode != nil {
		t.Errorf("the command left behind by a replaced process = %+v", gone)
	}
	if got[0].ID != "b0gone" || got[2].ID != "b0build" {
		t.Errorf("order = %s, %s, %s; want newest start first", got[0].ID, got[1].ID, got[2].ID)
	}
}

// A command Claude Code reported stopped is not a shell still running, on a
// Session row either.
func TestAStoppedNotificationEndsTheCommand(t *testing.T) {
	s, transcript, _, _ := commandFixture(t)
	running := s.Running(transcript)
	if len(running) != 1 || running[0].ID != "b0build" {
		t.Fatalf("running = %+v, want only the build", running)
	}
	out, ok := s.Output(transcript, "b0gone", ShellOutputDefault)
	if !ok || !out.Ended {
		t.Fatalf("output of the stopped command = %+v %v, want ended", out, ok)
	}
}

// An ended command stays visible with its exit status only for the window;
// a running one stays for as long as it is believable.
func TestEndedCommandsLeaveAfterTheWindow(t *testing.T) {
	s, transcript, tasks, now := commandFixture(t)
	old := now.Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(tasks, "b0fail.output"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(tasks, "b0build.output"), old, old); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, c := range s.Commands(transcript, 30*time.Minute) {
		ids = append(ids, c.ID)
	}
	// b0gone ended by its notification at 08:58:46, inside the window.
	if strings.Join(ids, ",") != "b0gone,b0build" {
		t.Fatalf("ids = %v", ids)
	}
}
