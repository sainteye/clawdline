package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// The expectations here are the Swift app's, from Sources/Transcript.swift and
// Sources/Codex.swift: the console that draws these rows is a copy of that
// app's, and reads their meaning, not just their shape.

func writeRecord(t *testing.T, rows ...any) string {
	t.Helper()
	var b strings.Builder
	for _, r := range rows {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	path := filepath.Join(t.TempDir(), "record.jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type m = map[string]any

func claudeRow(typ string, content any, extra ...m) m {
	row := m{"type": typ, "timestamp": "2026-09-16T10:00:00.250Z", "message": m{"role": typ, "content": content}}
	for _, e := range extra {
		for k, v := range e {
			row[k] = v
		}
	}
	return row
}

func TestClaudeToolRowsCarryTheirSubject(t *testing.T) {
	path := writeRecord(t,
		claudeRow("user", "Look at the build"),
		claudeRow("assistant", []m{
			{"type": "text", "text": "Checking."},
			{"type": "tool_use", "name": "Bash", "input": m{"command": "go build ./...\ngo vet ./...", "description": "Build"}},
			{"type": "tool_use", "name": "Read", "input": m{"file_path": "/repo/main.go"}},
			{"type": "tool_use", "name": "Write", "input": m{"file_path": "/repo/new.go", "content": "package main\n"}},
		}),
		claudeRow("user", []m{
			{"type": "tool_result", "content": "\x1b[31mFAIL\x1b[0m  ./cmd\nmore"},
			{"type": "tool_result", "content": []m{{"type": "text", "text": "line one"}, {"type": "text", "text": "two"}}},
			{"type": "tool_result", "content": "///"},
		}),
		claudeRow("user", []m{{"type": "tool_result", "content": "File created"}},
			m{"toolUseResult": m{"type": "create", "filePath": "/repo/new.go", "content": "package main\n"}}),
		claudeRow("assistant", []m{{"type": "thinking", "thinking": "", "signature": ""}}),
		m{"type": "assistant", "isSidechain": true, "message": m{"content": "an agent talking"}},
	)
	page, err := ReadClaude(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range page.Entries {
		got = append(got, e.Kind+"|"+e.Tool+"|"+e.Text)
	}
	want := []string{
		"user||Look at the build",
		"assistant||Checking.",
		"tool|Bash|go build ./...",
		"tool|Read|/repo/main.go",
		"tool|Write|/repo/new.go",
		"toolResult||FAIL  ./cmd",
		"toolResult||line one two",
		"toolResult||///",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("entries\n got: %q\nwant: %q", got, want)
	}
	if fc := page.Entries[4].FileChanges; len(fc) != 1 || fc[0].Kind != "write" || *fc[0].Content != "package main\n" {
		t.Fatalf("Write carries the whole file: %+v", fc)
	}
	if page.Entries[0].At != 1789552800 {
		t.Fatalf("at: %d", page.Entries[0].At)
	}
}

func TestDedicatedClaudeAgentKeepsSidechainTurns(t *testing.T) {
	path := writeRecord(t,
		claudeRow("assistant", []m{{"type": "text", "text": "background answer"}}, m{"isSidechain": true}),
	)
	parent, err := ReadClaude(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(parent.Entries) != 0 {
		t.Fatalf("parent read kept %d sidechain entries", len(parent.Entries))
	}
	agent, err := ReadClaudeAgent(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(agent.Entries) != 1 || agent.Entries[0].Text != "background answer" {
		t.Fatalf("agent entries %+v", agent.Entries)
	}
}

func TestClaudeQuestionCarriesItsOptions(t *testing.T) {
	path := writeRecord(t, claudeRow("assistant", []m{{"type": "tool_use", "name": AskTool, "input": m{
		"questions": []m{{"question": " Which one? ", "header": "Pick", "multiSelect": false,
			"options": []m{{"label": "A <b>", "description": "first"}, {"label": ""}, {"label": "B"}}}},
	}}}))
	page, err := ReadClaude(path, 10)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("%v %+v", err, page.Entries)
	}
	want := AskMarker + `[{"h":"Pick","o":[{"d":"first","l":"A <b>"},{"l":"B"}],"q":"Which one?"}]`
	if page.Entries[0].Text != want {
		t.Fatalf("ask payload\n got: %q\nwant: %q", page.Entries[0].Text, want)
	}
}

func TestClaudeSlashCommandAndQueuedInput(t *testing.T) {
	path := writeRecord(t,
		claudeRow("user", "<command-name>/model</command-name><command-args>fable</command-args>"),
		claudeRow("user", "<local-command-stdout>Set model to \x1b[1mFable\x1b[22m</local-command-stdout>"),
		m{"type": "queue-operation", "operation": "enqueue", "timestamp": "2026-09-16T10:00:01.000Z",
			"content": "also this <system-reminder>noise</system-reminder> [Image #1]"},
		m{"type": "system", "content": "<command-name>/clear</command-name>", "timestamp": "2026-09-16T10:00:02.000Z"},
		claudeRow("user", "<system-reminder>only machinery</system-reminder>"),
	)
	page, _ := ReadClaude(path, 10)
	got := []string{}
	for _, e := range page.Entries {
		got = append(got, e.Kind+"|"+e.Text)
	}
	want := "user|/model fable\ntoolResult|Set model to Fable\nuser|also this\nuser|/clear"
	if strings.Join(got, "\n") != want {
		t.Fatalf("got %q", got)
	}
	if page.Entries[2].ImageCount != 1 {
		t.Fatalf("a queued marker counts as an image: %d", page.Entries[2].ImageCount)
	}
}

func TestClaudeSubagentHandBackKeepsItsSpeakerAndReport(t *testing.T) {
	raw := `<agent-message from="agent-fixture">
[Subagent hand-back]
This framing explains how the report is delivered.
Its wording is not part of the report.

    ## Finding

    The report stays visible.
      Its own indentation stays relative.
</agent-message>`
	path := writeRecord(t, claudeRow("user", raw))
	page, err := ReadClaude(path, 10)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("%v %+v", err, page.Entries)
	}
	got := page.Entries[0]
	if got.Kind != KindAgent || got.Source != "agent-fixture" {
		t.Fatalf("speaker: %+v", got)
	}
	want := "## Finding\n\nThe report stays visible.\n  Its own indentation stays relative."
	if got.Text != want {
		t.Fatalf("report\n got: %q\nwant: %q", got.Text, want)
	}
}

func TestClaudeSubagentEnvelopeFallsBackWithoutDeletingWords(t *testing.T) {
	unframed := `<agent-message from="agent-fallback">
[Subagent hand-back]
Harness wording.

Report without the promised indentation.
</agent-message>`
	unknown := `<future-agent-message from="agent-future">leave every byte</future-agent-message>`
	path := writeRecord(t,
		m{"type": "queue-operation", "operation": "enqueue", "content": unframed},
		claudeRow("user", unknown),
	)
	page, err := ReadClaude(path, 10)
	if err != nil || len(page.Entries) != 2 {
		t.Fatalf("%v %+v", err, page.Entries)
	}
	if got := page.Entries[0]; got.Kind != KindAgent || got.Source != "agent-fallback" || got.Text != strings.Trim(unframed[len(`<agent-message from="agent-fallback">`):len(unframed)-len(`</agent-message>`)], "\r\n") {
		t.Fatalf("known envelope fallback: %+v", got)
	}
	if got := page.Entries[1]; got.Kind != KindUser || got.Text != unknown {
		t.Fatalf("unknown envelope changed: %+v", got)
	}
}

func codexItem(item m) m {
	return m{"timestamp": "2026-09-16T00:36:44.416Z", "type": "event_msg",
		"payload": m{"type": "item_completed", "item": item}}
}

func TestCodexItems(t *testing.T) {
	path := writeRecord(t,
		m{"type": "response_item", "payload": m{"type": "reasoning"}},
		codexItem(m{"type": "UserMessage", "content": []m{{"type": "text", "text": "hello"}}}),
		codexItem(m{"type": "CommandExecution", "command": []string{"/bin/zsh", "-lc", "sed -n '1,5p' a.go"},
			"parsed_cmd": []m{{"type": "read", "cmd": "sed -n '1,5p' a.go", "name": "a.go", "path": "a.go"}},
			"status":     "completed", "duration": m{"secs": 0, "nanos": 2833}}),
		codexItem(m{"type": "CommandExecution", "command": []string{"/bin/zsh", "-lc", "make test"},
			"parsed_cmd":        []m{{"type": "unknown", "cmd": "make test"}},
			"aggregated_output": "", "exit_code": 2}),
		codexItem(m{"type": "FileChange", "changes": m{
			"/r/b.go": m{"type": "update", "unified_diff": "@@ -1 +1 @@\n-a\n+b\n"},
			"/r/a.go": m{"type": "add", "content": "x"},
		}}),
		codexItem(m{"type": "McpToolCall", "server": "browser", "tool": "connect",
			"arguments": m{"title": "Connect\nmore"}, "status": "completed",
			"result": m{"isError": true, "content": []m{{"type": "text", "text": "refused"}}}}),
		codexItem(m{"type": "AgentMessage", "content": []m{{"type": "Text", "text": " done "}}}),
		codexItem(m{"type": "Reasoning"}),
	)
	page, err := ReadCodex(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range page.Entries {
		got = append(got, e.Kind+"|"+e.Tool+"|"+e.Text)
	}
	want := []string{
		"user||hello",
		"tool|shell|Read a.go",
		"tool|shell|make test",
		"toolResult||exit 2",
		"tool|edit|a.go, b.go",
		"tool|browser.connect|Connect",
		"assistant||done",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("entries\n got: %q\nwant: %q", got, want)
	}
	explored := page.Entries[1].Activity
	if explored == nil || explored.Kind != "explored" || *explored.Status != "completed" ||
		explored.DurationMs == nil || *explored.DurationMs != 0 || len(explored.Actions) != 1 {
		t.Fatalf("explored activity: %+v", explored)
	}
	if fc := page.Entries[4].FileChanges; len(fc) != 2 || fc[0].Path != "/r/a.go" || fc[1].UnifiedDiff == nil {
		t.Fatalf("file changes sorted by path: %+v", fc)
	}
	called := page.Entries[5].Activity
	if called == nil || called.Kind != "called" || *called.Status != "failed" || *called.Result != "refused" ||
		called.DurationMs != nil {
		t.Fatalf("called activity: %+v", called)
	}
}

// Codex puts provider failures in the turn's task_complete event rather than
// an AgentMessage item. Ignoring that row left a rejected request looking like
// an empty conversation in Clawdline even while the terminal showed the error.
func TestCodexTurnFailureIsAVisibleEntry(t *testing.T) {
	failed := m{"timestamp": "2026-10-05T07:43:58.922Z", "type": "event_msg", "payload": m{
		"type": "task_complete", "last_agent_message": nil,
		"error": m{"message": "Selected model is at capacity. Please try a different model.", "codex_error_info": "server_overloaded"},
	}}
	succeeded := m{"timestamp": "2026-10-05T07:44:58.922Z", "type": "event_msg", "payload": m{
		"type": "task_complete", "last_agent_message": "done", "error": nil,
	}}
	page, err := ReadCodex(writeRecord(t, failed, succeeded), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 {
		t.Fatalf("entries: %+v, want the one failed turn", page.Entries)
	}
	got := page.Entries[0]
	if got.Kind != KindError || got.Text != "Selected model is at capacity. Please try a different model." || got.At == 0 {
		t.Fatalf("failure: %+v", got)
	}
}

func TestCodexRejectedToolAndInterruptedTurnAreVisible(t *testing.T) {
	denied := m{"timestamp": "2026-10-18T03:34:48.410Z", "type": "response_item", "payload": m{
		"type": "custom_tool_call_output", "output": []m{
			{"type": "input_text", "text": "Script failed\nWall time 3.5 seconds\nOutput:\n"},
			{"type": "input_text", "text": `Script error:
exec_command failed: CreateProcess { message: "Rejected(\"This action was rejected.\\nReason: ownership was not proved.\\nDo not retry.\")" }`},
		},
	}}
	aborted := m{"timestamp": "2026-10-18T03:34:56.579Z", "type": "event_msg", "payload": m{
		"type": "turn_aborted", "reason": "interrupted",
	}}
	unrelated := m{"timestamp": "2026-10-18T03:34:51.598Z", "type": "response_item", "payload": m{
		"type": "custom_tool_call_output", "output": []m{{"type": "input_text", "text": "A quoted Rejected(example) is ordinary tool output."}},
	}}
	page, err := ReadCodex(writeRecord(t, denied, unrelated, aborted), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 || page.Entries[0].Kind != KindError ||
		page.Entries[0].Text != "ownership was not proved." ||
		page.Entries[1].Kind != KindError || page.Entries[1].Text != "Conversation interrupted" {
		t.Fatalf("rejected tool and aborted turn: %+v", page.Entries)
	}
}

func TestCodexUserMessageCountsLocalImage(t *testing.T) {
	path := writeRecord(t, codexItem(m{"type": "UserMessage", "content": []m{
		{"type": "local_image", "path": "/tmp/example.png"},
		{"type": "text", "text": "look at this [Image #1]"},
	}}))
	page, err := ReadCodex(path, 10)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("%v %+v", err, page.Entries)
	}
	if got := page.Entries[0]; got.Kind != KindUser || got.Text != "look at this" || got.ImageCount != 1 {
		t.Fatalf("image turn: %+v", got)
	}
}

func TestCodexPlanIsReadAsLiterals(t *testing.T) {
	input := `const p = [{step:"Inspect <unsafe>",status:"completed"},{step:"Implement cards",status:"in_progress"},{step:"Verify",status:"pending"}]; const r = await tools.update_plan({explanation:"Now",plan:p}); text(r)`
	row := func(input string) m {
		return m{"timestamp": "2026-08-30T15:31:02.125Z", "type": "response_item",
			"payload": m{"type": "custom_tool_call", "name": "exec", "input": input}}
	}
	page, _ := ReadCodex(writeRecord(t,
		row(input),
		row(strings.Replace(input, "plan:p", "plan:makePlan()", 1)),
		row(`await tools.update_plan({plan:[{step:"a]",status:"pending"}]})`),
	), 10)
	if len(page.Entries) != 2 {
		t.Fatalf("a computed plan is refused, literal ones kept: %+v", page.Entries)
	}
	plan := page.Entries[0].Plan
	if page.Entries[0].Tool != "plan" || page.Entries[0].Text != "Updated Plan" || len(plan) != 3 ||
		plan[0].Step != "Inspect <unsafe>" || plan[1].Status != "inProgress" {
		t.Fatalf("plan: %+v", page.Entries[0])
	}
	if p := page.Entries[1].Plan; len(p) != 1 || p[0].Step != "a]" {
		t.Fatalf("a bracket inside a string is text: %+v", p)
	}
}

func TestCodexAsyncQuestionCarriesItsOptions(t *testing.T) {
	args := `{"questions":[{"title":" Which route? ","options":["Open <b>","Wait"]}]}`
	path := writeRecord(t,
		m{"type": "response_item", "payload": m{"type": "function_call", "name": "request_user_input_async", "arguments": args}},
		m{"type": "response_item", "payload": m{"type": "function_call_output", "output": `{"accepted":true}`}},
	)
	want := AskMarker + `[{"q":"Which route?","o":[{"l":"Open <b>"},{"l":"Wait"}]}]`
	page, err := ReadCodex(path, 10)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("%v %+v", err, page.Entries)
	}
	if got := page.Entries[0]; got.Kind != KindTool || got.Tool != "request_user_input_async" || got.Text != want {
		t.Fatalf("question: %+v, want %q", got, want)
	}
	if questions, ok := askedQuestions(page.Entries[0].Text); !ok || len(questions) != 1 || len(questions[0].Options) != 2 {
		t.Fatalf("renderable question: %+v, %t", questions, ok)
	}
	after, err := ReadCodexAfter(path, 10, 0)
	if err != nil || len(after.Entries) != 1 || after.Entries[0].Text != want {
		t.Fatalf("incremental page: %v %+v", err, after.Entries)
	}
}

func TestNoticeAndSessionMessage(t *testing.T) {
	notice := `<clawdline-notice>{"audience":"parent","body":"Task done","child_may_still_write":false,"claims_released":true,"kind":"task_finished","outstanding":0,"protocol":"clawdline.notice","result_path":"/tmp/r.json","state":"success","task":{"id":"t1","title":"Do it"},"version":1}</clawdline-notice>`
	message := `<clawdline-message>{"body":"hi","kind":"session_message","protocol":"clawdline.message","source":{"assistant":"codex","id":"%1","label":"Root"},"version":1}</clawdline-message>`
	path := writeRecord(t,
		claudeRow("user", notice),
		claudeRow("user", message),
		claudeRow("user", strings.Replace(notice, `"outstanding":0,`, ``, 1)),
	)
	page, _ := ReadClaude(path, 10)
	if len(page.Entries) != 3 {
		t.Fatalf("%+v", page.Entries)
	}
	n := page.Entries[0]
	if n.Kind != KindNotice || n.Text != "Task done" || n.Notice.Task.Title != "Do it" || n.Notice.Audience != "parent" ||
		!n.Notice.ClaimsReleased {
		t.Fatalf("notice: %+v %+v", n, n.Notice)
	}
	msg := page.Entries[1]
	if msg.Kind != KindMessage || msg.Text != "hi" || msg.Source != "Root" || msg.SourceMode != "clawdline" ||
		msg.SourceAssistant != "codex" || msg.SourceConversation != "" {
		t.Fatalf("message: %+v", msg)
	}
	if page.Entries[2].Kind != KindUser {
		t.Fatalf("a notice missing a required key is somebody's text: %+v", page.Entries[2])
	}
}

func TestSessionMessageAntigravity(t *testing.T) {
	message := `<clawdline-message>{"body":"Ready for main release","kind":"session_message","protocol":"clawdline.message","source":{"assistant":"antigravity","id":"owned:acp:D6F6LWKS4QDTV3WUHMGZIFP67E","label":"fantease"},"version":1}</clawdline-message>`
	path := writeRecord(t, claudeRow("user", message))
	page, err := ReadClaude(path, 10)
	if err != nil {
		t.Fatalf("read claude failed: %v", err)
	}
	if len(page.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %+v", page.Entries)
	}
	msg := page.Entries[0]
	if msg.Kind != KindMessage || msg.Text != "Ready for main release" || msg.Source != "fantease" ||
		msg.SourceMode != "clawdline" || msg.SourceAssistant != "antigravity" {
		t.Fatalf("unexpected message entry: %+v", msg)
	}
}

func TestHandoffReceiptAntigravity(t *testing.T) {
	notice := `<clawdline-notice>{"protocol":"clawdline.notice","version":2,"kind":"handoff_receipt","audience":"source","handoff_id":"h1","assistant":"antigravity","project_dir":"/tmp","state":"picked_up","body":"Antigravity handoff ready"}</clawdline-notice>`
	path := writeRecord(t, claudeRow("user", notice))
	page, err := ReadClaude(path, 10)
	if err != nil {
		t.Fatalf("read claude failed: %v", err)
	}
	if len(page.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %+v", page.Entries)
	}
	n := page.Entries[0]
	if n.Kind != KindNotice || n.Notice == nil || n.Notice.Kind != "handoff_receipt" || n.Notice.Assistant != "antigravity" {
		t.Fatalf("unexpected notice entry: %+v, notice: %+v", n, n.Notice)
	}
}

// The notice a root receives when a child finished with something left
// undone, in the shape the broker writes it. Its `leftovers` was once
// outside the closed key set, and the whole envelope showed as raw text.
func TestAFinishedNoticeWithLeftoversIsANotice(t *testing.T) {
	notice := `<clawdline-notice>{"protocol":"clawdline.notice","version":2,"kind":"task_finished","audience":"root","task":{"id":"a7000000-0000-4000-8000-000000000002","title":"Board shows Epic children and parent (web)"},"state":"success","result_path":"/tmp/result.json","outstanding":1,"leftovers":2,"claims_released":false,"child_may_still_write":false,"body":"task finished","notice_id":"a7000000-0000-4000-8000-00000000000a","ack_path":"/v1/orchestrator/tasks/a7000000-0000-4000-8000-000000000002/completion/ack"}</clawdline-notice>`
	path := writeRecord(t,
		claudeRow("user", notice),
		claudeRow("user", strings.Replace(notice, `"leftovers":2`, `"leftovers":-1`, 1)),
		claudeRow("user", strings.Replace(notice, `"leftovers":2`, `"leftovers":"2"`, 1)),
		claudeRow("user", strings.Replace(notice, `"leftovers":2`, `"surplus":2`, 1)),
	)
	page, _ := ReadClaude(path, 10)
	if len(page.Entries) != 4 {
		t.Fatalf("%+v", page.Entries)
	}
	n := page.Entries[0]
	if n.Kind != KindNotice || n.Notice.Leftovers != 2 || n.Notice.Outstanding != 1 || n.Notice.Audience != "root" {
		t.Fatalf("notice: %+v %+v", n, n.Notice)
	}
	for i, why := range []string{"a negative count", "a count that is text", "a key no notice carries"} {
		if page.Entries[i+1].Kind != KindUser {
			t.Errorf("%s was read as a notice: %+v", why, page.Entries[i+1])
		}
	}
}

// Version 3 is the completion notice without what its sentence and command
// already say, and the reminder typed instead of it once it has reached its
// root. Both are notices; each keeps a closed key set of its own, and a
// version 3 of any other kind is somebody's text.
func TestVersion3CompletionNoticesAndRemindersAreNotices(t *testing.T) {
	const id, notice = "a7000000-0000-4000-8000-000000000003", "a7000000-0000-4000-8000-00000000000b"
	first := `<clawdline-notice>{"protocol":"clawdline.notice","version":3,"kind":"task_finished","task":{"id":"` + id +
		`","title":"Board shows Epic children"},"state":"timeout","notice_id":"` + notice +
		`","outstanding":2,"leftovers":1,"claims_released":true,"body":"task a7000000 finished: timeout — run clawdline task show ` +
		id + `; that closes this notice"}</clawdline-notice>`
	bare := `<clawdline-notice>{"protocol":"clawdline.notice","version":3,"kind":"task_stalled","task":{"id":"` + id +
		`","title":"Board shows Epic children"},"state":"failure","notice_id":"` + notice + `","body":"stalled"}</clawdline-notice>`
	reminder := `<clawdline-notice>{"protocol":"clawdline.notice","version":3,"kind":"task_reminder","task_id":"` + id +
		`","notice_id":"` + notice + `","body":"task a7000000 is not acknowledged — run clawdline task show ` + id +
		`; that closes this notice"}</clawdline-notice>`
	path := writeRecord(t,
		claudeRow("user", first),
		claudeRow("user", bare),
		claudeRow("user", reminder),
		claudeRow("user", strings.Replace(first, `"outstanding":2`, `"result_path":"/tmp/r.json"`, 1)),
		claudeRow("user", strings.Replace(reminder, `"task_id"`, `"task"`, 1)),
		claudeRow("user", strings.Replace(reminder, `"notice_id":"`+notice+`"`, `"notice_id":"n-1"`, 1)),
		claudeRow("user", strings.Replace(first, `"task_finished"`, `"workspace_overlap"`, 1)),
	)
	page, _ := ReadClaude(path, 10)
	if len(page.Entries) != 7 {
		t.Fatalf("%+v", page.Entries)
	}
	n := page.Entries[0]
	if n.Kind != KindNotice || n.Notice.Task == nil || n.Notice.Task.ID != id || n.Notice.State != "timeout" ||
		n.Notice.NoticeID != notice || n.Notice.Outstanding != 2 || n.Notice.Leftovers != 1 ||
		!n.Notice.ClaimsReleased || !n.Notice.ChildMayStillWrite || n.Notice.ResultPath != "" {
		t.Fatalf("first notice: %+v %+v", n, n.Notice)
	}
	if b := page.Entries[1]; b.Kind != KindNotice || b.Notice.Kind != "task_stalled" || b.Notice.Outstanding != 0 ||
		b.Notice.ClaimsReleased {
		t.Fatalf("a notice with no optional keys: %+v %+v", b, b.Notice)
	}
	r := page.Entries[2]
	if r.Kind != KindNotice || r.Notice.Kind != "task_reminder" || r.Notice.Task == nil || r.Notice.Task.ID != id ||
		r.Notice.NoticeID != notice || r.Text != r.Notice.Body {
		t.Fatalf("reminder: %+v %+v", r, r.Notice)
	}
	for i, why := range []string{"a version 2 key in version 3", "a reminder with a task object",
		"a notice id that is not one", "a version 3 of another kind"} {
		if page.Entries[i+3].Kind != KindUser {
			t.Errorf("%s was read as a notice: %+v", why, page.Entries[i+3])
		}
	}
	// A reminder handed to the model is the root reading that notice, as the
	// notice itself is.
	if read, err := NoticeHanded(writeRecord(t, claudeRow("user", reminder)), session.AssistantClaude, notice); err != nil || !read {
		t.Fatalf("a reminder in the record: read %v, %v", read, err)
	}
}

func TestTailWindowDropsItsCutLine(t *testing.T) {
	// A first row longer than the whole window: whatever of it the window
	// holds is a fragment, and must not be read as a turn.
	big := claudeRow("user", strings.Repeat("x", ReadBudget))
	path := writeRecord(t, big, claudeRow("user", "second"), claudeRow("user", "third"))
	page, _ := ReadClaude(path, 10)
	if len(page.Entries) != 2 || page.Entries[0].Text != "second" {
		t.Fatalf("%d entries", len(page.Entries))
	}
	page, _ = ReadClaude(path, 1)
	if len(page.Entries) != 1 || page.Entries[0].Text != "third" {
		t.Fatalf("limit keeps the newest: %+v", page.Entries)
	}
}

// limits N17: the read looks at only the record's last ReadBudget bytes. When
// that window runs out before the page is full, the page says how much was
// never read; the Swift app cuts the same window and says nothing, so its page
// reads as if the conversation began at its first entry.
func TestAReadWindowThatRunsOutSaysHowMuchWasNotRead(t *testing.T) {
	var b strings.Builder
	write := func(row m) {
		line, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	write(claudeRow("user", "the first thing anybody said"))
	// Rows that yield no entry, past the window: what a long tool-heavy
	// conversation's middle is to this reader.
	filler := m{"type": "progress", "data": strings.Repeat("x", 4000)}
	for b.Len() < ReadBudget+(1<<20) {
		write(filler)
	}
	write(claudeRow("user", "the newest question"))
	write(claudeRow("assistant", []m{{"type": "text", "text": "the newest answer"}}))
	path := filepath.Join(t.TempDir(), "long.jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	size := int64(b.Len())

	page, err := ReadClaude(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 {
		t.Fatalf("read %d entries, want the two inside the window", len(page.Entries))
	}
	if page.Unread < size-ReadBudget || page.Unread > size {
		t.Fatalf("unread %d of %d bytes; want at least the %d before the window", page.Unread, size, size-ReadBudget)
	}

	// Asked for no more than the window holds: the page is what was asked
	// for, and nothing is owed.
	if page, _ := ReadClaude(path, 2); page.Unread != 0 || len(page.Entries) != 2 {
		t.Fatalf("a full page reads unread=%d entries=%d", page.Unread, len(page.Entries))
	}
	// A record the window covers whole has nothing unread.
	short := writeRecord(t, claudeRow("user", "hello"))
	if page, _ := ReadClaude(short, 200); page.Unread != 0 || len(page.Entries) != 1 {
		t.Fatalf("a short record reads unread=%d entries=%d", page.Unread, len(page.Entries))
	}
}

// A message Clawdline relays is typed in as a bracketed paste, so Claude Code
// records it wearing a pair of paste marks. The marks are Claude Code's; the
// words between them are the person's, and only the marks come off.
func TestPasteMarksComeOffAndTheirContentStays(t *testing.T) {
	path := writeRecord(t,
		claudeRow("user", `<pasted_content id="a6cc">另外 T3 這個 Session 看不到</pasted_content id="a6cc">`),
		m{"type": "queue-operation", "operation": "enqueue", "timestamp": "2026-09-16T10:00:01.000Z",
			"content": `<pasted_content id="b1">排隊中的那一句</pasted_content id="b1">`},
		claudeRow("user", `前面的話</pasted_content id="c2">`),
		// The negative control: the word, and no tag. Nothing here is a mark,
		// so nothing here may be taken off.
		claudeRow("user", "the wrapper is called pasted_content and I want to keep saying so"),
	)
	page, _ := ReadClaude(path, 10)
	got := []string{}
	for _, e := range page.Entries {
		got = append(got, e.Kind+"|"+e.Text)
	}
	want := strings.Join([]string{
		"user|另外 T3 這個 Session 看不到",
		"user|排隊中的那一句",
		"user|前面的話",
		"user|the wrapper is called pasted_content and I want to keep saying so",
	}, "\n")
	if strings.Join(got, "\n") != want {
		t.Fatalf("got %q", got)
	}
}

// Clawdline types an envelope as a bracketed paste, and Claude Code records
// the paste's marks around it. The envelope is still the whole turn, and must
// still be read as one — not shown as JSON in the person's name.
func TestAPastedEnvelopeIsStillTheEnvelope(t *testing.T) {
	notice := `<clawdline-notice>{"audience":"parent","body":"Task done","child_may_still_write":false,"claims_released":true,"kind":"task_finished","outstanding":0,"protocol":"clawdline.notice","result_path":"/tmp/r.json","state":"success","task":{"id":"t1","title":"Do it"},"version":1}</clawdline-notice>`
	message := `<clawdline-message>{"body":"hi","kind":"session_message","protocol":"clawdline.message","source":{"assistant":"codex","id":"%1","label":"Root"},"version":1}</clawdline-message>`
	pasted := func(id, inner string) string {
		return "\n\n<pasted_content id=\"" + id + "\">\n" + inner + "\n</pasted_content id=\"" + id + "\">\n"
	}
	path := writeRecord(t,
		claudeRow("user", pasted("3684", notice)),
		m{"type": "queue-operation", "operation": "enqueue", "timestamp": "2026-09-16T10:00:01.000Z",
			"content": pasted("3685", notice)},
		claudeRow("user", []m{{"type": "text", "text": pasted("3686", message)}}),
		// Not one paste that is the whole turn: each stays the person's text.
		claudeRow("user", "<pasted_content id=\"a\">\n"+notice+"\n</pasted_content id=\"b\">"),
		claudeRow("user", "look at this: "+pasted("3687", notice)),
		claudeRow("user", pasted("3688", notice)+pasted("3689", notice)),
	)
	page, _ := ReadClaude(path, 10)
	kinds := []string{}
	for _, e := range page.Entries {
		kinds = append(kinds, e.Kind)
	}
	want := []string{KindNotice, KindNotice, KindMessage, KindUser, KindUser, KindUser}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	if n := page.Entries[0]; n.Text != "Task done" || n.Notice.Task.Title != "Do it" {
		t.Fatalf("notice: %+v %+v", n, n.Notice)
	}
	if msg := page.Entries[2]; msg.Text != "hi" || msg.Source != "Root" {
		t.Fatalf("message: %+v", msg)
	}
}

func TestClaudeBashModeReadsAsTheLineThatWasTyped(t *testing.T) {
	path := writeRecord(t,
		claudeRow("user", "<bash-input> ls -la</bash-input>"),
		claudeRow("user", "<bash-stdout>total 0\n\x1b[1mREADME.md\x1b[0m -&gt; docs</bash-stdout><bash-stderr>ls: cannot access &#39;x&#39;</bash-stderr>"),
		claudeRow("user", []m{{"type": "text", "text": "<bash-input>git status</bash-input>"}}),
		claudeRow("user", "<bash-stdout></bash-stdout><bash-stderr>\n</bash-stderr>"),
	)
	page, err := ReadClaude(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range page.Entries {
		got = append(got, e.Kind+"|"+e.Text)
		if strings.Contains(e.Text, "<bash-") {
			t.Fatalf("raw markup reached an entry: %q", e.Text)
		}
	}
	want := "user|! ls -la\ntoolResult|total 0\nREADME.md -> docs\nls: cannot access 'x'\nuser|!git status"
	if strings.Join(got, "\n") != want {
		t.Fatalf("got %q", got)
	}
}

func TestFirstUserOfABashModeSessionIsTheTypedLine(t *testing.T) {
	path := writeRecord(t,
		claudeRow("user", "<bash-input>git status</bash-input>"),
		claudeRow("user", "<bash-stdout>clean</bash-stdout><bash-stderr></bash-stderr>"),
	)
	got, err := FirstUser(path, "claude")
	if err != nil || got != "!git status" {
		t.Fatalf("first user = %q, %v", got, err)
	}
}

// Coordination uses the notice wrapper but its own protocol. Both stored
// body-only notices and newer typed notices must reach the notice renderer.
func TestCoordinationNoticesReachTheTranscript(t *testing.T) {
	const id = "a7000000-0000-4000-8000-000000000001"
	for _, kind := range []string{"pause", "wake"} {
		wire := `<clawdline-notice>{"protocol":"clawdline.coordination","version":1,"kind":"` + kind + `","request_id":"` + id + `","body":"Finish safely; then acknowledge."}</clawdline-notice>`
		for name, input := range map[string]string{"plain": wire, "pasted": "<pasted_content id=\"1\">\n" + wire + "\n</pasted_content id=\"1\">"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				claude, err := ReadClaude(writeRecord(t, claudeRow("user", input)), 10)
				if err != nil || len(claude.Entries) != 1 || claude.Entries[0].Kind != KindNotice || claude.Entries[0].Notice.Kind != kind || claude.Entries[0].Text != "Finish safely; then acknowledge." {
					t.Fatalf("Claude coordination notice: %+v, %v", claude.Entries, err)
				}
			})
		}
		codex, err := ReadCodex(writeRecord(t, codexItem(m{"type": "UserMessage", "content": []m{{"type": "text", "text": wire}}})), 10)
		if err != nil || len(codex.Entries) != 1 || codex.Entries[0].Kind != KindNotice || codex.Entries[0].Notice.Kind != kind {
			t.Fatalf("Codex coordination notice: %+v, %v", codex.Entries, err)
		}
	}
}

func TestCoordinationNoticeValidatesTypedFields(t *testing.T) {
	wire := `<clawdline-notice>{"protocol":"clawdline.coordination","version":1,"kind":"pause","request_id":"a7000000-0000-4000-8000-000000000001","body":"Finish safely.","requester_session_id":"a7000000-0000-4000-8000-000000000002","reason":"Prepare restart <b>carefully</b>","wake_condition":"lease:daemon_restart"}</clawdline-notice>`
	for _, kind := range []string{"pause", "wake"} {
		n, ok := decodeNotice(strings.Replace(wire, `"kind":"pause"`, `"kind":"`+kind+`"`, 1))
		if !ok || n.RequestID != "a7000000-0000-4000-8000-000000000001" || n.RequesterSessionID != "a7000000-0000-4000-8000-000000000002" || n.Reason != "Prepare restart <b>carefully</b>" || n.WakeCondition != "lease:daemon_restart" {
			t.Fatalf("typed notice = %+v, %v", n, ok)
		}
	}
	for name, change := range map[string][2]string{
		"wrong protocol":      {"clawdline.coordination", "clawdline.other"},
		"wrong version":       {`"version":1`, `"version":2`},
		"fractional version":  {`"version":1`, `"version":1.5`},
		"unknown kind":        {`"kind":"pause"`, `"kind":"safe"`},
		"invalid request":     {`"request_id":"a7000000-0000-4000-8000-000000000001"`, `"request_id":"no"`},
		"invalid requester":   {`"requester_session_id":"a7000000-0000-4000-8000-000000000002"`, `"requester_session_id":"no"`},
		"missing typed field": {`,"reason":"Prepare restart <b>carefully</b>"`, ""},
		"empty reason":        {`"reason":"Prepare restart <b>carefully</b>"`, `"reason":" "`},
		"invalid condition":   {`"wake_condition":"lease:daemon_restart"`, `"wake_condition":false`},
		"empty body":          {`"body":"Finish safely."`, `"body":""`},
		"extra action":        {`"version":1`, `"version":1,"action":"run"`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := strings.Replace(wire, change[0], change[1], 1)
			page, err := ReadClaude(writeRecord(t, claudeRow("user", raw)), 10)
			if err != nil || len(page.Entries) != 1 || page.Entries[0].Kind != KindUser || page.Entries[0].Text != raw {
				t.Fatalf("malformed envelope must remain ordinary text: %+v, %v", page.Entries, err)
			}
		})
	}
}

func TestClaudeBlankPeerOriginStopsWithoutFallingThroughToUserText(t *testing.T) {
	row := `{"type":"user","timestamp":"2026-12-07T00:00:00Z","origin":{"kind":"peer","body":"   "},"message":{"role":"user","content":"hello"}}`
	page, err := ReadClaude(writeRecord(t, row), 10)
	if err != nil {
		t.Fatalf("ReadClaude: %v", err)
	}
	if len(page.Entries) != 0 {
		t.Fatalf("blank peer origin must yield zero entries without falling through, got %+v", page.Entries)
	}
}
