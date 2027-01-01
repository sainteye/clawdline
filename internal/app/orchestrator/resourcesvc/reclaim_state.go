package resourcesvc

import (
	"sync"
	"time"
)

// Reclamation is the sweep's in-memory cursor, previous report, and owner
// evidence. Each decision still reads fresh evidence before removing files.
type Reclamation struct {
	mu      sync.Mutex
	running bool
	next    time.Time
	cursors [2][2]ReclaimPosition
	last    *ReclaimReport
	started time.Time
	tabs    TabEvidence
}

type ReclaimPosition struct {
	Finished time.Time
	ID       string
}

func (p ReclaimPosition) Before(next ReclaimPosition) bool {
	order := p.Finished.Compare(next.Finished)
	return order < 0 || (order == 0 && p.ID < next.ID)
}

func (r *Reclamation) RememberTabs(tabs TabEvidence) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tabs = tabs
}

func (r *Reclamation) LastTabs() TabEvidence {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tabs
}

func (r *Reclamation) LastReport() *ReclaimReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

func (r *Reclamation) Due(now time.Time, first, every time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started.IsZero() {
		r.started = now
	}
	if r.next.IsZero() {
		r.next = r.started.Add(first)
	}
	if r.running || now.Before(r.next) {
		return false
	}
	r.next = now.Add(every)
	return true
}

func (r *Reclamation) Begin() ([2][2]ReclaimPosition, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return [2][2]ReclaimPosition{}, false
	}
	r.running = true
	return r.cursors, true
}

func (r *Reclamation) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running = false
}

func (r *Reclamation) Save(rep ReclaimReport, cursors [2][2]ReclaimPosition) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cursors = cursors
	r.last = &rep
}
