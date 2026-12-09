package dispatchsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// LeaseAnswer is what an ask, a renewal, a release or a cancel came to.
type LeaseAnswer struct {
	// State is granted, queued, renewed, released or cancelled.
	State    string
	Resource string
	Key      string
	LeaseID  string
	// Position is the asker's place among the waiters that are still asking,
	// one-based; zero once granted.
	Position int
	// HoldReason says why a queued asker is not the holder yet.
	HoldReason string
	RetryAfter int
	View       brokerstate.LeaseView
}

// proofOf is one row's liveness: what the renewal, the process and the
// session each say, reduced to alive, gone or unknown. It is read before the
// write right is taken — a kernel question and the beat's last reading, both
// local, neither a subprocess — and handed to the decision.
type proof struct {
	verdict string // "alive", "gone", "unknown"
	why     string
}

// livenessOf judges one holder. A renewal inside its window is alive and ends
// the question. Past it, the holder's own named proofs are asked: any one
// alive keeps it; all of them positively gone releases it; anything else is
// unknown and keeps it. A holder that named no proof at all chose the renewal
// as its only one, and a lapsed renewal is then its own word that it stopped.
func (b *Coordination) livenessOf(r ledger.LeaseRow, renewed time.Time, now time.Time) proof {
	if !renewed.IsZero() && now.Sub(renewed) <= brokerstate.LeaseRenewal {
		return proof{"alive", "proving"}
	}
	named, gone := 0, 0
	if r.PID > 0 {
		named++
		switch b.processProof(r.PID, r.ProcessStart) {
		case "alive":
			return proof{"alive", "process_running"}
		case "gone":
			gone++
		}
	}
	if r.Session != "" {
		named++
		switch b.maintenance.OwnerLiveness(r.Session, "") {
		case work.Live:
			return proof{"alive", "session_live"}
		case work.Gone:
			gone++
		}
	}
	switch {
	case named == 0:
		return proof{"gone", "heartbeat_lapsed"}
	case gone == named:
		return proof{"gone", "owner_gone"}
	}
	return proof{"unknown", "evidence_unknown"}
}

// processProof asks the kernel about one process. A start time that differs
// from the recorded one by more than the tolerance is a later process that
// was given the same pid: the one that asked is gone.
func (b *Coordination) processProof(pid int, start time.Time) string {
	if b.host.Processes == nil {
		return "unknown"
	}
	gone, known := b.host.Processes.Gone(pid)
	if !known {
		return "unknown"
	}
	if gone {
		return "gone"
	}
	if !start.IsZero() && b.host.CanCheckProcessStart() {
		now := b.host.ProcessStartTime(pid)
		if now.IsZero() {
			return "unknown"
		}
		d := now.Sub(start)
		if d < 0 {
			d = -d
		}
		if d > 2*time.Second {
			return "gone"
		}
	}
	return "alive"
}

// leaseKey resolves the key a request is for.
func leaseKey(req brokerstate.LeaseRequest) (string, error) {
	switch req.Resource {
	case brokerstate.ResourceCompile:
		if req.Checkout != "" {
			return "", model.Refuse(http.StatusBadRequest, "bad_lease", "The compile slot is the machine's; it takes no checkout.")
		}
		return brokerstate.CompileKey, nil
	case brokerstate.ResourceRestart:
		if req.Checkout != "" {
			return "", model.Refuse(http.StatusBadRequest, "bad_lease", "The daemon restart slot takes no checkout.")
		}
		return brokerstate.CompileKey, nil
	case brokerstate.ResourceLanding:
		dir := strings.TrimSpace(req.Checkout)
		if dir == "" || !filepath.IsAbs(dir) {
			return "", model.Refuse(http.StatusBadRequest, "bad_lease", "A landing lease names the absolute path of the checkout it lands into.")
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		return filepath.Clean(dir), nil
	case "":
		return "", model.Refuse(http.StatusBadRequest, "bad_lease", "resource is required: heavy_compile, landing or daemon_restart.")
	}
	return "", model.RefuseWith(http.StatusBadRequest, "unknown_resource",
		"This machine leases heavy_compile, landing and daemon_restart only.", map[string]any{"resource": req.Resource})
}

func validLeaseRequest(req brokerstate.LeaseRequest) error {
	if !brokerstate.IsLowercaseUUID(req.RequestID) {
		return model.Refuse(http.StatusBadRequest, "bad_lease", "request_id must be one lowercase UUID; it is how the lease knows you.")
	}
	if strings.TrimSpace(req.Holder) == "" || len(req.Holder) > brokerstate.LeaseHolderLabel {
		return model.Refuse(http.StatusBadRequest, "bad_lease", "holder is a label of at most 200 characters, and it is required.")
	}
	if len(req.Reason) > brokerstate.LeaseReasonLabel {
		return model.Refuse(http.StatusBadRequest, "bad_lease", "reason is at most 500 characters.")
	}
	if req.Session != "" && !brokerstate.IsLowercaseUUID(req.Session) {
		return sessionIsTerminal(req.Session)
	}
	if req.CallbackTaskID != "" && (req.Resource != brokerstate.ResourceCompile || !model.IsTaskID(req.CallbackTaskID)) {
		return model.Refuse(http.StatusBadRequest, "bad_lease", "callback_task_id must be a callback UUID on heavy_compile.")
	}
	if req.PID < 0 {
		return model.Refuse(http.StatusBadRequest, "bad_lease", "pid must be positive.")
	}
	return nil
}

// sessionIsTerminal is the one refusal for a session named the other way
// (#36): a value that is not a conversation id is a terminal, a tty or a
// label, and none of them is a session here.
func sessionIsTerminal(value string) model.Refusal {
	return model.RefuseWith(http.StatusConflict, "session_id_is_terminal",
		"A session is named by its conversation id (one lowercase UUID) everywhere on this daemon; that value "+
			"is not one. A terminal id is a place a session is, not the session. Resolve yours with "+
			"GET /v1/orchestrator/whoami?conversation_id=… and send the conversation id.",
		map[string]any{"value": value})
}

// Acquire asks for a lease, or asks again. It is idempotent on the request
// id: the holder asking again is a renewal, a waiter asking again keeps its
// place and proves it is still there.
func (b *Coordination) Acquire(ctx context.Context, req brokerstate.LeaseRequest) (LeaseAnswer, error) {
	if b.tasks.Resources.AsyncAdmission && req.Resource == brokerstate.ResourceCompile {
		unlock := b.tasks.Resources.LockCompileMove()
		defer unlock()
	}

	if err := validLeaseRequest(req); err != nil {
		return LeaseAnswer{}, err
	}
	key, err := leaseKey(req)
	if err != nil {
		return LeaseAnswer{}, err
	}
	now := b.tasks.Now()
	proofs, err := b.leaseProofs(ctx, req.Resource, key, now)
	if err != nil {
		return LeaseAnswer{}, err
	}
	var answer LeaseAnswer
	callbackMoved := false
	var preparing *ledger.LeaseRow
	ownsPreparedGrant := false
	defer func() {
		if ownsPreparedGrant {
			b.tasks.Resources.FinishGrant(req.RequestID)
		}
	}()
	admitted := req.Resource != brokerstate.ResourceCompile || (b.tasks.Resources.Managed == nil && !b.tasks.Resources.ServiceRequired)
	needsStorageAdmission := errors.New("storage_admission_required")
	for {
		callbackMoved = false
		preparing = nil
		err = b.tasks.Store.Coord.DecideLease(ctx, req.Resource, key, func(st ledger.LeaseState) (ledger.LeaseChange, error) {
			var change ledger.LeaseChange
			ev := func(kind string, body map[string]any) {
				body["resource"], body["key"] = req.Resource, key
				payload, _ := json.Marshal(body)
				change.Events = append(change.Events, ledger.Event{Kind: kind, Subject: req.Resource + ":" + key, Payload: payload})
			}
			// The holder asking again renews.
			if h := st.Holder; h != nil && h.RequestID == req.RequestID {
				next := *h
				next.RenewedAt = now
				if req.Phase != "" {
					next.Phase = req.Phase
				}
				callbackMoved = h.CallbackTaskID != "" && next.Phase != h.Phase
				change.SetHolder = &next
				answer = LeaseAnswer{State: "granted", LeaseID: h.LeaseID}
				return change, nil
			}
			holderFree := st.Holder == nil
			if h := st.Holder; h != nil {
				p, ok := proofs[h.RequestID]
				if !ok {
					// Read after the proofs were taken: nothing is known of it yet.
					p = proof{"unknown", "evidence_unknown"}
				}
				if p.verdict == "gone" {
					change.ClearHolder = true
					holderFree = true
					ev("lease.taken_over", map[string]any{"from": h.RequestID, "holder": h.Holder, "why": p.why,
						"held_seconds": int(now.Sub(h.AcquiredAt) / time.Second)})
				}
			}
			// The line, oldest first, with this asker in it.
			waiters := make([]ledger.LeaseRow, 0, len(st.Waiters)+1)
			mine := -1
			for _, w := range st.Waiters {
				if w.RequestID != req.RequestID && proofs[w.RequestID].verdict == "gone" {
					change.DropWaiters = append(change.DropWaiters, w.RequestID)
					continue
				}
				if w.RequestID != req.RequestID && now.Sub(w.AskedAt) > brokerstate.WaiterForgotten {
					change.DropWaiters = append(change.DropWaiters, w.RequestID)
					continue
				}
				if w.RequestID == req.RequestID {
					w.AskedAt = now
					mine = len(waiters)
				}
				waiters = append(waiters, w)
			}
			if mine < 0 {
				callbackMoved = req.CallbackTaskID != ""
				if line := b.leaseLine(); len(waiters) >= line {
					return change, model.RefuseRawWith(http.StatusTooManyRequests, "queue_full",
						fmt.Sprintf("%d askers are already waiting for this lease; nothing was queued.", line),
						map[string]any{"retry_after": 30, "limit": line})
				}
				waiters = append(waiters, ledger.LeaseRow{
					Resource: req.Resource, Key: key, RequestID: req.RequestID, Holder: req.Holder, Reason: req.Reason,
					Session: req.Session, CallbackTaskID: req.CallbackTaskID, PID: req.PID, ProcessStart: req.ProcessStart, RequestedAt: now, AskedAt: now,
				})
				mine = len(waiters) - 1
			}
			// The head is the oldest waiter still asking. A waiter that stopped
			// asking is passed over and keeps its row until it is forgotten.
			position := 1
			for i := 0; i < mine; i++ {
				if now.Sub(waiters[i].AskedAt) <= brokerstate.WaiterSilence {
					position++
				}
			}
			if holderFree && len(st.Blockers) == 0 && position == 1 {
				// Never scan or reclaim inside a write transaction. Only a prospective
				// grant requests preflight; queue polls and holder renewals remain cheap.
				if !admitted {
					if b.tasks.Resources.AsyncAdmission {
						w := waiters[mine]
						preparing = &w
						change.PutWaiters = append(change.PutWaiters, w)
						answer = LeaseAnswer{State: "queued", Position: position, HoldReason: "storage_preparing", RetryAfter: brokerstate.LeaseRetry}
						return change, nil
					}
					return ledger.LeaseChange{}, needsStorageAdmission
				}
				w := waiters[mine]
				callbackMoved = w.CallbackTaskID != ""
				lease := uuidLike()
				change.SetHolder = &ledger.LeaseRow{
					Resource: req.Resource, Key: key, RequestID: w.RequestID, LeaseID: lease, Holder: w.Holder,
					Reason: w.Reason, Session: w.Session, CallbackTaskID: w.CallbackTaskID, PID: w.PID, ProcessStart: w.ProcessStart,
					RequestedAt: w.RequestedAt, AcquiredAt: now, RenewedAt: now, Phase: req.Phase,
				}
				change.DropWaiters = append(change.DropWaiters, w.RequestID)
				ev("lease.granted", map[string]any{"request": w.RequestID, "holder": w.Holder,
					"waited_seconds": int(now.Sub(w.RequestedAt) / time.Second)})
				answer = LeaseAnswer{State: "granted", LeaseID: lease}
				return change, nil
			}
			change.PutWaiters = append(change.PutWaiters, waiters[mine])
			why := "queued_behind_others"
			if position == 1 {
				why = "holder_proving"
				if len(st.Blockers) > 0 {
					why = "conflicting_resource_held"
				}
				if st.Holder != nil {
					if p, ok := proofs[st.Holder.RequestID]; ok && p.verdict == "unknown" {
						why = "evidence_unknown"
					}
				}
			}
			answer = LeaseAnswer{State: "queued", Position: position, HoldReason: why, RetryAfter: brokerstate.LeaseRetry}
			return change, nil
		})
		if err == nil && preparing != nil {
			ready, prepErr := b.runtime.ResourceService().PreparedLease(ctx, req.RequestID, *preparing)
			if prepErr != nil {
				b.dropRefusedResourceWaiter(ctx, req, prepErr)
				return LeaseAnswer{}, prepErr
			}
			if !ready {
				break
			}
			admitted = true
			ownsPreparedGrant = true
			now = b.tasks.Now()
			proofs, err = b.leaseProofs(ctx, req.Resource, key, now)
			if err != nil {
				return LeaseAnswer{}, err
			}
			continue
		}
		if !errors.Is(err, needsStorageAdmission) {
			break
		}
		admissionContext := taskresources.WithCaller(ctx, "heavy.acquire", req.RequestID)
		admissionContext = taskresources.WithCallback(admissionContext, req.CallbackTaskID)
		if err = b.runtime.ResourceService().AdmitHeavy(admissionContext); err != nil {
			return LeaseAnswer{}, err
		}
		admitted = true
		now = b.tasks.Now()
		proofs, err = b.leaseProofs(ctx, req.Resource, key, now)
		if err != nil {
			return LeaseAnswer{}, err
		}
	}
	if err != nil {
		return LeaseAnswer{}, brokerstate.LeaseStoreError(err)
	}
	if callbackMoved {
		b.tasks.TaskListChanged()
	}
	answer.Resource, answer.Key = req.Resource, key
	answer.View, _ = b.leaseView(ctx, req.Resource, key)
	return answer, nil
}

func (b *Coordination) dropRefusedResourceWaiter(ctx context.Context, req brokerstate.LeaseRequest, err error) {
	if !resourcesvc.IsChangedMeasurementRefusal(err) {
		_, _ = b.MoveOwnerLease(ctx, LeaseOwner{Resource: req.Resource, RequestID: req.RequestID}, "refused")
	}
}

// leaseProofs reads the liveness of everybody holding or waiting for one
// lease, outside the write right.
func (b *Coordination) leaseProofs(ctx context.Context, resource, key string, now time.Time) (map[string]proof, error) {
	st, err := b.tasks.Store.Coord.Lease(ctx, resource, key)
	if err != nil {
		return nil, brokerstate.LeaseStoreError(err)
	}
	out := map[string]proof{}
	if h := st.Holder; h != nil {
		out[h.RequestID] = b.livenessOf(*h, h.RenewedAt, now)
	}
	for _, w := range st.Waiters {
		if w.PID > 0 && b.processProof(w.PID, w.ProcessStart) == "gone" {
			out[w.RequestID] = proof{"gone", "process_gone"}
		}
	}
	return out, nil
}

// LeaseOwner names who is renewing, releasing or cancelling: the request id
// the lease was asked with.
type LeaseOwner struct {
	Resource  string
	Checkout  string
	RequestID string
	Phase     string
}

// Renew proves the holder alive.
func (b *Coordination) Renew(ctx context.Context, o LeaseOwner) (LeaseAnswer, error) {
	return b.ownerMove(ctx, o, "renewed")
}

// Release gives the lease back. A release when nothing holds it is a release
// that already happened; one by somebody who is not the holder is refused.
func (b *Coordination) Release(ctx context.Context, o LeaseOwner) (LeaseAnswer, error) {
	return b.ownerMove(ctx, o, "released")
}

// Cancel takes an asker out of the line.
func (b *Coordination) Cancel(ctx context.Context, o LeaseOwner) (LeaseAnswer, error) {
	return b.ownerMove(ctx, o, "cancelled")
}

func (b *Coordination) ownerMove(ctx context.Context, o LeaseOwner, move string) (LeaseAnswer, error) {
	if b.tasks.Resources.AsyncAdmission && o.Resource == brokerstate.ResourceCompile {
		unlock := b.tasks.Resources.LockCompileMove()
		defer unlock()
	}
	return b.MoveOwnerLease(ctx, o, move)
}

func (b *Coordination) MoveOwnerLease(ctx context.Context, o LeaseOwner, move string) (LeaseAnswer, error) {
	if !brokerstate.IsLowercaseUUID(o.RequestID) {
		return LeaseAnswer{}, model.Refuse(http.StatusBadRequest, "bad_lease", "request_id must be the lowercase UUID the lease was asked with.")
	}
	key, err := leaseKey(brokerstate.LeaseRequest{Resource: o.Resource, Checkout: o.Checkout})
	if err != nil {
		return LeaseAnswer{}, err
	}
	now := b.tasks.Now()
	answer := LeaseAnswer{State: move, Resource: o.Resource, Key: key}
	callbackMoved := false
	err = b.tasks.Store.Coord.DecideLease(ctx, o.Resource, key, func(st ledger.LeaseState) (ledger.LeaseChange, error) {
		var change ledger.LeaseChange
		ev := func(kind string, body map[string]any) {
			body["resource"], body["key"], body["request"] = o.Resource, key, o.RequestID
			payload, _ := json.Marshal(body)
			change.Events = append(change.Events, ledger.Event{Kind: kind, Subject: o.Resource + ":" + key, Payload: payload})
			if kind == "lease.cancelled" && b.tasks.Resources.AsyncAdmission && o.Resource == brokerstate.ResourceCompile {
				change.Events = append(change.Events, ledger.Event{Kind: "resource.preparation.cancelled", Subject: o.RequestID, Payload: payload})
			}
			if kind == "lease.released" && b.tasks.Resources.AsyncAdmission && o.Resource == brokerstate.ResourceCompile {
				change.Events = append(change.Events, ledger.Event{Kind: "resource.preparation.completed", Subject: o.RequestID, Payload: payload})
			}
		}
		h := st.Holder
		switch move {
		case "renewed":
			if h == nil || h.RequestID != o.RequestID {
				return change, model.RefuseWith(http.StatusConflict, "lease_lost",
					"This request does not hold the lease any more; ask for it again before going on.",
					map[string]any{"resource": o.Resource, "key": key})
			}
			next := *h
			next.RenewedAt = now
			if o.Phase != "" {
				next.Phase = o.Phase
			}
			callbackMoved = h.CallbackTaskID != "" && next.Phase != h.Phase
			change.SetHolder = &next
			answer.LeaseID = h.LeaseID
		case "released":
			if h == nil {
				return change, nil
			}
			if h.RequestID != o.RequestID {
				for _, w := range st.Waiters {
					if w.RequestID == o.RequestID {
						// A waiter giving up before it was granted.
						callbackMoved = w.CallbackTaskID != ""
						change.DropWaiters = []string{w.RequestID}
						ev("lease.cancelled", map[string]any{})
						return change, nil
					}
				}
				return change, model.Refuse(http.StatusForbidden, "not_holder", "Another request holds this lease.")
			}
			callbackMoved = h.CallbackTaskID != ""
			change.ClearHolder = true
			answer.LeaseID = h.LeaseID
			ev("lease.released", map[string]any{"held_seconds": int(now.Sub(h.AcquiredAt) / time.Second)})
		case "cancelled", "refused":
			for _, w := range st.Waiters {
				if w.RequestID == o.RequestID {
					callbackMoved = w.CallbackTaskID != ""
					change.DropWaiters = []string{w.RequestID}
					ev("lease."+move, map[string]any{})
					return change, nil
				}
			}
			return change, model.Refuse(http.StatusNotFound, "not_queued", "That request is not waiting for this lease.")
		}
		return change, nil
	})
	if err != nil {
		return LeaseAnswer{}, brokerstate.LeaseStoreError(err)
	}
	if o.Resource == brokerstate.ResourceCompile && move != "renewed" {
		b.tasks.Resources.CancelPreparation(o.RequestID)
	}
	if callbackMoved {
		b.tasks.TaskListChanged()
	}
	answer.View, _ = b.leaseView(ctx, o.Resource, key)
	return answer, nil
}

// Leases is every lease with a holder or a waiter, as a reader sees it.
func (b *Coordination) Leases(ctx context.Context) ([]brokerstate.LeaseView, error) {
	all, err := b.tasks.Store.Coord.Leases(ctx)
	if err != nil {
		return nil, brokerstate.LeaseStoreError(err)
	}
	out := make([]brokerstate.LeaseView, 0, len(all))
	for _, st := range all {
		out = append(out, b.viewOf(st, b.tasks.Now()))
	}
	return out, nil
}

func (b *Coordination) leaseView(ctx context.Context, resource, key string) (brokerstate.LeaseView, error) {
	st, err := b.tasks.Store.Coord.Lease(ctx, resource, key)
	if err != nil {
		return brokerstate.LeaseView{Resource: resource, Key: key}, err
	}
	return b.viewOf(st, b.tasks.Now()), nil
}

func (b *Coordination) viewOf(st ledger.LeaseState, now time.Time) brokerstate.LeaseView {
	v := brokerstate.LeaseView{Resource: st.Resource, Key: st.Key, Queue: []brokerstate.LeaseWaiter{}}
	if h := st.Holder; h != nil {
		p := b.livenessOf(*h, h.RenewedAt, now)
		v.Holder = &brokerstate.LeaseHolder{
			LeaseID: h.LeaseID, RequestID: h.RequestID, Holder: h.Holder, Reason: h.Reason, Session: h.Session, CallbackTaskID: h.CallbackTaskID,
			PID: h.PID, AcquiredAt: h.AcquiredAt, RenewedAt: h.RenewedAt, Phase: h.Phase,
			HeldSeconds: int(now.Sub(h.AcquiredAt) / time.Second), RenewalAge: int(now.Sub(h.RenewedAt) / time.Second),
			Liveness: p.verdict, LivenessWhy: p.why,
		}
	}
	position := 0
	for _, w := range st.Waiters {
		// A stopped wrapper cannot renew or cancel. Hide its stale row at once;
		// the next acquire removes it from the store before ranking askers.
		if w.PID > 0 && b.processProof(w.PID, w.ProcessStart) == "gone" {
			continue
		}
		proving := now.Sub(w.AskedAt) <= brokerstate.WaiterSilence
		row := brokerstate.LeaseWaiter{RequestID: w.RequestID, Holder: w.Holder, Reason: w.Reason, Session: w.Session, CallbackTaskID: w.CallbackTaskID,
			PID: w.PID, RequestedAt: w.RequestedAt, Waited: int(now.Sub(w.RequestedAt) / time.Second), Proving: proving}
		if proving {
			position++
			row.Position = position
		}
		v.Queue = append(v.Queue, row)
	}
	return v
}

// NewUUID mints a lowercase UUID: a lease's id, a role's id.
func NewUUID() string { return uuidLike() }

// leaseLine is the lease line's ceiling as the register resolved it.
func (b *Coordination) leaseLine() int {
	if b.LeaseLine > 0 && b.LeaseLine < brokerstate.LeaseQueueLimit {
		return b.LeaseLine
	}
	return brokerstate.LeaseQueueLimit
}

// openWaits is the open waits' ceiling as the register resolved it.
func (b *Coordination) openWaits() int {
	if b.OpenWaits > 0 && b.OpenWaits < WaitsOpenLimit {
		return b.OpenWaits
	}
	return WaitsOpenLimit
}
