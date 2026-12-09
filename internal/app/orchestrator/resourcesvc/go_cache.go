package resourcesvc

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// RegisterGateGoCache records the only isolated GOCACHE the broker itself
// creates. Ordinary task, Root Assignment and Agent launches inherit Go's
// environment and do not create a separate broker-owned cache.
func (s *Service) RegisterGateGoCache(ctx context.Context, r Task) error {
	if r.Gate == nil || filepath.Clean(r.Dir) != filepath.Clean(s.Tasks.Path(r.ID)) ||
		!OwnedPath(TaskRoot(s.Tasks), r.Dir, r.ID) {
		return errors.New("the task does not own a gate scratch directory")
	}
	stored, err := s.source.ReadTask(ctx, r.ID)
	if err != nil || stored.Gate == nil || stored.Dir != r.Dir {
		return errors.New("the gate cache owner is not a durable task")
	}
	path := s.GateScratch(r.ID).Cache
	if err := ValidateGateGoCache(r.Dir, path); err != nil {
		return err
	}
	return s.store().Resources.RegisterGoCache(ctx, ledger.GoCache{
		Path: path, OwnerKind: "task", OwnerID: r.ID,
		Purpose: "verification_gate_build_cache", Rebuildable: true, CreatedAt: s.timing.Now(),
	})
}

// ValidateGateGoCache requires the precise directory the gate launcher names.
// The spelling and resolved path must both remain under the task's work/.
// This excludes a shared GOCACHE/GOPATH and a symlink into one even if the
// symlink has a task-like name.
func ValidateGateGoCache(taskDir, path string) error {
	work := filepath.Join(taskDir, "work")
	if path != filepath.Join(work, "cache") || !OwnedPath(taskDir, work, "work") ||
		!OwnedPath(work, path, "cache") {
		return errors.New("Go cache is not the exact broker-owned gate cache")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Go cache is not a directory owned by this task")
	}
	return nil
}

// RecordGoCacheDecision follows the work/ decision. The cache has no
// independent cleanup clock: it is a child of that proven task scratch.
func (s *Service) RecordGoCacheDecision(ctx context.Context, r Task, d ReclaimDecision, at time.Time) {
	if r.Gate == nil || d.Reason == WhyLive {
		return
	}
	caches, err := s.store().Resources.GoCachesByOwner(ctx, "task", r.ID)
	if err != nil {
		log.Printf("orchestrator: cannot read Go cache registration for %s: %v", r.ID, err)
		return
	}
	for _, c := range caches {
		outcome, reason := d.Outcome, d.Reason
		if d.Subject == "" {
			if c.LastOutcome == ReclaimRemoved || c.LastOutcome == "unknown" {
				continue
			}
			// A missing scratch after a recorded removal intent is recovery;
			// otherwise its disappearance has no proven actor.
			if c.LastOutcome == ReclaimRemoving {
				outcome, reason = ReclaimRemoved, WhyWorkScratch
			} else {
				outcome, reason = "unknown", "scratch_absent"
			}
		}
		if c.LastOutcome == outcome && c.LastReason == reason {
			continue
		}
		if err := s.store().Resources.MarkGoCacheCleanup(ctx, c.Path, "task", r.ID, outcome, reason, at); err != nil {
			log.Printf("orchestrator: cannot record Go cache cleanup for %s: %v", r.ID, err)
		}
	}
}
