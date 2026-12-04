package http

import (
	"context"
	"log"
	"time"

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
