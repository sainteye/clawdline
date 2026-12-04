package store

import (
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"time"
)

// openVacuumDiskFree measures available disk bytes for the directory holding
// the SQLite file; tests replace it to exercise low-disk and unknown-disk paths.
var openVacuumDiskFree = diskFree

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

// maybeVacuumOnOpen reclaims freelist pages across the whole main database when
// free bytes reach botProcessVacuumFree (64 MiB by default) and the filesystem
// has strictly more than 2x the current database+WAL size available. Low or
// unreadable free space skips VACUUM safely without interrupting Open.
func maybeVacuumOnOpen(db *sql.DB, dbPath string) OpenVacuumResult {
	start := time.Now()
	var out OpenVacuumResult
	var pages, pageSize int64
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&pages); err != nil {
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	if err := db.QueryRow(`PRAGMA page_size`).Scan(&pageSize); err != nil {
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	out.FreeBytes = pages * pageSize
	if out.FreeBytes < botProcessVacuumFree {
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
	avail, err := openVacuumDiskFree(filepath.Dir(dbPath))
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
	if _, err := db.Exec(`VACUUM`); err != nil {
		out.Err = err
		out.Took = time.Since(start)
		return out
	}
	out.Vacuumed = true
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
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

func logOpenVacuum(res OpenVacuumResult) {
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
