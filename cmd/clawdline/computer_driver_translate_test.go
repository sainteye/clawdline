package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
)

type fakeCuaClient struct {
	calls []struct {
		name string
		args map[string]any
	}
}

func (f *fakeCuaClient) ListTools(context.Context) ([]cuadriver.Tool, error) {
	return []cuadriver.Tool{{Name: "list_apps"}, {Name: "list_windows"}, {Name: "get_window_state"}, {Name: "click"},
		{Name: "double_click"}, {Name: "set_value"}, {Name: "launch_app"}}, nil
}

func (f *fakeCuaClient) QuarantineKill(context.Context) error { return nil }

func (f *fakeCuaClient) Call(_ context.Context, _ string, name string, raw json.RawMessage) (cuadriver.ToolResult, error) {
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	f.calls = append(f.calls, struct {
		name string
		args map[string]any
	}{name: name, args: parsed})

	// cua-driver v0.34 answers like an MCP server: a Markdown text tree a
	// person reads in content, and the machine-readable object in
	// structuredContent. The text is long, so nothing in it is JSON.
	var payload any
	text := "## Result\n\n" + strings.Repeat("- [0] AXButton \"Save\"\n", 40)
	switch name {
	case "list_apps":
		payload = map[string]any{"apps": []map[string]any{
			{"bundle_id": "com.example.Notes", "name": "Notes", "pid": 4242},
			{"bundle_id": "com.example.Secret", "name": "Secret", "pid": 9999},
		}}
	case "list_windows":
		payload = map[string]any{"windows": []map[string]any{
			{"window_id": 701, "pid": 4242, "app_name": "Notes", "title": "Draft"},
			{"window_id": 702, "pid": 9999, "app_name": "Secret", "title": "Private"},
		}}
	case "get_window_state":
		payload = map[string]any{"snapshot_id": "s0001", "capture_id": "c0001", "window_id": 701, "pid": 4242,
			"elements": []any{map[string]any{"index": 3, "role": "AXButton", "title": "Save"}}}
	default:
		payload = map[string]any{"ok": true}
	}
	b, _ := json.Marshal(payload)
	item, _ := json.Marshal(map[string]any{"type": "text", "text": text})
	return cuadriver.ToolResult{Content: []json.RawMessage{item}, Structured: b}, nil
}

type alwaysLive struct{}

func (alwaysLive) IsLive(computer.Actor) bool { return true }

func TestCuaDriverTranslatesV034WireShapesThroughAllowlist(t *testing.T) {
	fake := &fakeCuaClient{}
	driver := &cuaDriver{client: fake}
	bridge := computerbridge.New(computerbridge.Options{
		StateDir: t.TempDir(),
		Driver:   driver,
		Liveness: alwaysLive{},
		Platform: computerbridge.Platform{BackgroundPixelVerified: true},
	})
	if err := bridge.UpdateSettings(computer.Settings{
		Enabled:       true,
		AppPolicyMode: computer.AppPolicyAllowlist,
		AllowedApps:   []string{"com.example.Notes"},
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	actor := computer.Actor{Kind: computer.ActorSession, ID: "sess-1", DisplayName: "Test"}

	// 1. list_apps normalizes bundle_id and filters out non-allowlisted app.
	res, err := bridge.Call(context.Background(), actor, "list_apps", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list_apps: %v", err)
	}
	var apps computer.AppList
	if err := json.Unmarshal(res.Result, &apps); err != nil || len(apps.Apps) != 1 || apps.Apps[0].AppID != "com.example.Notes" {
		t.Fatalf("unexpected filtered apps: %s (%v)", res.Result, err)
	}

	// 2. list_windows normalizes integer window_id=701 and maps pid 4242 -> com.example.Notes.
	res, err = bridge.Call(context.Background(), actor, "list_windows", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list_windows: %v", err)
	}
	var wins computer.WindowList
	if err := json.Unmarshal(res.Result, &wins); err != nil || len(wins.Windows) != 1 || wins.Windows[0].WindowID != "701" || wins.Windows[0].AppID != "com.example.Notes" {
		t.Fatalf("unexpected filtered windows: %s (%v)", res.Result, err)
	}

	// 3. get_window_state sends integer window_id and injected pid=4242 to cua-driver.
	if _, err := bridge.Call(context.Background(), actor, "get_window_state", json.RawMessage(`{"window_id":701}`)); err != nil {
		t.Fatalf("get_window_state: %v", err)
	}
	last := fake.calls[len(fake.calls)-1]
	if last.args["window_id"] != float64(701) || last.args["pid"] != float64(4242) {
		t.Fatalf("expected integer window_id=701 and injected pid=4242, got %#v", last.args)
	}

	// 4. launch_app translates app_id -> bundle_id without passing raw app_id.
	if _, err := bridge.Call(context.Background(), actor, "launch_app", json.RawMessage(`{"app_id":"com.example.Notes"}`)); err != nil {
		t.Fatalf("launch_app: %v", err)
	}
	last = fake.calls[len(fake.calls)-1]
	if last.args["bundle_id"] != "com.example.Notes" || last.args["app_id"] != nil {
		t.Fatalf("expected bundle_id without app_id, got %#v", last.args)
	}
}

func TestCuaDriverElementTokenCallsUseStructuredSnapshotAndBoundPID(t *testing.T) {
	fake := &fakeCuaClient{}
	bridge := computerbridge.New(computerbridge.Options{
		StateDir: t.TempDir(),
		Driver:   &cuaDriver{client: fake},
		Liveness: alwaysLive{},
		Platform: computerbridge.Platform{BackgroundPixelVerified: true},
	})
	if err := bridge.UpdateSettings(computer.Settings{
		Enabled: true, AppPolicyMode: computer.AppPolicyAllowlist, AllowedApps: []string{"com.example.Notes"},
	}); err != nil {
		t.Fatal(err)
	}
	actor := computer.Actor{Kind: computer.ActorSession, ID: "sess-1", DisplayName: "Test"}
	ctx := context.Background()
	for _, tool := range []string{"list_apps", "list_windows"} {
		if _, err := bridge.Call(ctx, actor, tool, json.RawMessage(`{}`)); err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
	}
	res, err := bridge.Call(ctx, actor, "get_window_state", json.RawMessage(`{"window_id":"701"}`))
	if err != nil {
		t.Fatalf("get_window_state: %v", err)
	}
	var state computer.WindowState
	if json.Unmarshal(res.Result, &state) != nil || state.SnapshotID != "s0001" || state.WindowID != "701" {
		t.Fatalf("window state lost its structured content: %s", res.Result)
	}
	for _, call := range []struct{ tool, args string }{
		{"click", `{"element_token":"s0001:3"}`},
		{"double_click", `{"element_token":"s0001:3"}`},
		{"set_value", `{"element_token":"s0001:3","value":"hello"}`},
	} {
		if _, err := bridge.Call(ctx, actor, call.tool, json.RawMessage(call.args)); err != nil {
			t.Fatalf("%s by element_token: %v", call.tool, err)
		}
		last := fake.calls[len(fake.calls)-1]
		if last.name != call.tool || last.args["element_token"] != "s0001:3" || last.args["pid"] != float64(4242) {
			t.Fatalf("%s sent %#v; want the element_token and bound pid 4242", call.tool, last.args)
		}
	}
}

func TestCuaDriverInjectsBoundPIDOnlyForToolsThatTakeOne(t *testing.T) {
	d := &cuaDriver{}
	token := map[string]json.RawMessage{"element_token": json.RawMessage(`"s1:2"`)}
	for _, tool := range []string{"double_click", "set_value", "right_click", "click", "invoke_menu", "type_text"} {
		raw, err := d.translateRequest(computer.CallRequest{Tool: tool, Args: token, PID: 77})
		var got map[string]any
		if err != nil || json.Unmarshal(raw, &got) != nil || got["pid"] != float64(77) {
			t.Fatalf("%s: %s %v; want pid 77", tool, raw, err)
		}
	}
	for _, tool := range []string{"list_windows", "list_apps", "launch_app"} {
		raw, _ := d.translateRequest(computer.CallRequest{Tool: tool, Args: map[string]json.RawMessage{}, PID: 77})
		if strings.Contains(string(raw), "pid") {
			t.Fatalf("%s got a pid it does not take: %s", tool, raw)
		}
	}
	raw, _ := d.translateRequest(computer.CallRequest{Tool: "click", Args: map[string]json.RawMessage{"pid": json.RawMessage(`5`)}, PID: 77})
	if !strings.Contains(string(raw), `"pid":5`) {
		t.Fatalf("an explicit pid was overwritten: %s", raw)
	}
}

func TestCuaDriverResultPrefersStructuredContentAndFallsBackToJSONText(t *testing.T) {
	text := func(s string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"type": "text", "text": s})
		return b
	}
	out, err := normalizeToolResult(cuadriver.ToolResult{
		Content: []json.RawMessage{text(`{"from":"text"}`)}, Structured: json.RawMessage(`{"from":"structured"}`),
	})
	if err != nil || string(out.Result) != `{"from":"structured"}` {
		t.Fatalf("structured = %s, %v", out.Result, err)
	}
	out, err = normalizeToolResult(cuadriver.ToolResult{Content: []json.RawMessage{text(`{"from":"text"}`)}})
	if err != nil || string(out.Result) != `{"from":"text"}` {
		t.Fatalf("fallback = %s, %v", out.Result, err)
	}
}

func TestCuaDriverIsErrorResultIsATypedRefusal(t *testing.T) {
	item, _ := json.Marshal(map[string]string{"type": "text", "text": "element s1:9 not found"})
	_, err := normalizeToolResult(cuadriver.ToolResult{Content: []json.RawMessage{item}, IsError: true})
	var r *computer.RefusalError
	if !errors.As(err, &r) || r.Code != computer.CodeDriverUnavailable || r.Detail != driverErrorDetail || !strings.Contains(r.Message, "not found") {
		t.Fatalf("isError result = %v; want a typed driver refusal", err)
	}
}

func TestCuaDriverNotDeliveredErrorsAreTypedRefusals(t *testing.T) {
	for _, cause := range []error{context.Canceled, cuadriver.ErrDriverUnavailable, cuadriver.ErrDriverProtocol} {
		err := driverRefusal(fmt.Errorf("%w: %w", cuadriver.ErrNotDelivered, cause))
		var r *computer.RefusalError
		if !errors.As(err, &r) || r.Code != computer.CodeDriverUnavailable || r.Detail != notDeliveredDetail {
			t.Fatalf("%v: %v; want a not-delivered refusal", cause, err)
		}
	}
	if err := driverRefusal(fmt.Errorf("%w: %w", cuadriver.ErrNotDelivered, cuadriver.ErrDriverMissing)); computer.CodeOf(err) != computer.CodeDriverMissing {
		t.Fatalf("a missing driver lost its own code: %v", err)
	}
	if err := driverRefusal(context.DeadlineExceeded); computer.CodeOf(err) != "" {
		t.Fatalf("an error after the write must stay unknown: %v", err)
	}
}
