package http

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/turnreport"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func noteReading(note string) func() capacity.Reading {
	return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
}

func (s *Server) maintainBotRuntimeOrphans(ctx context.Context) {
	if s.cfg.Dir == "" {
		return
	}
	wait := time.NewTimer(2 * time.Minute)
	defer wait.Stop()
	select {
	case <-ctx.Done():
		return
	case <-wait.C:
	}
	run := func() {
		rep := projectassistantacp.SweepOrphanRuntimeDirs(s.cfg.Dir, time.Now())
		if rep.Removed > 0 {
			log.Printf("bot runtime orphan sweep: removed=%d active=%d grace=%d legacy=%d",
				rep.Removed, rep.KeptActive, rep.KeptGrace, rep.LegacyUnleased)
		}
		if pruned, freed, err := turnreport.PruneStored(s.cfg.Dir, turnreport.ReportsTotalBytesLimit); err == nil && pruned > 0 {
			log.Printf("reports prune: removed=%d freed_bytes=%d", pruned, freed)
		}
		prunePeerStoreIfPresent(ctx, filepath.Join(s.cfg.Dir, cloudkeys.DirName))
	}
	run()
	ticker := time.NewTicker(store.ReferenceImageSweepIntervalLimit)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func prunePeerStoreIfPresent(ctx context.Context, dir string) {
	if _, err := os.Lstat(filepath.Join(dir, "machine-peers-v1.sqlite")); err != nil {
		return
	}
	st, err := peerstore.Open(dir)
	if err != nil {
		log.Printf("peerstore prune open failed: %v", err)
		return
	}
	defer st.Close()
	rep, err := st.PruneTerminal(ctx, time.Now().UTC())
	if err != nil {
		log.Printf("peerstore prune failed: %v", err)
		return
	}
	total := rep.InboxRetired + rep.OutboxRetired + rep.TaskStartsRetired + rep.RemoteTasksRetired
	if total > 0 || rep.TombstonesEvicted > 0 {
		log.Printf("peerstore prune: inbox=%d outbox=%d task_starts=%d remote_tasks=%d events=%d tombstones_evicted=%d",
			rep.InboxRetired, rep.OutboxRetired, rep.TaskStartsRetired, rep.RemoteTasksRetired, rep.EventsRetired, rep.TombstonesEvicted)
	}
}
