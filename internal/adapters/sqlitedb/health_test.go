package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

func TestHealthSnapshotsAndCounters(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, t.TempDir(), WithSchema(exampleSchema))
	if h := db.SnapshotHealth(ctx); !h.Ready || h.Err != "" || h.Changes != 0 {
		t.Fatalf("initial health: %+v", h)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) (int64, error) {
		result, err := tx.Exec("INSERT INTO entries VALUES (1), (2)")
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}); err != nil {
		t.Fatal(err)
	}
	if h := db.SnapshotHealth(ctx); !h.Ready || h.Changes != 2 {
		t.Fatalf("health after the write: %+v", h)
	}
	if stats := db.Stats(); stats.Writes != 1 || stats.Rows != 2 || stats.Last.IsZero() || stats.Failures != 0 {
		t.Fatalf("write stats: %+v", stats)
	}

	db.RecordRead(1, 0)
	db.RecordRead(2, 4)
	if stats := db.ReadStats(); stats != (ReadStats{Records: 3, Texts: 4}) {
		t.Fatalf("read stats: %+v", stats)
	}
	db.RecordPrune(5)
	db.RecordPrune(2)
	if removed, last := db.PruneStats(); removed != 7 || last.IsZero() {
		t.Fatalf("prune stats: %d, %v", removed, last)
	}
	if reading := db.CapacityMeasure(db.Dir()); !reading.Known || reading.Used <= 0 || reading.Failing {
		t.Fatalf("database capacity: %+v", reading)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if h := db.SnapshotHealth(ctx); h.Ready || h.Err == "" {
		t.Fatalf("health after close: %+v", h)
	}
}

// A writer that lost a race wrote nothing and may try again; that is
// contention, not a disk that cannot be written, and it must not turn
// /v1/health red.
func TestContentionIsNotAStorageFailure(t *testing.T) {
	for _, err := range []error{ErrBusy, ErrConflict, ErrNestedWrite, context.Canceled,
		fmt.Errorf("wrapped: %w", ErrBusy), errors.New("a store's own refusal")} {
		if storageFailure(err) {
			t.Errorf("%v counted as a storage failure", err)
		}
	}
}
