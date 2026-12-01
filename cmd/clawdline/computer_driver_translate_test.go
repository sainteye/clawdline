package main

import (
	"context"
	"encoding/json"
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
	return []cuadriver.Tool{{Name: "list_apps"}, {Name: "list_windows"}, {Name: "get_window_state"}, {Name: "click"}, {Name: "launch_app"}}, nil
}

func (f *fakeCuaClient) QuarantineKill(context.Context) error { return nil }

func (f *fakeCuaClient) Call(_ context.Context, _ string, name string, raw json.RawMessage) (cuadriver.ToolResult, error) {
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	f.calls = append(f.calls, struct {
		name string
		args map[string]any
	}{name: name, args: parsed})

	var payload any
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
		payload = map[string]any{"snapshot_id": "s0001", "capture_id": "c0001", "window_id": 701, "elements": []any{}}
	default:
		payload = map[string]any{"ok": true}
	}
	b, _ := json.Marshal(payload)
	item, _ := json.Marshal(map[string]any{"type": "text", "text": string(b)})
	return cuadriver.ToolResult{Content: []json.RawMessage{item}}, nil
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
