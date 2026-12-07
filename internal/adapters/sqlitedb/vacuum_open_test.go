package sqlitedb

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestVacuumOnOpenPreservesPagesUntilDiskCanFitTheCopy(t *testing.T) {
	db := openTestDB(t, t.TempDir(), WithSchema(`CREATE TABLE payloads (body BLOB)`))
	writer := db.Writer()
	if err := ApplyDDL(writer,
		`INSERT INTO payloads VALUES (zeroblob(512 * 1024))`,
		`DELETE FROM payloads`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
	); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(db.Dir(), DBFile)
	before, err := sqliteDiskBytes(path)
	if err != nil {
		t.Fatal(err)
	}
	unknown := errors.New("disk space unavailable")
	for _, check := range []struct {
		free   int64
		err    error
		reason string
	}{
		{0, unknown, "disk_space_unknown"},
		{2 * before, nil, "insufficient_disk_space"},
	} {
		out := VacuumOnOpen(writer, path, 1, func(dir string) (int64, error) {
			if dir != db.Dir() {
				t.Errorf("disk space checked in %q; want %q", dir, db.Dir())
			}
			return check.free, check.err
		})
		if out.Vacuumed || out.SkippedReason != check.reason || out.FreeBytes == 0 || out.Err != check.err {
			t.Fatalf("wrong outcome with disk=%d, err=%v: %+v", check.free, check.err, out)
		}
	}
	out := VacuumOnOpen(writer, path, 1, func(string) (int64, error) { return 10 * before, nil })
	after, err := sqliteDiskBytes(path)
	if !out.Vacuumed || out.Err != nil || err != nil || after >= before {
		t.Fatalf("vacuum = %+v; disk bytes %d to %d, %v", out, before, after, err)
	}
	readValue(t, writer.QueryRow("PRAGMA freelist_count"), 0)
}
