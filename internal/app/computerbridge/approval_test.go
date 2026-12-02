package computerbridge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

func newApprovalEnv(t *testing.T, wait time.Duration) *env {
	t.Helper()
	e := newEnv(t, func(o *Options) {
		o.RequireApproval = true
		o.ApprovalWait = wait
	})
	e.enable(t, computer.AppPolicyAllApps)
	return e
}

type callOutcome struct {
	res Result
	err error
}

func goCall(e *env, ctx context.Context, a computer.Actor, tool string) chan callOutcome {
	ch := make(chan callOutcome, 1)
	go func() {
		res, err := e.b.Call(ctx, a, tool, json.RawMessage(`{}`))
		ch <- callOutcome{res, err}
	}()
	return ch
}

// pendingOf waits until the bridge shows a pending request.
func pendingOf(t *testing.T, e *env) computer.ApprovalRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := e.b.Status().PendingApproval; p != nil {
			return *p
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no approval request became pending")
	return computer.ApprovalRequest{}
}

func outcome(t *testing.T, ch chan callOutcome) callOutcome {
	t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(3 * time.Second):
		t.Fatal("the call never returned")
		return callOutcome{}
	}
}

func auditHas(t *testing.T, e *env, op, outcome string, code computer.RefusalCode) {
	t.Helper()
	for _, r := range e.b.Audit(nil, MaxAuditPageRows) {
		if r.Op == op && r.Outcome == outcome && r.RefusalCode == code {
			return
		}
	}
	t.Fatalf("no audit row %s/%s/%s", op, outcome, code)
}

func TestApprovalOnceLetsTheHolderActUntilItsLockEnds(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	if p.ActorID != "alice" || p.ActorName != "Alice Session" || p.Tool != computer.ToolListApps || !p.ExpiresAt.After(p.CreatedAt) {
		t.Fatalf("pending request = %+v", p)
	}
	if e.d.n.Load() != 0 {
		t.Fatal("the driver ran before approval")
	}
	st := e.b.Status()
	if st.Dispatched != 0 || st.Holder == nil {
		t.Fatalf("waiting for approval counted as in flight or dropped the holder: %+v", st)
	}
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); err != nil {
		t.Fatal(err)
	}
	o := outcome(t, ch)
	if o.err != nil {
		t.Fatal(o.err)
	}
	if _, err := call(e, alice, computer.ToolListApps, `{}`); err != nil {
		t.Fatalf("the approved holder had to ask again: %v", err)
	}
	if e.b.Status().PendingApproval != nil {
		t.Fatal("a request stayed pending after approval")
	}
	auditHas(t, e, "approve", "ok", "")
	// A new lock epoch asks again.
	if err := e.b.Release(alice, o.res.LockEpoch); err != nil {
		t.Fatal(err)
	}
	ch = goCall(e, context.Background(), alice, computer.ToolListApps)
	p2 := pendingOf(t, e)
	if p2.ID == p.ID {
		t.Fatal("a new lock reused the old request")
	}
	if _, err := e.b.DecideApproval(p2.ID, computer.ApproveOnce); err != nil {
		t.Fatal(err)
	}
	if o := outcome(t, ch); o.err != nil {
		t.Fatal(o.err)
	}
}

func TestApprovalFifteenMinutesCoversOtherAgentsUntilItEnds(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	until, err := e.b.DecideApproval(p.ID, computer.ApproveFifteenMinutes)
	if err != nil {
		t.Fatal(err)
	}
	if until == nil || !until.Equal(e.c.now().Add(15*time.Minute)) {
		t.Fatalf("approved until = %v", until)
	}
	o := outcome(t, ch)
	if o.err != nil {
		t.Fatal(o.err)
	}
	if st := e.b.Status(); st.ApprovedUntil == nil || !st.ApprovedUntil.Equal(*until) {
		t.Fatalf("status approved_until = %v", st.ApprovedUntil)
	}
	e.b.EndTurn(alice)
	if _, err := call(e, bob, computer.ToolListApps, `{}`); err != nil {
		t.Fatalf("another agent inside the window had to ask: %v", err)
	}
	e.b.EndTurn(bob)
	e.c.add(15*time.Minute + time.Second)
	if e.b.Status().ApprovedUntil != nil {
		t.Fatal("the window outlived itself in status")
	}
	ch = goCall(e, context.Background(), bob, computer.ToolListApps)
	p = pendingOf(t, e)
	if _, err := e.b.DecideApproval(p.ID, computer.ApprovalDeny); err != nil {
		t.Fatal(err)
	}
	wantCode(t, outcome(t, ch).err, computer.CodeApprovalDenied)
}

func TestApprovalDenyRefusesReleasesAndNeverCallsTheDriver(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	if _, err := e.b.DecideApproval(p.ID, computer.ApprovalDeny); err != nil {
		t.Fatal(err)
	}
	wantCode(t, outcome(t, ch).err, computer.CodeApprovalDenied)
	st := e.b.Status()
	if st.Holder != nil || st.Quarantined || e.d.n.Load() != 0 {
		t.Fatalf("after a denial: holder %v quarantined %v driver calls %d", st.Holder, st.Quarantined, e.d.n.Load())
	}
	auditHas(t, e, "deny", "refused", computer.CodeApprovalDenied)
	auditHas(t, e, computer.ToolListApps, "refused", computer.CodeApprovalDenied)
	// Bob can take the lock at once.
	ch = goCall(e, context.Background(), bob, computer.ToolListApps)
	p = pendingOf(t, e)
	if p.ActorID != "bob" {
		t.Fatalf("pending = %+v", p)
	}
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); err != nil {
		t.Fatal(err)
	}
	if o := outcome(t, ch); o.err != nil {
		t.Fatal(o.err)
	}
}

func TestApprovalTimeoutReleasesWithoutQuarantine(t *testing.T) {
	e := newApprovalEnv(t, 60*time.Millisecond)
	_, err := call(e, alice, computer.ToolListApps, `{}`)
	wantCode(t, err, computer.CodeApprovalTimeout)
	st := e.b.Status()
	if st.Holder != nil || st.Quarantined || st.PendingApproval != nil || e.d.n.Load() != 0 {
		t.Fatalf("after a timeout: %+v, driver calls %d", st, e.d.n.Load())
	}
	auditHas(t, e, computer.ToolListApps, "refused", computer.CodeApprovalTimeout)
}

func TestApprovalWaitDoesNotLetTheHolderLapse(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	e.c.add(time.Hour) // far past the holder lapse
	bobCh := goCall(e, context.Background(), bob, computer.ToolListApps)
	wantCode(t, outcome(t, bobCh).err, computer.CodeBusy)
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); err != nil {
		t.Fatal(err)
	}
	if o := outcome(t, ch); o.err != nil {
		t.Fatal(o.err)
	}
}

func TestApprovalStopWhileWaitingRefusesAndClearsTheWindow(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	if err := e.b.Stop(); err != nil {
		t.Fatal(err)
	}
	wantCode(t, outcome(t, ch).err, computer.CodeStopped)
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); computer.CodeOf(err) != computer.CodeTargetStale {
		t.Fatalf("a stopped request was still approvable: %v", err)
	}
	if e.d.n.Load() != 0 {
		t.Fatal("the driver ran")
	}
}

func TestApprovalDisableClearsTheWindowThePendingRequestAndThePicture(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	e.d.mu.Lock()
	e.d.result[computer.ToolGetDesktopState] = `{}`
	e.d.mu.Unlock()
	img := &imageDriver{fakeDriver: e.d}
	e.b.opts.Driver = img
	ch := goCall(e, context.Background(), alice, computer.ToolGetDesktopState)
	p := pendingOf(t, e)
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveFifteenMinutes); err != nil {
		t.Fatal(err)
	}
	if o := outcome(t, ch); o.err != nil {
		t.Fatal(o.err)
	}
	if _, ok := e.b.LastView(); !ok {
		t.Fatal("no picture was kept")
	}
	e.b.EndTurn(alice)
	if err := e.b.UpdateSettings(computer.Settings{Enabled: false, AppPolicyMode: computer.AppPolicyAllApps, AllowedApps: []string{}}); err != nil {
		t.Fatal(err)
	}
	st := e.b.Status()
	if st.ApprovedUntil != nil || st.LastView != nil {
		t.Fatalf("turning control off kept the window or picture: %+v", st)
	}
	if _, ok := e.b.LastView(); ok {
		t.Fatal("the picture outlived turning control off")
	}
	e.enable(t, computer.AppPolicyAllApps)
	ch = goCall(e, context.Background(), bob, computer.ToolListApps)
	pendingOf(t, e)
	if err := e.b.UpdateSettings(computer.Settings{Enabled: false, AppPolicyMode: computer.AppPolicyAllApps, AllowedApps: []string{}}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, outcome(t, ch).err, computer.CodeDisabled)
}

func TestApprovalStaleOrUnknownIDsAndBadDecisions(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	if _, err := e.b.DecideApproval("nope", computer.ApproveOnce); computer.CodeOf(err) != computer.CodeTargetStale {
		t.Fatalf("no pending request: %v", err)
	}
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	p := pendingOf(t, e)
	if _, err := e.b.DecideApproval("other", computer.ApproveOnce); computer.CodeOf(err) != computer.CodeTargetStale {
		t.Fatalf("wrong id: %v", err)
	}
	if _, err := e.b.DecideApproval(p.ID, "forever"); computer.CodeOf(err) != computer.CodeBadRequest {
		t.Fatalf("bad decision: %v", err)
	}
	if e.b.Status().PendingApproval == nil {
		t.Fatal("a refused answer consumed the request")
	}
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); err != nil {
		t.Fatal(err)
	}
	if o := outcome(t, ch); o.err != nil {
		t.Fatal(o.err)
	}
	if _, err := e.b.DecideApproval(p.ID, computer.ApproveOnce); computer.CodeOf(err) != computer.CodeTargetStale {
		t.Fatalf("an answered request answered again: %v", err)
	}
}

func TestApprovalCancelledCallerReleasesAndClearsTheRequest(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	ch := goCall(e, ctx, alice, computer.ToolListApps)
	pendingOf(t, e)
	cancel()
	wantCode(t, outcome(t, ch).err, computer.CodeTimeout)
	st := e.b.Status()
	if st.PendingApproval != nil || st.Holder != nil || st.Quarantined || e.d.n.Load() != 0 {
		t.Fatalf("after cancellation: %+v", st)
	}
}

func TestStatusAndStopAnswerWhileApprovalWaits(t *testing.T) {
	e := newApprovalEnv(t, 2*time.Second)
	ch := goCall(e, context.Background(), alice, computer.ToolListApps)
	pendingOf(t, e)
	done := make(chan struct{})
	go func() {
		_ = e.b.Status()
		_, _ = e.b.LastView()
		_ = e.b.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("status or stop blocked behind the approval wait")
	}
	wantCode(t, outcome(t, ch).err, computer.CodeStopped)
}

// imageDriver answers get_desktop_state with a small JPEG-looking picture.
type imageDriver struct{ *fakeDriver }

func (d *imageDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	resp, err := d.fakeDriver.Call(ctx, req)
	if err == nil && req.Tool == computer.ToolGetDesktopState {
		resp.Image, resp.Width, resp.Height = []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2}, 40, 30
	}
	return resp, err
}

func TestLastViewKeepsTheNewestPictureUntilStop(t *testing.T) {
	e := newEnv(t, nil)
	e.b.opts.Driver = &imageDriver{fakeDriver: e.d}
	e.enable(t, computer.AppPolicyAllApps)
	if _, ok := e.b.LastView(); ok {
		t.Fatal("a picture before any capture")
	}
	for i := 1; i <= 2; i++ {
		if _, err := call(e, alice, computer.ToolGetDesktopState, `{}`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := call(e, alice, computer.ToolListApps, `{}`); err != nil {
		t.Fatal(err)
	}
	v, ok := e.b.LastView()
	if !ok || v.Seq != 2 || v.Width != 40 || v.Height != 30 || v.Op != computer.ToolGetDesktopState ||
		v.ActorName != "Alice Session" || v.MediaType != "image/jpeg" || len(v.Image) != 6 {
		t.Fatalf("last view = %+v", v)
	}
	v.Image[0] = 0
	if again, _ := e.b.LastView(); again.Image[0] != 0xFF {
		t.Fatal("LastView handed out its own buffer")
	}
	meta := e.b.Status().LastView
	if meta == nil || meta.Seq != 2 || meta.Width != 40 {
		t.Fatalf("status last_view = %+v", meta)
	}
	raw, _ := json.Marshal(e.b.Status())
	if strings.Contains(string(raw), "image") {
		t.Fatalf("status carries the picture: %s", raw)
	}
	if err := e.b.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.b.LastView(); ok {
		t.Fatal("the picture outlived the stop")
	}
}
