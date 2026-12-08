package store

import (
	"context"
	"database/sql"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
)

// botProcessVacuumFree is BotProcessVacuumFreeLimit, which a test raises.
var botProcessVacuumFree int64 = usagestore.BotProcessVacuumFreeLimit

// openBotProcessBacklog never stops Open: a failed cleanup leaves rows that
// nothing reads and is tried again at the next Open.
// openUpkeep is what Open does to the database after its schema: move the
// pictures still in it out to files, clear finished Bot turns' process, and
// run a disk-space-guarded VACUUM when freelist pages exceed the threshold.
func openUpkeep(db *sql.DB, images *workstore.MediaFiles, dbPath string) error {
	if err := images.Migrate(db); err != nil {
		return err
	}
	if !usagestore.OpenBotProcessBacklog(db) {
		log.Printf("store: skipped open VACUUM (backlog_unfinished): deferring compaction to a later Open")
		return nil
	}
	sqlitedb.LogOpenVacuum(sqlitedb.VacuumOnOpen(db, dbPath, botProcessVacuumFree, openVacuumDiskFree))
	return nil
}

// MaintainEvery prunes the events table and deletes what Open's budget left of
// finished Bot turns' process at once, then, on a clock until ctx ends, sweeps
// reference-image files no row names and prunes events again.
// Both are the store letting go of what nothing reads; one clock serves both.
func (s *Store) MaintainEvery(ctx context.Context, every time.Duration) {
	maintainSessionBoards(ctx, s.base, time.Now())
	if _, err := s.PruneEvents(ctx, time.Now()); err != nil && ctx.Err() == nil {
		log.Printf("store: the events prune failed: %v", err)
	}
	s.maintainHistoryRetention(ctx, time.Now())
	usagestore.NewResource(s.base).MaintainBotProcessBacklog()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			maintainSessionBoards(ctx, s.base, now)
			if _, err := s.Work.Media.SweepReferenceImages(ctx, now); err != nil && ctx.Err() == nil {
				log.Printf("store: the reference-image sweep failed: %v", err)
			}
			if _, err := s.PruneEvents(ctx, now); err != nil && ctx.Err() == nil {
				log.Printf("store: the events prune failed: %v", err)
			}
			s.maintainHistoryRetention(ctx, now)
		}
	}
}

func (s *Store) maintainHistoryRetention(ctx context.Context, now time.Time) {
	if _, err := s.PruneBrokerNotices(ctx, now); err != nil && ctx.Err() == nil {
		log.Printf("store: the broker_notices prune failed: %v", err)
	}
	if _, err := s.CompactMissingUsageTranscripts(ctx, now); err != nil && ctx.Err() == nil {
		log.Printf("store: the usage_transcripts compact failed: %v", err)
	}
	if _, _, err := s.Work.Workflow.PruneFailedWorkflows(ctx, now, WorkflowFailedRetentionSecondsLimit, RetentionPruneBatchLimit); err != nil && ctx.Err() == nil {
		log.Printf("store: the workflow prune failed: %v", err)
	}
}

func maintainSessionBoards(ctx context.Context, db *sqlitedb.DB, now time.Time) {
	if err := sessionstore.NewBoard(db).PruneSessionBoards(ctx, now); err != nil && ctx.Err() == nil {
		log.Printf("store: the session board prune failed: %v", err)
	}
}
