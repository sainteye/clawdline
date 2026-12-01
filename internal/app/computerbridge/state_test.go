package computerbridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

func TestStopHoldsWhenDiskFails(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	e.fs.set(true, true)
	if err := e.b.Stop(); computer.CodeOf(err) != computer.CodeStateWriteFailed {
		t.Fatalf("stop error %v", err)
	}
	_, err := call(e, alice, "list_apps", `{}`)
	wantCode(t, err, computer.CodeStopped)
	// A loosening that cannot be saved does not take effect.
	if err := e.b.UpdateSettings(computer.Settings{Enabled: true, AppPolicyMode: computer.AppPolicyAllApps}); err == nil {
		t.Fatal("unsaved enable reported success")
	}
	if !e.b.Settings().Stopped {
		t.Fatal("unsaved enable lifted the stop")
	}
}

func TestStopPersistsAcrossRestart(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	if err := e.b.Stop(); err != nil {
		t.Fatal(err)
	}
	b2 := New(Options{StateDir: e.dir, Driver: e.d})
	if !b2.Settings().Stopped {
		t.Fatal("stop did not survive restart")
	}
	info, err := os.Stat(filepath.Join(e.dir, settingsFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode %v %v", info, err)
	}
}

func TestCorruptSettingsFailClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(`{"enabled":true,`), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{StateDir: dir, Driver: newDriver()})
	s := b.Status()
	if !s.StateError || s.Settings.Enabled || !s.Settings.Stopped {
		t.Fatalf("corrupt settings did not fail closed: %+v", s)
	}
	_, err := b.Call(context.Background(), alice, "list_apps", nil)
	wantCode(t, err, computer.CodeStopped)
}

func TestAuditFailureRefusesWritesButNotStop(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	e.fs.set(false, true)
	_, _ = call(e, alice, "list_apps", `{}`)
	_, err := call(e, alice, "click", `{"window_id":"w1"}`)
	wantCode(t, err, computer.CodeAuditUnavailable)
	if e.d.n.Load() != 1 {
		t.Fatal("write dispatched with a broken audit")
	}
}

func TestPrivateInputAudit(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	secret := "hunter2-plaintext"
	for _, c := range []struct{ tool, args string }{
		{"type_text", `{"window_id":"w1","text":"` + secret + `"}`},
		{"set_value", `{"element_token":"s:1","value":"` + secret + `"}`},
		{"press_key", `{"window_id":"w1","key":"` + secret + `"}`},
		{"hotkey", `{"window_id":"w1","keys":["` + secret + `"]}`},
	} {
		if _, err := call(e, alice, c.tool, c.args); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := call(e, bob, "list_apps", `{}`); err == nil {
		t.Fatal("bob should wait for alice") // alice holds the lock
	}
	path := filepath.Join(e.dir, auditFile)
	if body := readFile(t, path); strings.Contains(body, "hunter2") {
		t.Fatal("plaintext in the audit file")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("audit mode %v", info.Mode())
	}
	rows := e.b.Audit(&bob, 0)
	for _, r := range rows {
		if r.ActorID != "bob" {
			t.Fatalf("bob saw %+v", r)
		}
	}
	if all := e.b.Audit(nil, 0); len(all) <= len(rows) || e.b.Audit(&alice, 0)[0].TextLength == 0 {
		t.Fatal("person audit or text length missing")
	}
}

func TestPersonCanWatchWhileAgentHoldsLock(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	agent, err := call(e, alice, "get_desktop_state", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var previous uint64
	for range 2 {
		_, epoch, err := e.b.PersonSnapshot(ctx, "viewer", "watch")
		if err != nil || epoch <= previous {
			t.Fatalf("watch epoch = %d after %d, err = %v", epoch, previous, err)
		}
		previous = epoch
	}
	wantCode(t, e.b.PersonInput(ctx, "viewer", "watch", e.b.Status().ControlEpoch, previous, "click", []byte(`{"x":1,"y":1}`)), computer.CodeEpochMismatch)
	if status := e.b.Status(); status.Human != nil || status.Holder == nil || !status.Holder.Same(alice) {
		t.Fatalf("watching changed the holder: %+v", status)
	}
	next, err := call(e, alice, "get_desktop_state", `{}`)
	if err != nil || next.LockEpoch != agent.LockEpoch {
		t.Fatalf("agent's next capture = %+v, err = %v", next, err)
	}
	if err := e.b.Stop(); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.b.PersonSnapshot(ctx, "viewer", "watch")
	wantCode(t, err, computer.CodeStopped)
}

func TestTakeoverPausesCapturesButNotMetadata(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	if _, err := e.b.TakeOver("dev", "panel"); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"get_window_state", "get_desktop_state", "zoom", "click"} {
		_, err := call(e, alice, tool, `{}`)
		wantCode(t, err, computer.CodePersonControlling)
	}
	if _, err := call(e, alice, "list_windows", `{}`); err != nil {
		t.Fatal(err)
	}
	_, se, err := e.b.PersonSnapshot(context.Background(), "dev", "panel")
	if err != nil {
		t.Fatal(err)
	}
	h := e.b.Status().Human
	wantCode(t, e.b.PersonInput(context.Background(), "dev", "panel", 0, se, "click", []byte(`{"x":1,"y":1}`)), computer.CodeEpochMismatch)
	wantCode(t, e.b.PersonInput(context.Background(), "dev", "panel", h.ControlEpoch, se+1, "click", []byte(`{"x":1,"y":1}`)), computer.CodeTargetStale)
	if err := e.b.PersonInput(context.Background(), "dev", "panel", h.ControlEpoch, se, "type_text", []byte(`{"text":"hunter2-person"}`)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readFile(t, filepath.Join(e.dir, auditFile)), "hunter2") {
		t.Fatal("person plaintext in audit")
	}
}
