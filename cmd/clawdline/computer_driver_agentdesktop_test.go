package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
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

func makeTestPNGBase64(t *testing.T, w, h int) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestAgentDesktopDriverCaptureIDScalesAndFocusesWindow(t *testing.T) {
	// 2000x1000 Retina PNG -> fitSnapshot resizes to max width 1280 (1280x640).
	pngB64 := makeTestPNGBase64(t, 2000, 1000)
	runner := &fakeADRunner{
		installed: true,
		reply: func(args []string) (agentdesktop.Envelope, error) {
			switch args[0] {
			case "snapshot":
				return agentdesktop.Envelope{OK: true, Command: "snapshot", Data: json.RawMessage(`{
					"app":"LINE","complete":true,"ref_count":1,"snapshot_id":"s900",
					"tree":{"role":"window","name":"LINE","bounds":{"x":100,"y":40,"width":1000,"height":500},"children":[
						{"role":"button","name":"Chat","ref_id":"@s900:e1","states":["offscreen"],"available_actions":["Click"]}
					]}
				}`)}, nil
			case "screenshot":
				raw, _ := json.Marshal(map[string]any{
					"data":         pngB64,
					"format":       "png",
					"width":        2000,
					"height":       1000,
					"scale_factor": 2.0,
				})
				return agentdesktop.Envelope{OK: true, Command: "screenshot", Data: raw}, nil
			case "focus-window", "mouse-click":
				return agentdesktop.Envelope{OK: true, Command: args[0], Data: json.RawMessage(`{"ok":true}`)}, nil
			default:
				return agentdesktop.Envelope{OK: false, Error: &agentdesktop.CommandError{Code: "INVALID_ARGS", Message: "unexpected " + args[0]}}, nil
			}
		},
	}

	d := &agentDesktopDriver{client: runner}
	resp, err := d.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolGetWindowState,
		Session: "sess-1",
		Args:    map[string]json.RawMessage{"window_id": json.RawMessage(`"w-867"`)},
	})
	if err != nil {
		t.Fatalf("window-state failed: %v", err)
	}
	if resp.Width != 1280 || resp.Height != 640 {
		t.Fatalf("unexpected fitted screenshot dims: %dx%d", resp.Width, resp.Height)
	}
	var payload map[string]any
	if err := json.Unmarshal(resp.Result, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["screenshot_width"] != float64(1280) || payload["screenshot_height"] != float64(640) {
		t.Fatalf("missing screenshot dims in payload: %v", payload)
	}
	if !strings.Contains(string(resp.Result), `"states":["offscreen"]`) {
		t.Fatalf("expected element states to be preserved: %s", resp.Result)
	}

	// Click center of the 1280x640 snapshot (640, 320) -> logical window (500, 250) -> screen (600, 290).
	_, err = d.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolClick,
		Session: "sess-1",
		Args: map[string]json.RawMessage{
			"capture_id":    json.RawMessage(`"@s900"`),
			"delivery_mode": json.RawMessage(`"foreground"`),
			"x":             json.RawMessage(`640`),
			"y":             json.RawMessage(`320`),
		},
	})
	if err != nil {
		t.Fatalf("capture_id foreground click failed: %v", err)
	}
	if len(runner.calls) < 4 {
		t.Fatalf("expected focus-window before mouse-click, got calls: %v", runner.calls)
	}
	focusCall := strings.Join(runner.calls[len(runner.calls)-2], " ")
	clickCall := strings.Join(runner.calls[len(runner.calls)-1], " ")
	if focusCall != "focus-window --window-id w-867 --headed" {
		t.Fatalf("expected focus-window before click, got %q", focusCall)
	}
	if clickCall != "mouse-click --headed --xy 600,290" {
		t.Fatalf("expected scaled screen coords 600,290, got %q", clickCall)
	}
}

func TestAgentDesktopDriverOffscreenAutoScrollToAndRetry(t *testing.T) {
	clickAttempts := 0
	runner := &fakeADRunner{
		installed: true,
		reply: func(args []string) (agentdesktop.Envelope, error) {
			switch args[0] {
			case "click":
				clickAttempts++
				if clickAttempts == 1 {
					return agentdesktop.Envelope{
						OK:      false,
						Command: "click",
						Error: &agentdesktop.CommandError{
							Code:       "ACTION_FAILED",
							Message:    "Target is not actionable: visible (live offscreen state is true)",
							Suggestion: "The target is off screen. Run 'scroll-to' on its ref first.",
							Disposition: &agentdesktop.ErrorDisp{
								Delivery: "not_delivered",
								Retry:    "safe",
							},
						},
					}, nil
				}
				return agentdesktop.Envelope{OK: true, Command: "click", Data: json.RawMessage(`{"effect":"observed"}`)}, nil
			case "scroll-to":
				return agentdesktop.Envelope{OK: true, Command: "scroll-to", Data: json.RawMessage(`{"ok":true}`)}, nil
			default:
				return agentdesktop.Envelope{OK: false, Error: &agentdesktop.CommandError{Code: "INVALID_ARGS", Message: "unexpected"}}, nil
			}
		},
	}

	d := &agentDesktopDriver{client: runner}
	if _, err := d.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolClick,
		Session: "sess-1",
		Args:    map[string]json.RawMessage{"element_token": json.RawMessage(`"@s1:e83"`)},
	}); err != nil {
		t.Fatalf("expected scroll-to retry to succeed, got: %v", err)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("expected [click, scroll-to, click], got %v", runner.calls)
	}
	if strings.Join(runner.calls[1], " ") != "scroll-to --session sess-1 @s1:e83" {
		t.Fatalf("unexpected scroll-to args: %v", runner.calls[1])
	}

	// When scroll-to itself fails, return the original refusal without retrying click.
	failRunner := &fakeADRunner{
		installed: true,
		reply: func(args []string) (agentdesktop.Envelope, error) {
			if args[0] == "click" {
				return agentdesktop.Envelope{
					OK:      false,
					Command: "click",
					Error: &agentdesktop.CommandError{
						Code:        "ACTION_FAILED",
						Message:     "Target is not actionable: visible (live offscreen state is true)",
						Disposition: &agentdesktop.ErrorDisp{Delivery: "not_delivered", Retry: "safe"},
					},
				}, nil
			}
			return agentdesktop.Envelope{
				OK:      false,
				Command: "scroll-to",
				Error: &agentdesktop.CommandError{
					Code:        "ACTION_FAILED",
					Message:     "Target window is unavailable",
					Disposition: &agentdesktop.ErrorDisp{Delivery: "not_delivered", Retry: "safe"},
				},
			}, nil
		},
	}
	dFail := &agentDesktopDriver{client: failRunner}
	_, err := dFail.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolClick,
		Session: "sess-1",
		Args:    map[string]json.RawMessage{"element_token": json.RawMessage(`"@s1:e83"`)},
	})
	if computer.CodeOf(err) == "" {
		t.Fatalf("expected refusal when scroll-to fails, got %v", err)
	}
	if len(failRunner.calls) != 2 {
		t.Fatalf("must not retry click when scroll-to failed, got calls %v", failRunner.calls)
	}
}

func TestAgentDesktopDriverUncertainDeliveryAndLaunchForeground(t *testing.T) {
	// Uncertain delivery via v1.4 JSON field "delivery" must return a non-refusal error
	// so computerbridge quarantines the driver.
	uncertainRunner := &fakeADRunner{
		installed: true,
		reply: func(args []string) (agentdesktop.Envelope, error) {
			return agentdesktop.Envelope{
				OK:      false,
				Command: "click",
				Error: &agentdesktop.CommandError{
					Code:        "ACTION_FAILED",
					Message:     "lost connection mid-action",
					Disposition: &agentdesktop.ErrorDisp{Delivery: "delivery_uncertain", Retry: "unsafe"},
				},
			}, nil
		},
	}
	d := &agentDesktopDriver{client: uncertainRunner}
	_, err := d.Call(context.Background(), computer.CallRequest{
		Tool:    computer.ToolClick,
		Session: "sess-1",
		Args:    map[string]json.RawMessage{"element_token": json.RawMessage(`"@s1:e1"`)},
	})
	if err == nil || computer.CodeOf(err) != "" {
		t.Fatalf("delivery_uncertain must return non-refusal error for quarantine, got %v (code=%q)", err, computer.CodeOf(err))
	}

	// launch_app with foreground passes --activate --headed.
	launchRunner := &fakeADRunner{
		installed: true,
		reply: func(args []string) (agentdesktop.Envelope, error) {
			return agentdesktop.Envelope{OK: true, Command: "launch", Data: json.RawMessage(`{"app":"LINE"}`)}, nil
		},
	}
	dLaunch := &agentDesktopDriver{client: launchRunner}
	if _, err := dLaunch.Call(context.Background(), computer.CallRequest{
		Tool: computer.ToolLaunchApp,
		Args: map[string]json.RawMessage{
			"app_id":        json.RawMessage(`"jp.naver.line.mac"`),
			"delivery_mode": json.RawMessage(`"foreground"`),
		},
	}); err != nil {
		t.Fatalf("launch_app foreground failed: %v", err)
	}
	if got := strings.Join(launchRunner.calls[0], " "); got != "launch jp.naver.line.mac --activate --headed" {
		t.Fatalf("launch_app args = %q, want activate+headed", got)
	}
}
