package orchestrator

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
)

const (
	machineQueueCap = 2
	machineWaitCap  = 2
)

type machineLease struct {
	holder  string
	leaseID string
	renewed time.Time
	queue   []machineWaiter
}

type machineWaiter struct {
	id      string
	askedAt time.Time
}

func (m *brokerMachine) moveLease(op machineOp, slot int) {
	m.t.Helper()
	id := machineID('d', slot)
	owner := dispatchsvc.LeaseOwner{Resource: brokerstate.ResourceLanding, Checkout: m.project, RequestID: id}
	l := &m.lease
	switch op {
	case opAcquire:
		m.acquireLease(owner)
	case opRenew:
		got, err := m.broker.Coordination.Renew(m.ctx, owner)
		if l.holder != id {
			m.code(err, "lease_lost")
			return
		}
		m.must(err)
		if got.LeaseID != l.leaseID || got.State != "renewed" {
			m.t.Fatalf("renew changed the grant: %+v", got)
		}
		l.renewed = m.now
	case opRelease:
		got, err := m.broker.Coordination.Release(m.ctx, owner)
		i := l.waiter(id)
		switch {
		case l.holder == "":
			m.must(err)
		case l.holder == id:
			m.must(err)
			if got.LeaseID != l.leaseID || got.State != "released" {
				m.t.Fatalf("release lost the grant identity: %+v", got)
			}
			l.holder, l.leaseID = "", ""
		case i >= 0:
			m.must(err)
			l.queue = slices.Delete(l.queue, i, i+1)
		default:
			m.code(err, "not_holder")
		}
	case opLeaveQueue:
		_, err := m.broker.Coordination.Cancel(m.ctx, owner)
		i := l.waiter(id)
		if i < 0 {
			m.code(err, "not_queued")
			return
		}
		m.must(err)
		l.queue = slices.Delete(l.queue, i, i+1)
	}
}

func (l machineLease) waiter(id string) int {
	return slices.IndexFunc(l.queue, func(w machineWaiter) bool { return w.id == id })
}

func (m *brokerMachine) acquireLease(owner dispatchsvc.LeaseOwner) {
	m.t.Helper()
	id := owner.RequestID
	l := &m.lease
	got, err := m.broker.Coordination.Acquire(m.ctx, brokerstate.LeaseRequest{
		Resource: owner.Resource, Checkout: owner.Checkout, RequestID: id, Holder: id,
	})
	if l.holder == id {
		m.must(err)
		if got.LeaseID != l.leaseID || got.State != "granted" {
			m.t.Fatalf("holder polling changed the grant: %+v", got)
		}
		l.renewed = m.now
		return
	}
	next := slices.DeleteFunc(slices.Clone(l.queue), func(w machineWaiter) bool {
		return w.id != id && m.now.Sub(w.askedAt) > brokerstate.WaiterForgotten
	})
	i := (machineLease{queue: next}).waiter(id)
	if i < 0 {
		if len(next) == machineQueueCap {
			m.code(err, "queue_full")
			return
		}
		i = len(next)
		next = append(next, machineWaiter{id: id})
	}
	next[i].askedAt = m.now
	place := 1
	for _, older := range next[:i] {
		if m.now.Sub(older.askedAt) <= brokerstate.WaiterSilence {
			place++
		}
	}
	m.must(err)
	free := l.holder == "" || m.now.Sub(l.renewed) > brokerstate.LeaseRenewal
	if free {
		oldGrant := l.leaseID
		l.holder, l.leaseID = "", ""
		if place == 1 {
			if got.State != "granted" || got.LeaseID == "" || got.LeaseID == oldGrant {
				m.t.Fatalf("eligible queue head did not take a distinct lease: %+v", got)
			}
			l.holder, l.leaseID, l.renewed = id, got.LeaseID, m.now
			l.queue = slices.Delete(next, i, i+1)
			return
		}
	}
	if got.State != "queued" || got.Position != place || got.LeaseID != "" {
		m.t.Fatalf("queue answer %+v, want position %d", got, place)
	}
	l.queue = next
}

func (m *brokerMachine) moveWait(op machineOp, slot int, release bool) {
	m.t.Helper()
	id := m.waits[slot]
	waiter := machineID('a', 0)
	if op == opCloseWait {
		if id == "" {
			return
		}
		if release {
			n, err := m.broker.Coordination.ReleaseWait(m.ctx, id, rootConversation, "", "ready")
			m.must(err)
			if n != 1 {
				m.t.Fatalf("released wait had %d waiters, want 1", n)
			}
		} else {
			m.must(m.broker.Coordination.CancelWait(m.ctx, id, waiter))
		}
		m.waits[slot] = ""
		return
	}
	got, err := m.broker.Coordination.RegisterWait(m.ctx, dispatchsvc.WaitRequest{
		Repository: m.project, Owner: rootConversation, Waiter: waiter,
		Paths: []string{machineClaims[slot]}, Reason: "waiting on a file",
		ReleaseCondition: fmt.Sprintf("wait %d", slot),
	})
	if id == "" && m.openWaitCount() == machineWaitCap {
		m.code(err, "waits_full")
		return
	}
	m.must(err)
	if got.Wait.ID == "" || got.Deduplicated != (id != "") || (id != "" && got.Wait.ID != id) {
		m.t.Fatalf("wait registration for prior ID %q: %+v", id, got)
	}
	m.waits[slot] = got.Wait.ID
}

func (m *brokerMachine) openWaitCount() int {
	n := 0
	for _, id := range m.waits {
		if id != "" {
			n++
		}
	}
	return n
}

func (m *brokerMachine) checkCoordination() {
	m.t.Helper()
	all, err := m.broker.Ledger.Store.Coord.Leases(m.ctx)
	m.must(err)
	want := m.lease
	if want.holder == "" && len(want.queue) == 0 {
		if len(all) != 0 {
			m.t.Fatalf("ghost lease: %+v", all)
		}
	} else {
		if len(all) != 1 {
			m.t.Fatalf("there must be one lease resource, got %+v", all)
		}
		got := all[0]
		if want.holder == "" && got.Holder != nil || want.holder != "" &&
			(got.Holder == nil || got.Holder.RequestID != want.holder || got.Holder.LeaseID != want.leaseID || !got.Holder.RenewedAt.Equal(want.renewed)) {
			m.t.Fatalf("durable lease holder %+v, want %+v", got.Holder, want)
		}
		if len(got.Waiters) > machineQueueCap || len(got.Waiters) != len(want.queue) {
			m.t.Fatalf("durable queue %+v, model %+v", got.Waiters, want.queue)
		}
		for i, row := range got.Waiters {
			if row.RequestID == want.holder || row.RequestID != want.queue[i].id || !row.AskedAt.Equal(want.queue[i].askedAt) {
				m.t.Fatalf("durable waiter %+v, model %+v", row, want.queue[i])
			}
		}
	}
	m.checkWaits()
}

func (m *brokerMachine) checkWaits() {
	m.t.Helper()
	open, err := m.broker.Coordination.Waits(m.ctx)
	m.must(err)
	if len(open) > machineWaitCap || len(open) != m.openWaitCount() {
		m.t.Fatalf("open waits = %+v, want %v", open, m.waits)
	}
	seen := make(map[string]bool)
	for _, w := range open {
		slot := slices.Index(m.waits[:], w.ID)
		if slot < 0 || seen[w.ID] || !slices.Equal(w.Paths, []string{filepath.FromSlash(machineClaims[slot])}) ||
			len(w.Waiters) != 1 || !w.Waiters[0].Open() || w.Waiters[0].RequestDeliveredAt.IsZero() {
			m.t.Fatalf("unexpected durable wait %+v, want %v", w, m.waits)
		}
		seen[w.ID] = true
	}
}
