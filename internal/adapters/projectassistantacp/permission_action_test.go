package projectassistantacp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestAPermissionCardSaysWhatTheToolWantsToDo(t *testing.T) {
	run := permissionAction(json.RawMessage(`{"sessionId":"s","toolCall":{"toolCallId":"c","title":"rm -rf /tmp/x","kind":"execute","rawInput":{"command":"rm -rf /tmp/x","description":"Delete"}},"options":[]}`))
	if run == nil || run.ToolKind != "execute" || run.Title != "rm -rf /tmp/x" || run.Detail != "rm -rf /tmp/x" || run.Shortened {
		t.Fatalf("command: %+v", run)
	}
	edit := permissionAction(json.RawMessage(`{"toolCall":{"title":"Write notes.md","kind":"edit","rawInput":{"file_path":"/repo/notes.md"},"content":[{"type":"diff","path":"/repo/notes.md","oldText":"a","newText":"b"},{"type":"content","content":{"type":"text","text":"ignored when input exists"}}]}}`))
	if edit == nil || edit.Detail != "/repo/notes.md" || len(edit.Diffs) != 1 || edit.Diffs[0].OldText != "a" || edit.Diffs[0].NewText != "b" {
		t.Fatalf("edit: %+v", edit)
	}
	plan := permissionAction(json.RawMessage(`{"toolCall":{"title":"Approve Plan","kind":"switch_mode","rawInput":{"plan":"# Plan\n1. Write","planFilePath":"/p.md"}}}`))
	if plan == nil || plan.Detail != "# Plan\n1. Write" {
		t.Fatalf("plan text: %+v", plan)
	}
	other := permissionAction(json.RawMessage(`{"toolCall":{"title":"Other","kind":"other","rawInput":{"answer":"x"}}}`))
	if other == nil || other.Detail != `{"answer":"x"}` {
		t.Fatalf("input as JSON: %+v", other)
	}
	if permissionAction(json.RawMessage(`{"toolCall":"not an object"}`)) != nil || permissionAction(json.RawMessage(`{"options":[]}`)) != nil {
		t.Fatal("an unreadable or empty tool call produced an action")
	}
}

func TestALargeActionIsShortenedWithinItsBound(t *testing.T) {
	big := strings.Repeat("界", capacity.MaximumBotPermissionActionBytes)
	raw, _ := json.Marshal(map[string]any{"toolCall": map[string]any{"title": "Write", "kind": "edit", "rawInput": map[string]string{"command": big},
		"content": []any{map[string]string{"type": "diff", "path": "a", "oldText": big, "newText": big}, map[string]string{"type": "diff", "path": "b", "oldText": "x", "newText": "y"}}}})
	a := permissionAction(raw)
	total := len(a.Title) + len(a.ToolKind) + len(a.Detail)
	for _, d := range a.Diffs {
		total += len(d.Path) + len(d.OldText) + len(d.NewText)
		if !utf8.ValidString(d.OldText) || !utf8.ValidString(d.NewText) {
			t.Fatal("a diff was cut inside a character")
		}
	}
	if !a.Shortened || total > capacity.MaximumBotPermissionActionBytes || !utf8.ValidString(a.Detail) {
		t.Fatalf("shortened=%v total=%d", a.Shortened, total)
	}
}

func TestCodexApprovalRecoversCommandFromItsToolCall(t *testing.T) {
	var offers []*pa.PermissionOffer
	c := &Client{
		ctx: context.Background(), agent: pa.Codex, sessionID: "session", turnID: "turn",
		permissions: make(map[string]nativePermission),
		sink: func(_ context.Context, event app.ProtocolEvent) error {
			if event.Permission != nil {
				offers = append(offers, event.Permission)
			}
			return nil
		},
	}
	send := func(method, id, params string) {
		t.Helper()
		if err := c.handle(frame{Method: method, ID: json.RawMessage(id), Params: json.RawMessage(params)}); err != nil {
			t.Fatal(err)
		}
	}
	send("session/update", "", `{"sessionId":"session","update":{"sessionUpdate":"tool_call","toolCallId":"shell","kind":"execute","status":"in_progress","title":"Inspect workspace","rawInput":{"command":"git status --short","cwd":"/fixture"}}}`)
	send("session/update", "", `{"sessionId":"session","update":{"sessionUpdate":"tool_call","toolCallId":"another","kind":"execute","status":"in_progress","title":"Another command","rawInput":{"command":"git diff --stat"}}}`)
	ask := func(id, tool, extra string) *pa.PermissionOffer {
		t.Helper()
		send("session/request_permission", id, `{"sessionId":"session","toolCall":{"toolCallId":"`+tool+`","kind":"execute","status":"pending","title":""`+extra+`},"options":[{"optionId":"once","name":"Allow","kind":"allow_once"},{"optionId":"session","name":"Allow for this session","kind":"allow_always"},{"optionId":"always","name":"Always allow","kind":"allow_always"},{"optionId":"cancel","name":"Cancel","kind":"reject_once"}]}`)
		return offers[len(offers)-1]
	}
	recovered := ask("1", "shell", "")
	if recovered.Action.Detail != "git status --short" || len(recovered.Options) != 4 {
		t.Errorf("sparse approval: %+v, options: %d", recovered.Action, len(recovered.Options))
	}
	direct := ask("2", "shell", `,"rawInput":{"command":"git status --porcelain=v1"}`)
	if direct.Action.Detail != "git status --porcelain=v1" {
		t.Errorf("approval input lost precedence: %+v", direct.Action)
	}
	unknown := ask("3", "different", "")
	if unknown.Action.Detail != "" {
		t.Errorf("unrelated command shown: %+v", unknown.Action)
	}
	send("session/update", "", `{"sessionId":"session","update":{"sessionUpdate":"tool_call_update","toolCallId":"shell","status":"completed"}}`)
	completed := ask("4", "shell", "")
	if completed.Action.Detail != "" {
		t.Errorf("completed command shown for a new sparse approval: %+v", completed.Action)
	}
}
