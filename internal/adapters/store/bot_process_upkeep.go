package store

import (
	"database/sql"
	"log"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
)

// botProcessVacuumFree is BotProcessVacuumFreeLimit, which a test raises.
var botProcessVacuumFree int64 = BotProcessVacuumFreeLimit

// openBotProcessBacklog never stops Open: a failed cleanup leaves rows that
// nothing reads and is tried again at the next Open.
// openUpkeep is what Open does to the database after its schema: move the
// pictures still in it out to files, clear finished Bot turns' process, and
// run a disk-space-guarded VACUUM when freelist pages exceed the threshold.
func openUpkeep(db *sql.DB, images *imageFiles, dbPath string) error {
	if err := openReferenceImages(db, images); err != nil {
		return err
	}
	if !usagestore.OpenBotProcessBacklog(db) {
		log.Printf("store: skipped open VACUUM (backlog_unfinished): deferring compaction to a later Open")
		return nil
	}
	sqlitedb.LogOpenVacuum(sqlitedb.VacuumOnOpen(db, dbPath, botProcessVacuumFree, openVacuumDiskFree))
	return nil
}
