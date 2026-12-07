package resourcesvc

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type HandoffSweep struct {
	mu      sync.Mutex
	running bool
	next    time.Time
}

// HandoffSweepReport is what one sweep decided.
type HandoffSweepReport struct {
	Removed      int   `json:"removed"`
	RemovedBytes int64 `json:"removed_bytes"`
	InProgress   int   `json:"kept_in_progress"`
	Recent       int   `json:"kept_recent"`
	Unknown      int   `json:"kept_unknown"`
	Failed       int   `json:"failed"`
	Deferred     int   `json:"deferred"`
}

func (h *HandoffSweep) BeginIfDue(now time.Time, first, every time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.next.IsZero() {
		h.next = now.Add(first)
	}
	if h.running || now.Before(h.next) {
		return false
	}
	h.running, h.next = true, now.Add(every)
	return true
}

func (h *HandoffSweep) Finish() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running = false
}

type HandoffPackage struct {
	ID, Dir   string
	UpdatedAt time.Time
	Ended     bool
}

// HandoffPackageSource supplies ownership from a durable handoff row.
type HandoffPackageSource interface {
	ValidID(string) bool
	ReadPackage(context.Context, string) (HandoffPackage, error)
	RecordRemoval(ctx context.Context, id string, at int64) error
}

func SweepHandoffPackages(ctx context.Context, rootPath string, clock func() time.Time, retention time.Duration, limit int, source HandoffPackageSource) (HandoffSweepReport, error) {
	var rep HandoffSweepReport
	entries, err := os.ReadDir(rootPath)
	if errors.Is(err, fs.ErrNotExist) {
		return rep, nil
	}
	if err != nil {
		return rep, err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return rep, err
	}
	defer root.Close()
	now := clock()
	for _, e := range entries {
		if ctx.Err() != nil {
			break
		}
		name := e.Name()
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() || !source.ValidID(name) {
			rep.Unknown++
			continue
		}
		row, err := source.ReadPackage(ctx, name)
		if err != nil {
			rep.Unknown++
			continue
		}
		if row.ID != name || filepath.Clean(row.Dir) != filepath.Join(rootPath, name) {
			rep.Unknown++
			continue
		}
		if !row.Ended {
			rep.InProgress++
			continue
		}
		if now.Sub(row.UpdatedAt) < retention {
			rep.Recent++
			continue
		}
		if rep.Removed >= limit {
			rep.Deferred++
			continue
		}
		size := packageBytes(root, name)
		if err := root.RemoveAll(name); err != nil {
			rep.Failed++
			log.Printf("handoff packages: %s could not be removed: %v", name, err)
			continue
		}
		rep.Removed++
		rep.RemovedBytes += size
		at := now.Unix()
		if err := source.RecordRemoval(ctx, name, at); err != nil {
			log.Printf("handoff packages: %s was removed but its record was not marked: %v", name, err)
		}
	}
	if rep.Removed+rep.Failed+rep.Unknown > 0 {
		log.Printf("handoff packages: removed %d (%d bytes), kept %d in progress, %d recent, %d unknown; %d failed, %d deferred",
			rep.Removed, rep.RemovedBytes, rep.InProgress, rep.Recent, rep.Unknown, rep.Failed, rep.Deferred)
	}
	return rep, nil
}

// packageBytes is the size of the regular files under one package, read
// through root so no link is followed out of it.
func packageBytes(root *os.Root, name string) int64 {
	var total int64
	_ = fs.WalkDir(root.FS(), name, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
