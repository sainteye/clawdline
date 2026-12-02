package computerbridge

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// lastAudit is the newest row for op; Audit lists newest first.
func lastAudit(t *testing.T, e *env, actor *computer.Actor, op string) AuditRow {
	t.Helper()
	for _, r := range e.b.Audit(actor, 0) {
		if r.Op == op {
			return r
		}
	}
	t.Fatalf("no %s audit row", op)
	return AuditRow{}
}

// A watching panel's snapshot must not invalidate the controlling panel's.
func TestWatchingPanelKeepsControllersSnapshot(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	ctx := context.Background()
	h, err := e.b.TakeOver("devA", "panelA")
	if err != nil {
		t.Fatal(err)
	}
	_, epA, err := e.b.PersonSnapshot(ctx, "devA", "panelA")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.b.PersonSnapshot(ctx, "devB", "panelB"); err != nil {
		t.Fatal(err)
	}
	if err := e.b.PersonInput(ctx, "devA", "panelA", h.ControlEpoch, epA, "click", json.RawMessage(`{"x":1,"y":1}`)); err != nil {
		t.Fatalf("controller's input after a watcher looked: %v", err)
	}
	// The controller's own newer snapshot still supersedes its older one.
	_, epA2, err := e.b.PersonSnapshot(ctx, "devA", "panelA")
	if err != nil || epA2 == epA {
		t.Fatal(err)
	}
	wantCode(t, e.b.PersonInput(ctx, "devA", "panelA", h.ControlEpoch, epA, "click", json.RawMessage(`{"x":1,"y":1}`)), computer.CodeTargetStale)
}

// A snapshot taken just before taking over stays the panel's aim.
func TestTakeoverKeepsThePanelsOwnSnapshot(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	ctx := context.Background()
	_, ep, err := e.b.PersonSnapshot(ctx, "devA", "panelA")
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.b.TakeOver("devA", "panelA")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.b.PersonInput(ctx, "devA", "panelA", h.ControlEpoch, ep, "click", json.RawMessage(`{"x":1,"y":1}`)); err != nil {
		t.Fatal(err)
	}
	wantCode(t, e.b.PersonInput(ctx, "devA", "panelA", h.ControlEpoch, 0, "click", json.RawMessage(`{"x":1,"y":1}`)), computer.CodeTargetStale)
}

// An action the driver already ran is completed even when Stop, EndTurn or
// Release arrives while it runs.
func TestStopMidCallKeepsExecutedActionCompleted(t *testing.T) {
	for _, interrupt := range []string{"stop", "end_turn", "release"} {
		t.Run(interrupt, func(t *testing.T) {
			for _, tool := range []struct{ name, args string }{
				{"click", `{"window_id":"w1","x":1,"y":1}`},
				{"list_windows", `{}`},
			} {
				e := newEnv(t, nil)
				e.enable(t, computer.AppPolicyAllApps)
				lock, err := call(e, alice, "list_apps", `{}`)
				if err != nil {
					t.Fatal(err)
				}
				e.d.mu.Lock()
				e.d.block, e.d.started = make(chan struct{}), make(chan struct{}, 1)
				block, started := e.d.block, e.d.started
				e.d.mu.Unlock()
				done := make(chan error, 1)
				go func() { _, err := call(e, alice, tool.name, tool.args); done <- err }()
				<-started
				switch interrupt {
				case "stop":
					_ = e.b.Stop()
				case "end_turn":
					e.b.EndTurn(alice)
				case "release":
					_ = e.b.Release(alice, lock.LockEpoch)
				}
				close(block)
				if err := <-done; err != nil {
					t.Fatalf("%s: executed action refused: %v", tool.name, err)
				}
				if row := lastAudit(t, e, &alice, tool.name); row.Outcome != "completed" {
					t.Fatalf("%s audit %+v", tool.name, row)
				}
				if tool.name == "list_windows" && len(e.b.targets.windows) != 0 {
					t.Fatal("a listing from the ended turn registered targets in the next one")
				}
			}
		})
	}
}

// A call whose caller gave up before it was sent never quarantines.
func TestCancelledBeforeSendDoesNotQuarantine(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	ctx, cancel := context.WithCancel(context.Background())
	gate := func() error { cancel(); return nil }
	_, err := e.b.dispatch(ctx, e.b.controlEpoch, computer.CallRequest{Tool: "click", Args: map[string]json.RawMessage{}}, gate)
	wantCode(t, err, computer.CodeTimeout)
	if e.d.n.Load() != 0 || e.d.killed.Load() != 0 || e.b.quarantined {
		t.Fatalf("sent=%d killed=%d quarantined=%v", e.d.n.Load(), e.d.killed.Load(), e.b.quarantined)
	}
}

// A typed driver refusal (nothing delivered, or the driver's own error) is
// audited as refused, not unknown, and does not quarantine.
func TestKnownDriverRefusalIsRefusedNotUnknown(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	r := computer.Refuse(computer.CodeDriverUnavailable, "the driver reported an error")
	e.d.fail = r
	_, err := call(e, alice, "click", `{"window_id":"w1"}`)
	wantCode(t, err, computer.CodeDriverUnavailable)
	if row := lastAudit(t, e, &alice, "click"); row.Outcome != "refused" {
		t.Fatalf("audit %+v", row)
	}
	if e.b.quarantined || e.d.killed.Load() != 0 {
		t.Fatal("a known refusal quarantined the driver")
	}
}

// The bound window's process reaches the driver for element_token and
// window_id targets, with or without an allowlist.
func TestBoundPIDReachesTheDriver(t *testing.T) {
	for _, mode := range []computer.AppPolicyMode{computer.AppPolicyAllApps, computer.AppPolicyAllowlist} {
		e := newEnv(t, nil)
		e.enable(t, mode, "com.ok")
		for _, c := range []struct{ tool, args string }{
			{"list_windows", `{}`},
			{"get_window_state", `{"window_id":"w1"}`},
			{"double_click", `{"element_token":"s1:3"}`},
			{"set_value", `{"window_id":"w1","value":"x"}`},
		} {
			if _, err := call(e, alice, c.tool, c.args); err != nil {
				t.Fatalf("%s %s: %v", mode, c.tool, err)
			}
		}
		e.d.mu.Lock()
		calls := append([]computer.CallRequest(nil), e.d.calls...)
		e.d.mu.Unlock()
		for _, c := range calls[1:] {
			if c.PID != 10 {
				t.Fatalf("%s %s pid %d", mode, c.Tool, c.PID)
			}
		}
	}
}

// Fields cua-driver's schema rejects are refused here, before dispatch.
func TestFieldsMatchTheDriverSchema(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	for _, c := range []struct{ tool, args string }{
		{"list_windows", `{"app_id":"com.ok"}`},
		{"get_window_state", `{"window_id":"w1","delivery_mode":"background"}`},
		{"scroll", `{"window_id":"w1","dx":1}`},
		{"set_value", `{"window_id":"w1","delivery_mode":"background","value":"x"}`},
		{"double_click", `{"capture_id":"c1"}`},
	} {
		_, err := call(e, alice, c.tool, c.args)
		wantCode(t, err, computer.CodeBadRequest)
	}
}

// The person's stop and resume are the person's; a Session's stop is its own.
func TestStopAndResumeNameWhoDidIt(t *testing.T) {
	e := newEnv(t, nil)
	e.enable(t, computer.AppPolicyAllApps)
	if err := e.b.StopBy(&alice); err != nil {
		t.Fatal(err)
	}
	if row := lastAudit(t, e, &alice, "stop"); row.Person || row.ActorID != "alice" {
		t.Fatalf("session stop %+v", row)
	}
	e.c.add(time.Second)
	if err := e.b.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := e.b.Stop(); err != nil {
		t.Fatal(err)
	}
	var stop, resume bool
	for _, r := range e.b.Audit(nil, 0) {
		stop = stop || (r.Op == "stop" && r.Person && r.ActorID == "")
		resume = resume || (r.Op == "resume" && r.Person)
	}
	if !stop || !resume {
		t.Fatalf("person rows missing: stop=%v resume=%v", stop, resume)
	}
}
