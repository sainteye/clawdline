package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/agentdesktop"
	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
	"github.com/sainteye/clawdline/internal/domain/computer"
)

type fakeSwitchCuaClient struct{ installed bool }

func (f *fakeSwitchCuaClient) ListTools(context.Context) ([]cuadriver.Tool, error) { return nil, nil }
func (f *fakeSwitchCuaClient) Call(context.Context, string, string, json.RawMessage) (cuadriver.ToolResult, error) {
	return cuadriver.ToolResult{}, nil
}
func (f *fakeSwitchCuaClient) QuarantineKill(context.Context) error { return nil }
func (f *fakeSwitchCuaClient) Installed() bool                      { return f.installed }

type fakeADRunner struct {
	installed bool
	calls     [][]string
	stdins    []string
	reply     func(args []string) (agentdesktop.Envelope, error)
}

func (f *fakeADRunner) Installed() bool                      { return f.installed }
func (f *fakeADRunner) QuarantineKill(context.Context) error { return nil }
func (f *fakeADRunner) Run(_ context.Context, args []string, stdin string) (agentdesktop.Envelope, error) {
	f.calls = append(f.calls, append([]string{}, args...))
	f.stdins = append(f.stdins, stdin)
	return f.reply(args)
}

func TestAgentDesktopDriverSnapshotFlattensAndNormalizesSnapID(t *testing.T) {
	runner := &fakeADRunner{
		installed: true,
		reply: func(args []string) (agentdesktop.Envelope, error) {
			switch args[0] {
			case "list-apps":
				return agentdesktop.Envelope{OK: true, Command: "list-apps", Data: json.RawMessage(`{"apps":[{"bundle_id":"com.apple.finder","name":"Finder","pid":724}]}`)}, nil
			case "list-windows":
				return agentdesktop.Envelope{OK: true, Command: "list-windows", Data: json.RawMessage(`[{"id":"w-10","app_name":"Finder","pid":724,"title":"Downloads","bounds":{"x":0,"y":38,"width":1000,"height":700},"visible":true}]`)}, nil
			case "snapshot":
				return agentdesktop.Envelope{OK: true, Command: "snapshot", Data: json.RawMessage(`{
					"app":"Finder","complete":true,"ref_count":2,"snapshot_id":"s123",
					"tree":{"role":"window","name":"Downloads","bounds":{"x":0,"y":38,"width":1000,"height":700},"children":[
						{"role":"button","name":"Back","ref_id":"@s123:e1","available_actions":["Click"]},
						{"role":"textfield","name":"Search","ref_id":"@s123:e2","available_actions":["SetValue"]}
					]}
				}`)}, nil
			case "click":
				return agentdesktop.Envelope{OK: true, Command: "click", Data: json.RawMessage(`{"effect":"observed"}`)}, nil
			default:
				return agentdesktop.Envelope{OK: false, Error: &agentdesktop.CommandError{Code: "STALE_REF", Message: "ref expired"}}, nil
			}
		},
	}

	d := &agentDesktopDriver{client: runner}
	if st := d.Status(context.Background()); st.Kind != computer.DriverAgentDesktop || st.State != computer.DriverStopped {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	winResp, err := d.Call(context.Background(), computer.CallRequest{Tool: computer.ToolListWindows, Session: "sess-1"})
	if err != nil {
		t.Fatalf("list_windows failed: %v", err)
	}
	var wl computer.WindowList
	if err := json.Unmarshal(winResp.Result, &wl); err != nil || len(wl.Windows) != 1 || wl.Windows[0].AppID != "com.apple.finder" {
		t.Fatalf("unexpected window list: %s (%v)", winResp.Result, err)
	}

	snapResp, err := d.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolGetWindowState,
		Session: "sess-1",
		Args: map[string]json.RawMessage{
			"window_id":          json.RawMessage(`"w-10"`),
			"include_screenshot": json.RawMessage(`false`),
		},
	})
	if err != nil {
		t.Fatalf("window-state failed: %v", err)
	}
	var ws computer.WindowState
	if err := json.Unmarshal(snapResp.Result, &ws); err != nil {
		t.Fatalf("decode window state: %v", err)
	}
	if ws.SnapshotID != "@s123" || ws.WindowID != "w-10" || ws.PID != 724 {
		t.Fatalf("unexpected window state metadata: %+v", ws)
	}
	if !strings.Contains(string(ws.Elements), `"@s123:e1"`) {
		t.Fatalf("expected flattened ref_id in elements: %s", ws.Elements)
	}

	_, err = d.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolClick,
		Session: "sess-1",
		Args:    map[string]json.RawMessage{"element_token": json.RawMessage(`"@s123:e1"`)},
	})
	if err != nil {
		t.Fatalf("click failed: %v", err)
	}
	lastCall := runner.calls[len(runner.calls)-1]
	if strings.Join(lastCall, " ") != "click --session sess-1 @s123:e1" {
		t.Fatalf("unexpected click args: %v", lastCall)
	}
}

func TestSwitchingDriverRoutesByKind(t *testing.T) {
	ad := &agentDesktopDriver{client: &fakeADRunner{installed: false}}
	cua := &cuaDriver{client: &fakeSwitchCuaClient{installed: true}}
	sw := newSwitchingDriver(ad, cua)

	if st := sw.Status(context.Background()); st.Kind != computer.DriverAgentDesktop || st.State != computer.DriverMissing {
		t.Fatalf("default engine status = %+v, want agent_desktop missing", st)
	}
	sw.SetKind(computer.DriverCua)
	if st := sw.Status(context.Background()); st.Kind != computer.DriverCua || st.State != computer.DriverStopped {
		t.Fatalf("switched engine status = %+v, want cua_driver stopped", st)
	}
}
