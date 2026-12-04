package computerbridge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// admitted is a call that passed every check and may be dispatched.
type admitted struct {
	lease lease
	args  map[string]json.RawMessage
	bound bound
}

const screenLockedMessage = "the screen is locked; unlock this computer first"

func (b *Bridge) screenLockedRefusal() error {
	if b.opts.ScreenLocked != nil && b.opts.ScreenLocked() {
		return computer.Refuse(computer.CodeScreenLocked, screenLockedMessage)
	}
	return nil
}

// admit runs the whole admission: catalog, gate, arguments, screen lock, lock,
// gate again after the wait, then target binding. Nothing reaches the driver
// before it succeeds.
func (b *Bridge) admit(ctx context.Context, actor computer.Actor, tool string, raw json.RawMessage) (admitted, error) {
	if !actor.Valid() {
		return admitted{}, badRequest("the caller is not a known Session or Bot")
	}
	if !computer.IsAllowed(tool) {
		return admitted{}, computer.Refuse(computer.CodeToolNotAllowed, fmt.Sprintf("%q is not a computer tool", tool))
	}
	b.mu.Lock()
	err := b.gateLocked(actor, tool)
	fg := b.settings.AllowForeground
	b.mu.Unlock()
	if err != nil {
		return admitted{}, err
	}
	args, err := parseArgs(tool, raw, fg)
	if err != nil {
		return admitted{}, err
	}
	if err := b.screenLockedRefusal(); err != nil {
		return admitted{}, err
	}
	l, acquiredNew, err := b.acquire(ctx, actor)
	if err != nil {
		return admitted{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// A refusal after the wait gives the lock back only when this call took
	// it, or when the actor may no longer hold it at all; a refused call
	// never drops a lock the actor's earlier calls are working under.
	if err := b.gateLocked(actor, tool); err != nil {
		if acquiredNew || grantRevoked(err) {
			b.releaseIfHeldLocked(l.lockEpoch)
		}
		return admitted{}, err
	}
	if _, err := parseArgs(tool, raw, b.settings.AllowForeground); err != nil {
		if acquiredNew {
			b.releaseIfHeldLocked(l.lockEpoch)
		}
		return admitted{}, err
	}
	got, err := b.bindLocked(actor, tool, args, l.lockEpoch)
	if err != nil {
		if acquiredNew {
			b.releaseIfHeldLocked(l.lockEpoch)
		}
		return admitted{}, err
	}
	l.controlEpoch = b.controlEpoch
	return admitted{lease: l, args: args, bound: got}, nil
}

// grantRevoked is a gate refusal that withdraws the actor's right to hold
// the lock at all, not merely this one call.
func grantRevoked(err error) bool {
	switch computer.CodeOf(err) {
	case computer.CodeStopped, computer.CodeDisabled, computer.CodeGrantExpired:
		return true
	}
	return false
}

func (b *Bridge) releaseIfHeldLocked(lockEpoch uint64) {
	if h := b.holder; h != nil && !h.released && h.lockEpoch == lockEpoch {
		b.releaseHolderLocked()
		b.broadcastLocked()
	}
}

// leaseHeldLocked refuses a call whose lock is no longer the current one: a
// queued call never runs under another holder's lock.
func (b *Bridge) leaseHeldLocked(lockEpoch uint64) error {
	if h := b.holder; h == nil || h.released || h.lockEpoch != lockEpoch {
		return computer.Refuse(computer.CodeEpochMismatch, "the computer lock moved while this call waited")
	}
	return nil
}

// driverSessionBytes is the longest filesystem-safe session label accepted by
// agent-desktop ("1-64 chars using letters, numbers, '-' or '_'").
const driverSessionBytes = 64

func isDriverSessionSafe(s string) bool {
	if len(s) == 0 || len(s) > driverSessionBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func sessionName(a computer.Actor, lockEpoch uint64) string {
	raw := fmt.Sprintf("clawdline-%s-%s-%d", a.Kind, a.ID, lockEpoch)
	if isDriverSessionSafe(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s", a.Kind, a.ID)))
	kind := "s"
	if a.Kind == computer.ActorBot {
		kind = "b"
	}
	return fmt.Sprintf("cl-h-%s-%x-%d", kind, sum[:16], lockEpoch)
}

func personSessionName(deviceID string) string {
	raw := "clawdline-person-" + deviceID
	if isDriverSessionSafe(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte("person\x00" + deviceID))
	return fmt.Sprintf("cl-h-p-%x", sum[:16])
}

// Result is what an agent gets back, with the lock epoch it ran under so a
// later Release can be fenced.
type Result struct {
	computer.CallResponse
	LockEpoch uint64 `json:"lock_epoch"`
}

// Call runs one agent tool call under the lock and the policy.
func (b *Bridge) Call(ctx context.Context, actor computer.Actor, tool string, raw json.RawMessage) (Result, error) {
	a, err := b.admit(ctx, actor, tool, raw)
	if err != nil {
		b.record(actor, tool, a.bound.app, raw, a.lease.lockEpoch, err)
		return Result{}, err
	}
	if err := b.awaitApproval(ctx, actor, tool, a); err != nil {
		b.record(actor, tool, a.bound.app, raw, a.lease.lockEpoch, err)
		return Result{}, err
	}
	if err := b.screenLockedRefusal(); err != nil {
		b.record(actor, tool, a.bound.app, raw, a.lease.lockEpoch, err)
		return Result{}, err
	}
	recheck := func() error {
		if err := b.leaseHeldLocked(a.lease.lockEpoch); err != nil {
			return err
		}
		return b.gateLocked(actor, tool)
	}
	req := computer.CallRequest{
		Tool:      tool,
		Args:      a.args,
		Session:   sessionName(actor, a.lease.lockEpoch),
		PID:       a.bound.pid,
		WindowID:  a.bound.window,
		LockEpoch: a.lease.lockEpoch,
	}
	resp, err := b.dispatch(ctx, a.lease.controlEpoch, req, recheck)
	if err == nil {
		resp, err = b.finish(actor, tool, a.lease.lockEpoch, a.bound, resp)
	}
	b.record(actor, tool, a.bound.app, raw, a.lease.lockEpoch, err)
	if err != nil {
		return Result{}, err
	}
	return Result{CallResponse: resp, LockEpoch: a.lease.lockEpoch}, nil
}

// finish checks the size of an answer the driver already gave and filters
// it. The action has run by now: a Stop, EndTurn or Release that arrived
// meanwhile never turns it into a refusal.
func (b *Bridge) finish(actor computer.Actor, tool string, epoch uint64, got bound, resp computer.CallResponse) (computer.CallResponse, error) {
	if len(resp.Result) > MaxResultBytes {
		return computer.CallResponse{}, computer.Refuse(computer.CodeResultTooLarge, "the driver's answer is too large")
	}
	if len(resp.Image) > MaxSnapshotBytes || resp.Width > MaxSnapshotDimension || resp.Height > MaxSnapshotDimension {
		return computer.CallResponse{}, computer.Refuse(computer.CodeResultTooLarge, "the captured picture is too large")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	res, err := b.recordLocked(actor, tool, epoch, got, resp.Result)
	if err != nil {
		return computer.CallResponse{}, err
	}
	resp.Result = res
	b.rememberViewLocked(actor, tool, got, resp)
	return resp, nil
}

// dispatch sends one request. One call is dispatched at a time; a queued
// call whose control epoch moved while it waited is cancelled. A call whose
// delivery is unknown quarantines the driver and is never retried.
func (b *Bridge) dispatch(ctx context.Context, controlEpoch uint64, req computer.CallRequest, recheck func() error) (computer.CallResponse, error) {
	if b.opts.Driver == nil {
		return computer.CallResponse{}, computer.Refuse(computer.CodeDriverMissing, "no computer driver is installed")
	}
	b.mu.Lock()
	b.queued++
	for b.inFlight > 0 {
		ch := b.changed
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			b.mu.Lock()
			b.queued--
			b.mu.Unlock()
			return computer.CallResponse{}, computer.Refuse(computer.CodeTimeout, "the caller stopped waiting")
		}
		b.mu.Lock()
	}
	b.queued--
	if err := recheck(); err != nil {
		b.mu.Unlock()
		return computer.CallResponse{}, err
	}
	if ctx.Err() != nil {
		// Nothing was sent: the driver is not quarantined.
		b.mu.Unlock()
		return computer.CallResponse{}, computer.Refuse(computer.CodeTimeout, "the caller stopped waiting before the call was sent")
	}
	if b.controlEpoch != controlEpoch {
		b.mu.Unlock()
		return computer.CallResponse{}, computer.Refuse(computer.CodeEpochMismatch, "control changed while this call waited")
	}
	b.inFlight++
	b.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, b.opts.CallTimeout)
	resp, err := b.opts.Driver.Call(cctx, req)
	timedOut := cctx.Err() != nil
	cancel()

	b.mu.Lock()
	b.inFlight--
	if b.holder != nil {
		b.holder.lastActivityAt = b.opts.Now()
	}
	var refusal *computer.RefusalError
	known := err == nil || (errors.As(err, &refusal) && !timedOut)
	if !known {
		b.quarantined = true
	}
	b.broadcastLocked()
	quarantine := b.quarantined && !known
	b.mu.Unlock()
	if known {
		return resp, err
	}
	if quarantine {
		// The generation is recorded before the kill, under mu, so a
		// ClearQuarantine racing this kill compares against the driver that
		// left the outcome unknown, never a stale zero.
		st := b.opts.Driver.Status(context.Background())
		b.mu.Lock()
		b.quarGen = st.Generation
		b.mu.Unlock()
		b.quarantineKill()
	}
	r := computer.Refuse(computer.CodeDriverUnavailable, "the driver failed; the action's outcome is unknown")
	if timedOut {
		r = computer.Refuse(computer.CodeTimeout, "the action's outcome is unknown; the driver is quarantined")
	}
	r.Detail = DetailDeliveryUnknown
	return computer.CallResponse{}, r
}

// ClearQuarantine admits writes again once the driver that left an outcome
// unknown is proven stopped or replaced.
func (b *Bridge) ClearQuarantine(ctx context.Context) error {
	if b.opts.Driver == nil {
		return computer.Refuse(computer.CodeDriverMissing, "no computer driver is installed")
	}
	b.mu.Lock()
	quarantined, gen := b.quarantined, b.quarGen
	b.mu.Unlock()
	if !quarantined {
		return nil
	}
	st := b.opts.Driver.Status(ctx)
	if st.State == computer.DriverRunning && st.Generation == gen {
		// The kill that followed the unknown outcome may have lost a race
		// or failed; try it once more before refusing.
		b.quarantineKill()
		st = b.opts.Driver.Status(ctx)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.quarantined {
		return nil
	}
	if st.State == computer.DriverRunning && st.Generation == b.quarGen {
		return computer.Refuse(computer.CodeDriverQuarantined, "the quarantined driver is still running; restart it first")
	}
	b.quarantined = false
	b.advanceControlLocked()
	return nil
}

func (b *Bridge) quarantineKill() {
	kctx, kcancel := context.WithTimeout(context.Background(), b.opts.CallTimeout)
	defer kcancel()
	_ = b.opts.Driver.QuarantineKill(kctx)
}

// outcomeOf classifies an error for the audit: an action whose delivery is
// unknown is "unknown", any other error "refused".
func outcomeOf(err error) (outcome string, code computer.RefusalCode) {
	if err == nil {
		return "completed", ""
	}
	var refusal *computer.RefusalError
	if errors.As(err, &refusal) && refusal.Detail == DetailDeliveryUnknown {
		return string(StateUnknown), computer.CodeOf(err)
	}
	return "refused", computer.CodeOf(err)
}

// DetailDeliveryUnknown marks a refusal whose action may or may not have
// reached the computer; only those audit as unknown.
const DetailDeliveryUnknown = "delivery unknown"

// record writes the audit row. Private input keeps only its length.
func (b *Bridge) record(actor computer.Actor, tool, app string, raw json.RawMessage, epoch uint64, err error) {
	row := AuditRow{ActorKind: actor.Kind, ActorID: actor.ID, Op: tool, App: app, LockEpoch: epoch}
	row.Outcome, row.RefusalCode = outcomeOf(err)
	if computer.IsPrivateInput(tool) {
		row.TextLength = privateLength(raw)
	}
	_ = b.audit.append(row)
}

func privateLength(raw json.RawMessage) int {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	n := 0
	for _, k := range []string{"text", "value", "key"} {
		var s string
		if json.Unmarshal(m[k], &s) == nil {
			n += utf8.RuneCountInString(s)
		}
	}
	var keys []string
	if json.Unmarshal(m["keys"], &keys) == nil {
		n += len(keys)
	}
	return n
}
