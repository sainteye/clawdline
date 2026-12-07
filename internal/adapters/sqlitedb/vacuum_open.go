package sqlitedb

import (
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"time"
)

// OpenVacuumResult records the outcome of the open-time conditional VACUUM pass.
type OpenVacuumResult struct {
	FreeBytes     int64
	DBBytes       int64
	DiskFreeBytes int64
	Vacuumed      bool
	SkippedReason string
	Err           error
	Took          time.Duration
}

// VacuumOnOpen reclaims freelist pages across the whole main database when
// free bytes reach threshold and the filesystem
// has strictly more than 2x the current database+WAL size available. Low or
// unreadable free space skips VACUUM safely without interrupting Open.
func VacuumOnOpen(db *sql.DB, dbPath string, threshold int64, diskFree func(string) (int64, error)) OpenVacuumResult {
	start := time.Now()
	var out OpenVacuumResult
	var err error
	out.FreeBytes, err = FreelistBytes(db)
	if err != nil {
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	if out.FreeBytes < threshold {
		out.SkippedReason = "below_threshold"
		out.Took = time.Since(start)
		return out
	}
	if dbPath == "" {
		out.SkippedReason = "path_unknown"
		out.Took = time.Since(start)
		return out
	}
	dbBytes, err := sqliteDiskBytes(dbPath)
	if err != nil {
		out.SkippedReason = "disk_space_unknown"
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	out.DBBytes = dbBytes
	if diskFree == nil {
		diskFree = DiskFree
	}
	avail, err := diskFree(filepath.Dir(dbPath))
	if err != nil || avail <= 0 {
		out.SkippedReason = "disk_space_unknown"
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	out.DiskFreeBytes = avail
	if out.DBBytes > 0 && avail/2 <= out.DBBytes {
		out.SkippedReason = "insufficient_disk_space"
		out.Took = time.Since(start)
		return out
	}
	if err := Vacuum(db); err != nil {
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	out.Vacuumed = true
	out.Took = time.Since(start)
	return out
}

func sqliteDiskBytes(dbPath string) (int64, error) {
	mainSt, err := os.Stat(dbPath)
	if err != nil {
		return 0, err
	}
	total := mainSt.Size()
	if walSt, err := os.Stat(dbPath + "-wal"); err == nil {
		total += walSt.Size()
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	return total, nil
}

// LogOpenVacuum reports a compaction or a skipped attempt worth noting.
func LogOpenVacuum(res OpenVacuumResult) {
	if res.Vacuumed {
		log.Printf("store: open VACUUM reclaimed %d free bytes (db=%d bytes, disk_free=%d bytes) in %s",
			res.FreeBytes, res.DBBytes, res.DiskFreeBytes, res.Took.Round(time.Millisecond))
		return
	}
	if res.SkippedReason == "insufficient_disk_space" || res.SkippedReason == "disk_space_unknown" {
		log.Printf("store: skipped open VACUUM (%s): free=%d bytes, db=%d bytes, disk_free=%d bytes, err=%v",
			res.SkippedReason, res.FreeBytes, res.DBBytes, res.DiskFreeBytes, res.Err)
		return
	}
	if res.Err != nil {
		log.Printf("store: open VACUUM failed (database keeps free pages): %v", res.Err)
	}
}

// FreelistBytes is the space still held by pages SQLite can reuse.
func FreelistBytes(db *sql.DB) (int64, error) {
	var pages, pageSize int64
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&pages); err != nil {
		return 0, err
	}
	if err := db.QueryRow(`PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0, err
	}
	return pages * pageSize, nil
}

// Vacuum compacts SQLite and asks it to truncate the WAL after success.
func Vacuum(db *sql.DB) error {
	if _, err := db.Exec(`VACUUM`); err != nil {
		return err
	}
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return nil
}
