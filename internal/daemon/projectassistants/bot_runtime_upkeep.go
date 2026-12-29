package projectassistants

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *runtimeState) MaintainRuntime(ctx context.Context) {
	if s.cfg.Dir == "" {
		return
	}
	s.hostRuntime().maintainBotScratch(ctx)
	wait := time.NewTimer(2 * time.Minute)
	defer wait.Stop()
	select {
	case <-ctx.Done():
		return
	case <-wait.C:
	}
	run := func() {
		if s.projectAssistants.nativeACP {
			rep := projectassistantacp.SweepOrphanRuntimeDirs(s.cfg.Dir, time.Now())
			if rep.Removed > 0 {
				log.Printf("bot runtime orphan sweep: removed=%d active=%d grace=%d legacy=%d",
					rep.Removed, rep.KeptActive, rep.KeptGrace, rep.LegacyUnleased)
			}
		}
		if s.TurnReports != nil {
			if pruned, freed, err := s.TurnReports.PruneStored(s.cfg.Dir); err == nil && pruned > 0 {
				log.Printf("reports prune: removed=%d freed_bytes=%d", pruned, freed)
			}
		}
		s.maintainStoreRetention(ctx)
	}
	run()
	s.hostRuntime().maintainBotScratch(ctx)
	scratchTicker := time.NewTicker(time.Duration(capacity.BotScratchSweepSecondsLimit) * time.Second)
	defer scratchTicker.Stop()
	ticker := time.NewTicker(store.ReferenceImageSweepIntervalLimit)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		case <-scratchTicker.C:
			s.hostRuntime().maintainBotScratch(ctx)
		}
	}
}

func (s *runtimeState) maintainStoreRetention(ctx context.Context) {
	if s.Store == nil {
		return
	}
	cleaner := projectassistantstore.NewRetentionCleaner(s.Store.ProjectAssistantDatabase(), s.Store.ProjectAssistantReader())
	retention := time.Duration(store.DoneEffectRetentionSecondsLimit) * time.Second
	batch := store.RetentionPruneBatchLimit
	started := time.Now()
	var total projectassistantstore.RetentionReport
	for {
		if ctx.Err() != nil || time.Since(started) >= usagestore.BotProcessOpenBudgetLimit {
			break
		}
		rep, err := cleaner.RunPass(ctx, time.Now(), retention, batch)
		total.BackgroundWorkers += rep.BackgroundWorkers
		total.BackgroundTasks += rep.BackgroundTasks
		total.Events += rep.Events
		total.Receipts += rep.Receipts
		if err != nil {
			log.Printf("bot store retention prune failed: %v", err)
			break
		}
		if rep.BackgroundWorkers == 0 && rep.BackgroundTasks == 0 && rep.Events == 0 && rep.Receipts == 0 {
			break
		}
	}
	if total.BackgroundWorkers > 0 || total.BackgroundTasks > 0 || total.Events > 0 || total.Receipts > 0 {
		log.Printf("bot store retention prune: workers=%d tasks=%d events=%d receipts=%d took=%s",
			total.BackgroundWorkers, total.BackgroundTasks, total.Events, total.Receipts, time.Since(started).Round(time.Millisecond))
	}
}

type botScratchReadings struct {
	bytes, age capacity.Reading
	at         time.Time
}

func (s *hostRuntime) maintainBotScratch(ctx context.Context) {
	now := time.Now()
	usage, err := s.projectAssistantOutputs().MaintainScratch(ctx, now)
	reading := botScratchReadings{at: now, bytes: capacity.Reading{Known: err == nil},
		age: capacity.Reading{Known: err == nil, WindowSeconds: capacity.BotScratchRetentionSecondsLimit}}
	if err != nil {
		reading.bytes.Err = "Bot scratch scan or cleanup incomplete"
		reading.age.Err = reading.bytes.Err
	}
	var notes []string
	var names map[string]string
	if len(usage) > 0 {
		names = s.scratchBotNames(ctx)
	}
	for id, use := range usage {
		reading.bytes.Counters.Evicted += use.Removed
		if !use.Known {
			continue
		}
		name := names[id]
		if name == "" {
			name = id
		}
		notes = append(notes, fmt.Sprintf("%s (%d B)", name, use.Bytes))
		reading.bytes.Used = max(reading.bytes.Used, use.Bytes)
		if reading.age.OldestAt.IsZero() || !use.OldestAt.IsZero() && use.OldestAt.Before(reading.age.OldestAt) {
			reading.age.OldestAt = use.OldestAt
		}
	}
	if !reading.age.OldestAt.IsZero() {
		reading.age.Used = int64(max(0, now.Sub(reading.age.OldestAt)) / time.Second)
	}
	slices.Sort(notes)
	reading.bytes.Note = strings.Join(notes, ", ")
	if reading.bytes.Counters.Evicted > 0 {
		reading.bytes.Counters.LastActionAt = now
	}
	if previous := s.scratchReadings.Load(); previous != nil {
		if reading.bytes.Counters.LastActionAt.IsZero() {
			reading.bytes.Counters.LastActionAt = previous.bytes.Counters.LastActionAt
		}
		reading.bytes.Counters.Evicted += previous.bytes.Counters.Evicted
	}
	s.scratchReadings.Store(&reading)
}

func (s *hostRuntime) scratchBotNames(ctx context.Context) map[string]string {
	if s.Store == nil {
		return nil
	}
	rows, err := s.Store.ProjectAssistantReader().QueryContext(ctx,
		`SELECT machine, bot, json_extract(CAST(data AS TEXT), '$.Bot.name') FROM project_assistant_bots`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	names := make(map[string]string)
	for rows.Next() {
		var key pa.BotKey
		var name string
		if err := rows.Scan(&key.MachineID, &key.BotID, &name); err != nil {
			return names
		}
		names[projectassistantstore.ScratchIdentity(key)] = name
	}
	return names
}

// END
