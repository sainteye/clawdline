package computerbridge

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

func TestScreenLockedRefusesBeforeApprovalAndDriver(t *testing.T) {
	var locked atomic.Bool
	locked.Store(true)
	e := newEnv(t, func(o *Options) {
		o.RequireApproval = true
		o.ScreenLocked = locked.Load
	})
	e.enable(t, computer.AppPolicyAllApps)

	_, err := call(e, alice, computer.ToolListApps, `{}`)
	wantCode(t, err, computer.CodeScreenLocked)
	if e.d.n.Load() != 0 {
		t.Fatalf("driver called %d times while locked", e.d.n.Load())
	}
	st := e.b.Status()
	if st.PendingApproval != nil {
		t.Fatalf("expected no pending approval while locked, got %+v", st.PendingApproval)
	}
	if st.Holder != nil {
		t.Fatalf("expected no holder while locked, got %+v", st.Holder)
	}
	auditHas(t, e, computer.ToolListApps, "refused", computer.CodeScreenLocked)

	// Unlocking immediately allows the call once approved.
	locked.Store(false)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); err != nil {
		t.Fatal(err)
	}
	if out := outcome(t, ch); out.err != nil {
		t.Fatalf("unlocked call failed: %v", out.err)
	}
	if e.d.n.Load() != 1 {
		t.Fatalf("driver calls = %d, want 1", e.d.n.Load())
	}

	// Re-locking mid-session refuses the next call without reaching the driver.
	locked.Store(true)
	_, err = call(e, alice, computer.ToolListWindows, `{}`)
	wantCode(t, err, computer.CodeScreenLocked)
	if e.d.n.Load() != 1 {
		t.Fatalf("driver called after re-lock: %d", e.d.n.Load())
	}
}

func TestScreenLockedRefusesPersonSnapshotAndInput(t *testing.T) {
	var locked atomic.Bool
	e := newEnv(t, func(o *Options) {
		o.ScreenLocked = locked.Load
	})
	e.enable(t, computer.AppPolicyAllApps)

	h, err := e.b.TakeOver("dev1", "panel1")
	if err != nil {
		t.Fatal(err)
	}
	_, snapEpoch, err := e.b.PersonSnapshot(context.Background(), "dev1", "panel1")
	if err != nil {
		t.Fatal(err)
	}

	locked.Store(true)
	_, _, err = e.b.PersonSnapshot(context.Background(), "dev1", "panel1")
	wantCode(t, err, computer.CodeScreenLocked)

	err = e.b.PersonInput(context.Background(), "dev1", "panel1", h.ControlEpoch, snapEpoch, computer.ToolPressKey, json.RawMessage(`{"scope":"desktop","key":"return"}`))
	wantCode(t, err, computer.CodeScreenLocked)
	auditHas(t, e, computer.ToolPressKey, "refused", computer.CodeScreenLocked)
}
