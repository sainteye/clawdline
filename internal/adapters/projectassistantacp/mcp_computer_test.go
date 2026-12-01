package projectassistantacp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/computer"
)

type scriptedComputerTools struct {
	mcpTestTools
	calls    *[]app.ComputerCall
	takeover *[]app.ComputerTakeoverRequest
}

func (t scriptedComputerTools) ComputerStatus(context.Context) (app.ComputerStatus, error) {
	return app.ComputerStatus{Enabled: true, BotEnabled: true, Driver: "running", AppPolicy: "allowlist"}, nil
}

func (t scriptedComputerTools) ComputerCall(_ context.Context, q app.ComputerCall) (app.ComputerResult, error) {
	*t.calls = append(*t.calls, q)
	switch q.Tool {
	case computer.ToolTypeText:
		// A driver that echoes what it typed must not reach the trace.
		return app.ComputerResult{Result: q.Args, LockEpoch: 2}, nil
	case computer.ToolClick:
		return app.ComputerResult{}, &app.ComputerFailure{Code: string(computer.CodeBusy), HolderName: "Session A", RetryAfterSeconds: 30}
	}
	return app.ComputerResult{Result: json.RawMessage(`{"apps":[]}`), LockEpoch: 2}, nil
}

func (t scriptedComputerTools) ComputerRequestTakeover(_ context.Context, q app.ComputerTakeoverRequest) (app.ComputerTakeoverResult, error) {
	*t.takeover = append(*t.takeover, q)
	return app.ComputerTakeoverResult{Released: true, Notified: true}, nil
}

func TestOwnedMCPComputerToolsKeepPrivateTextAndTypedRefusals(t *testing.T) {
	var calls []app.ComputerCall
	var takeovers []app.ComputerTakeoverRequest
	f := newMCPFixture(t, scriptedComputerTools{calls: &calls, takeover: &takeovers})
	f.initialize(t)
	code, list := f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	for _, name := range []string{"computer_status", "computer_call", "computer_request_takeover"} {
		if code != 200 || !strings.Contains(string(list), `"name":"`+name+`"`) {
			t.Fatalf("tools/list lacks %s: %d", name, code)
		}
	}
	const secret = "plaintext-should-never-be-echoed"
	r := f.call(t, "computer_call", map[string]any{"tool": "type_text", "args": map[string]any{"text": secret}})
	if r.Result.IsError || len(r.Result.Content) != 1 || strings.Contains(r.Result.Content[0].Text, secret) || !strings.Contains(r.Result.Content[0].Text, `"done":true`) {
		t.Fatalf("type_text result: %+v", r.Result)
	}
	if len(calls) != 1 || !strings.Contains(string(calls[0].Args), secret) {
		t.Fatalf("the Host did not receive the arguments unchanged: %+v", calls)
	}
	r = f.call(t, "computer_call", map[string]any{"tool": "list_apps"})
	if r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, `"apps":[]`) {
		t.Fatalf("list_apps: %+v", r.Result)
	}
	r = f.call(t, "computer_call", map[string]any{"tool": "click", "args": map[string]any{"element_token": "e1"}})
	if !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, `"code":"computer_busy"`) || !strings.Contains(r.Result.Content[0].Text, "Session A") {
		t.Fatalf("a busy refusal: %+v", r.Result)
	}
	r = f.call(t, "computer_status", map[string]any{})
	if r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, `"bot_enabled":true`) {
		t.Fatalf("status: %+v", r.Result)
	}
	r = f.call(t, "computer_request_takeover", map[string]any{"reason": "sign in", "app": "Notes"})
	if r.Result.IsError || len(takeovers) != 1 || takeovers[0].Reason != "sign in" || !strings.Contains(r.Result.Content[0].Text, `"released":true`) {
		t.Fatalf("takeover: %+v %+v", r.Result, takeovers)
	}
	if r = f.call(t, "computer_request_takeover", map[string]any{}); !r.Result.IsError {
		t.Fatalf("a takeover without a reason: %+v", r.Result)
	}
}
