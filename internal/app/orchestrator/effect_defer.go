package orchestrator

import (
	"path/filepath"
	"time"
)

func (b *Broker) reportFilesRoot() string {
	return filepath.Join(b.Dir, "report-files")
}

func (b *Broker) deferEffect(id int64, until time.Time) {
	b.effectsMu.Lock()
	defer b.effectsMu.Unlock()
	if b.deferred == nil {
		b.deferred = map[int64]time.Time{}
	}
	b.deferred[id] = until
}

func (b *Broker) clearDeferred(id int64) {
	b.effectsMu.Lock()
	defer b.effectsMu.Unlock()
	delete(b.deferred, id)
}

func (b *Broker) deferredUntil(id int64) (time.Time, bool) {
	b.effectsMu.Lock()
	defer b.effectsMu.Unlock()
	t, ok := b.deferred[id]
	return t, ok
}
