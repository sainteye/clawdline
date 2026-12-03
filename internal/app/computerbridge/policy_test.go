package computerbridge

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

func TestRefusalsBeforeDispatch(t *testing.T) {
	e := newEnv(t, nil)
	_, err := call(e, alice, "list_apps", `{}`)
	wantCode(t, err, computer.CodeDisabled)

	e.enable(t, computer.AppPolicyAllApps)
	cases := []struct {
		tool, args string
		code       computer.RefusalCode
	}{
		{"kill_app", `{}`, computer.CodeToolNotAllowed},
		{"bring_to_front", `{}`, computer.CodeToolNotAllowed},
		{"clipboard_read", `{}`, computer.CodeToolNotAllowed},
		{"browser_click", `{}`, computer.CodeToolNotAllowed},
		{"click", `{"window_id":"w1","bogus":1}`, computer.CodeBadRequest},
		{"get_window_state", `{"window_id":"w1","screenshot_out_file":"/tmp/x"}`, computer.CodeBadRequest},
		{"click", `{"window_id":"w1","session":"other"}`, computer.CodeBadRequest},
		{"click", `{"window_id":"w1","delivery_mode":"foreground"}`, computer.CodeForegroundNotAllowed},
		{"launch_app", `{"launch_path":"/bin/sh"}`, computer.CodeBadRequest},
		// Security-sensitive fields are typed strictly.
		{"click", `{"window_id":"w1","scope":1}`, computer.CodeBadRequest},
		{"click", `{"window_id":"w1","delivery_mode":{"x":1}}`, computer.CodeBadRequest},
		{"click", `{"element_token":7}`, computer.CodeBadRequest},
		{"click", `{"capture_id":true}`, computer.CodeBadRequest},
		{"launch_app", `{"app_id":["com.ok"]}`, computer.CodeBadRequest},
		{"click", `{"window_id":1.5}`, computer.CodeBadRequest},
		{"click", `{"window_id":0}`, computer.CodeBadRequest},
		{"click", `{"window_id":-3}`, computer.CodeBadRequest},
		{"click", `{"window_id":true}`, computer.CodeBadRequest},
		{"click", `{"window_id":{"id":1}}`, computer.CodeBadRequest},
		{"click", `{"window_id":[1]}`, computer.CodeBadRequest},
		{"click", `{"window_id":""}`, computer.CodeBadRequest},
		// One selector only, and never a caller's pid or second target.
		{"click", `{"element_token":"s1:e1","window_id":"w2"}`, computer.CodeBadRequest},
		{"click", `{"element_token":"s1:e1","capture_id":"c1"}`, computer.CodeBadRequest},
		{"click", `{"capture_id":"c1","window_id":"w1"}`, computer.CodeBadRequest},
		{"click", `{"window_id":"w1","pid":11}`, computer.CodeBadRequest},
		{"click", `{"window_id":"w1","target":"other"}`, computer.CodeBadRequest},
		{"click", `{"window_id":"w1","debug_image_out":"/tmp/x"}`, computer.CodeBadRequest},
		{"zoom", `{"window_id":"w1","capture_id":"c1","x1":0,"y1":0,"x2":1,"y2":1}`, computer.CodeBadRequest},
	}
	for _, c := range cases {
		_, err := call(e, alice, c.tool, c.args)
		wantCode(t, err, c.code)
	}
	if n := e.d.n.Load(); n != 0 {
		t.Fatalf("%d dispatches for refused calls", n)
	}
}

// TestWindowIDIsCanonicalAndZoomTakesItsBox: an integer window id from
// cua-driver reaches the binder and the driver as the same string, and zoom's
// crop box is an accepted argument.
func TestWindowIDIsCanonicalAndZoomTakesItsBox(t *testing.T) {
	e := newEnv(t, nil)
	e.d.result["list_windows"] = `{"windows":[{"window_id":"42","app_id":"com.ok","pid":10}]}`
	e.enable(t, computer.AppPolicyAllowlist, "com.ok")
	if _, err := call(e, alice, "list_apps", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, alice, "list_windows", `{}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, alice, "zoom", `{"window_id":42,"x1":0,"y1":0,"x2":10,"y2":10}`); err != nil {
		t.Fatal(err)
	}
	e.d.mu.Lock()
	last := e.d.calls[len(e.d.calls)-1]
	e.d.mu.Unlock()
	if string(last.Args["window_id"]) != `"42"` || string(last.Args["x2"]) != "10" {
		t.Fatalf("zoom reached the driver as %s", last.Args)
	}
}

func TestGrantExpiry(t *testing.T) {
	e := newEnv(t, nil)
	exp := e.c.now().Add(time.Minute)
	if err := e.b.UpdateSettings(computer.Settings{Enabled: true, AppPolicyMode: computer.AppPolicyAllApps, GrantExpiresAt: &exp}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, alice, "list_apps", `{}`); err != nil {
		t.Fatal(err)
	}
	e.c.add(time.Minute)
	_, err := call(e, alice, "click", `{"window_id":"w1"}`)
	wantCode(t, err, computer.CodeGrantExpired)
	if e.d.n.Load() != 1 {
		t.Fatal("expired grant dispatched")
	}
}

func TestSessionIsInjected(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	r, err := call(e, alice, "click", `{"window_id":"w1","x":1,"y":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.d.calls[0].Session; got != "clawdline-session-alice-1" || r.LockEpoch != 1 {
		t.Fatalf("session %q epoch %d", got, r.LockEpoch)
	}
}

func TestAllowlistFiltersAndBinds(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllowlist, "com.ok", "com.ghost")
	r, err := call(e, alice, "list_apps", `{}`)
	if err != nil || strings.Contains(string(r.Result), "com.no") || !strings.Contains(string(r.Result), "com.ok") {
		t.Fatalf("apps %s %v", r.Result, err)
	}
	r, err = call(e, alice, "list_windows", `{}`)
	if err != nil || strings.Contains(string(r.Result), "w2") {
		t.Fatalf("windows %s %v", r.Result, err)
	}
	before := e.d.n.Load()
	for _, c := range []struct {
		tool, args string
		code       computer.RefusalCode
	}{
		{"get_desktop_state", `{}`, computer.CodeAppNotAllowed},
		{"click", `{"scope":"desktop","x":1,"y":1}`, computer.CodeAppNotAllowed},
		{"press_key", `{"key":"a"}`, computer.CodeAppNotAllowed},
		{"click", `{"window_id":"w2"}`, computer.CodeTargetStale},
		{"click", `{"element_token":"zz:1"}`, computer.CodeTargetStale},
		{"launch_app", `{"app_id":"com.no"}`, computer.CodeAppNotAllowed},
		{"launch_app", `{"app_id":"com.ghost"}`, computer.CodeTargetUnverified},
	} {
		_, err := call(e, alice, c.tool, c.args)
		wantCode(t, err, c.code)
	}
	if e.d.n.Load() != before {
		t.Fatal("refused targets dispatched")
	}
	if _, err := call(e, alice, "get_window_state", `{"window_id":"w1"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, alice, "click", `{"element_token":"s1:3"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(e, alice, "launch_app", `{"app_id":"com.ok"}`); err != nil {
		t.Fatal(err)
	}
	_, err = call(e, alice, "launch_app", `{"app_id":"com.ok","delivery_mode":"foreground"}`)
	wantCode(t, err, computer.CodeForegroundNotAllowed)
	// Desktop scope on agent input also requires AllowForeground in all_apps mode.
	e.enable(t, computer.AppPolicyAllApps)
	_, err = call(e, alice, "click", `{"scope":"desktop","x":10,"y":10}`)
	wantCode(t, err, computer.CodeForegroundNotAllowed)
	// Removing the app while the lock is held refuses the bound window.
	e.enable(t, computer.AppPolicyAllowlist, "com.other")
	_, err = call(e, alice, "click", `{"window_id":"w1"}`)
	wantCode(t, err, computer.CodeAppNotAllowed)
}

func TestBotIntersectionAndOwnList(t *testing.T) {
	e := newEnv(t, nil)
	e.bot = computer.BotPolicy{Enabled: true, AllowedApps: []string{"com.no"}}
	e.enable(t, computer.AppPolicyAllowlist, "com.ok")
	r, err := call(e, bot, "list_apps", `{}`)
	if err != nil || strings.Contains(string(r.Result), "com.") {
		t.Fatalf("intersection should be empty: %s %v", r.Result, err)
	}
	e.enable(t, computer.AppPolicyAllApps)
	r, err = call(e, bot, "list_apps", `{}`)
	if err != nil || strings.Contains(string(r.Result), "com.ok") || !strings.Contains(string(r.Result), "com.no") {
		t.Fatalf("own list: %s %v", r.Result, err)
	}
	_, err = call(e, bot, "get_desktop_state", `{}`)
	wantCode(t, err, computer.CodeAppNotAllowed)
	e.bot.Enabled = false
	_, err = call(e, bot, "list_apps", `{}`)
	wantCode(t, err, computer.CodeDisabled)
}

func TestUnverifiedPixelPlatform(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Platform.BackgroundPixelVerified = false })
	e.enable(t, computer.AppPolicyAllowlist, "com.ok")
	if _, err := call(e, alice, "list_windows", `{}`); err != nil {
		t.Fatal(err)
	}
	n := e.d.n.Load()
	_, err := call(e, alice, "click", `{"window_id":"w1","x":5,"y":5}`)
	wantCode(t, err, computer.CodeTargetUnverified)
	_, err = call(e, alice, "drag", `{"window_id":"w1","from_x":1,"from_y":1,"to_x":2,"to_y":2}`)
	wantCode(t, err, computer.CodeTargetUnverified)
	if e.d.n.Load() != n {
		t.Fatal("pixel action dispatched on an unverified platform")
	}
	if _, err := e.b.Call(context.Background(), alice, "press_key", []byte(`{"window_id":"w1","key":"a"}`)); err != nil {
		t.Fatal(err)
	}
}
