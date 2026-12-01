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
	}
	for _, c := range cases {
		_, err := call(e, alice, c.tool, c.args)
		wantCode(t, err, c.code)
	}
	if n := e.d.n.Load(); n != 0 {
		t.Fatalf("%d dispatches for refused calls", n)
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
