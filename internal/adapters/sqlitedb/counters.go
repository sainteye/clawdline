package sqlitedb

import (
	"sync"
	"sync/atomic"
	"time"
)

type readCounters struct {
	records atomic.Int64
	texts   atomic.Int64
}

// ReadStats counts records and long-text bodies returned by repositories that
// read through this database.
type ReadStats struct {
	Records int64
	Texts   int64
}

// RecordRead adds the results returned by a read.
func (d *DB) RecordRead(records, texts int64) {
	if records != 0 {
		d.reads.records.Add(records)
	}
	if texts != 0 {
		d.reads.texts.Add(texts)
	}
}

// ReadStats returns this handle's read counts since Open.
func (d *DB) ReadStats() ReadStats {
	if d == nil {
		return ReadStats{}
	}
	return ReadStats{Records: d.reads.records.Load(), Texts: d.reads.texts.Load()}
}

type pruneCounters struct {
	mu      sync.Mutex
	removed int64
	last    time.Time
}

// RecordPrune accounts for the rows removed by a prune and its finish time.
func (d *DB) RecordPrune(removed int64) {
	d.prunes.mu.Lock()
	defer d.prunes.mu.Unlock()
	d.prunes.removed += removed
	d.prunes.last = time.Now()
}

// PruneStats returns the accumulated rows removed and the latest prune time.
func (d *DB) PruneStats() (removed int64, last time.Time) {
	if d == nil {
		return 0, time.Time{}
	}
	d.prunes.mu.Lock()
	defer d.prunes.mu.Unlock()
	return d.prunes.removed, d.prunes.last
}
