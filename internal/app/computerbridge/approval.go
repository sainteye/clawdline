package computerbridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// approvalWindow is how long a "15m" approval lets every agent act.
const approvalWindow = 15 * time.Minute

// pendingApproval is the single approval slot. done closes once it is
// decided, cancelled or expired; err is the refusal its waiters return, nil
// when approved.
type pendingApproval struct {
	req       computer.ApprovalRequest
	lockEpoch uint64
	done      chan struct{}
	err       error
}

// LastView is the newest picture an agent call captured, kept in memory only.
type LastView struct {
	Seq        uint64
	CapturedAt time.Time
	Width      int
	Height     int
	Op         string
	App        string
	ActorName  string
	Image      []byte
	MediaType  string
}

func newApprovalID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// resolvePendingLocked wakes every waiter of the pending request with err
// (nil approves) and frees the slot. Callers hold mu.
func (b *Bridge) resolvePendingLocked(err error) {
	p := b.pending
	if p == nil {
		return
	}
	b.pending = nil
	p.err = err
	close(p.done)
	b.broadcastLocked()
}

// revokeApprovalLocked is shared by a stop and by turning control off: the
// holder's approval, the temporary window, the waiting request and the
// cached picture all go.
func (b *Bridge) revokeApprovalLocked(code computer.RefusalCode, message string) {
	if b.holder != nil {
		b.holder.approved = false
	}
	b.approvedUntil = time.Time{}
	b.lastView = nil
	b.resolvePendingLocked(computer.Refuse(code, message))
}

// awaitApproval blocks an admitted call until the person approves it. It
// runs before dispatch, without holding mu and without counting as in
// flight, so status, stop and the approval itself answer at once. A refusal
// here never reaches the driver and never quarantines it.
func (b *Bridge) awaitApproval(ctx context.Context, actor computer.Actor, tool string, a admitted) error {
	if !b.opts.RequireApproval {
		return nil
	}
	epoch := a.lease.lockEpoch
	b.mu.Lock()
	if err := b.leaseHeldLocked(epoch); err != nil {
		b.mu.Unlock()
		return err
	}
	now := b.opts.Now()
	if b.holder.approved || now.Before(b.approvedUntil) {
		b.mu.Unlock()
		return nil
	}
	p := b.pending
	owner := false
	if p == nil || p.lockEpoch != epoch {
		b.resolvePendingLocked(computer.Refuse(computer.CodeEpochMismatch, "the computer lock moved while this request waited"))
		p = &pendingApproval{lockEpoch: epoch, done: make(chan struct{}), req: computer.ApprovalRequest{
			ID: newApprovalID(), ActorKind: actor.Kind, ActorID: actor.ID, ActorName: actor.Name(),
			Tool: tool, App: a.bound.app, WindowID: a.bound.window,
			CreatedAt: now, ExpiresAt: now.Add(b.opts.ApprovalWait)}}
		b.pending = p
		owner = true
		b.broadcastLocked()
	}
	b.mu.Unlock()

	timer := time.NewTimer(b.opts.ApprovalWait)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.err
	case <-timer.C:
		if !owner {
			return computer.Refuse(computer.CodeApprovalTimeout, "timed out waiting for the person to approve computer control")
		}
		return b.abandonPending(p, epoch, computer.Refuse(computer.CodeApprovalTimeout, "timed out waiting for the person to approve computer control"))
	case <-ctx.Done():
		if !owner {
			return computer.Refuse(computer.CodeTimeout, "the caller stopped waiting for approval")
		}
		return b.abandonPending(p, epoch, computer.Refuse(computer.CodeTimeout, "the caller stopped waiting for approval"))
	}
}

// abandonPending ends the owner's own request on a timeout or cancellation
// and gives the lock back. A decision that won the race stands.
func (b *Bridge) abandonPending(p *pendingApproval, epoch uint64, err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending != p {
		return p.err
	}
	b.resolvePendingLocked(err)
	b.releaseIfHeldLocked(epoch)
	return err
}

// DecideApproval answers the pending request. It returns the end of the
// temporary window for a "15m" approval.
func (b *Bridge) DecideApproval(id string, decision computer.ApprovalDecision) (*time.Time, error) {
	switch decision {
	case computer.ApproveOnce, computer.ApproveFifteenMinutes, computer.ApprovalDeny:
	default:
		return nil, badRequest("decision must be once, 15m or deny")
	}
	b.mu.Lock()
	p := b.pending
	if p == nil || id == "" || p.req.ID != id {
		b.mu.Unlock()
		return nil, computer.Refuse(computer.CodeTargetStale, "this approval request is no longer pending")
	}
	h := b.holder
	if h == nil || h.released || h.lockEpoch != p.lockEpoch {
		b.resolvePendingLocked(computer.Refuse(computer.CodeEpochMismatch, "the computer lock moved while this request waited"))
		b.mu.Unlock()
		return nil, computer.Refuse(computer.CodeTargetStale, "this approval request is no longer pending")
	}
	var until *time.Time
	row := AuditRow{Person: true, Op: "approve", Outcome: "ok", LockEpoch: p.lockEpoch}
	now := b.opts.Now()
	switch decision {
	case computer.ApprovalDeny:
		b.resolvePendingLocked(computer.Refuse(computer.CodeApprovalDenied, "the person declined this computer action"))
		b.releaseHolderLocked()
		b.advanceControlLocked()
		row = AuditRow{Person: true, Op: "deny", Outcome: "refused", RefusalCode: computer.CodeApprovalDenied, LockEpoch: p.lockEpoch}
	case computer.ApproveFifteenMinutes:
		b.approvedUntil = now.Add(approvalWindow)
		t := b.approvedUntil
		until = &t
		fallthrough
	default:
		h.approved = true
		h.lastActivityAt = now
		b.resolvePendingLocked(nil)
	}
	b.mu.Unlock()
	_ = b.audit.append(row)
	return until, nil
}

// rememberViewLocked keeps a copy of the newest captured picture.
func (b *Bridge) rememberViewLocked(actor computer.Actor, tool string, got bound, resp computer.CallResponse) {
	if len(resp.Image) == 0 {
		return
	}
	b.viewSeq++
	b.lastView = &LastView{Seq: b.viewSeq, CapturedAt: b.opts.Now(), Width: resp.Width, Height: resp.Height,
		Op: tool, App: got.app, ActorName: actor.Name(), Image: bytes.Clone(resp.Image), MediaType: imageMediaType(resp.Image)}
}

// LastView returns a copy of the newest captured picture without touching
// the driver or the lock.
func (b *Bridge) LastView() (LastView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lastView == nil {
		return LastView{}, false
	}
	v := *b.lastView
	v.Image = bytes.Clone(v.Image)
	return v, true
}

func (b *Bridge) approvalStatusLocked(s *Status) {
	if p := b.pending; p != nil {
		r := p.req
		s.PendingApproval = &r
	}
	if b.opts.Now().Before(b.approvedUntil) {
		t := b.approvedUntil
		s.ApprovedUntil = &t
	}
	if v := b.lastView; v != nil {
		s.LastView = &computer.LastViewMeta{Seq: v.Seq, CapturedAt: v.CapturedAt, Width: v.Width,
			Height: v.Height, Op: v.Op, App: v.App, ActorName: v.ActorName}
	}
}

// imageMediaType names a captured picture's format from its first bytes.
func imageMediaType(img []byte) string {
	if bytes.HasPrefix(img, []byte{0xFF, 0xD8, 0xFF}) {
		return "image/jpeg"
	}
	return "image/png"
}
