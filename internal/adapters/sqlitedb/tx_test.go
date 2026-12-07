package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestWriteGuardsNestedCallsAndRollsBackZeroRows(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	dir := t.TempDir()
	db := openTestDB(t, dir, WithSchema(exampleSchema))
	other := openTestDB(t, dir)
	unexpected := func(*sql.Tx) (int64, error) {
		t.Error("nested callback ran")
		return 0, nil
	}

	err := db.Write(ctx, func(tx *sql.Tx) (int64, error) {
		if !InsideWrite() || !errors.Is(Reading(), ErrNestedWrite) {
			t.Error("write callback could not see its own guard")
		}
		for _, handle := range []*DB{db, other} {
			if err := handle.Write(ctx, unexpected); !errors.Is(err, ErrNestedWrite) {
				t.Errorf("nested Write = %v", err)
			}
		}
		_, err := tx.Exec("INSERT INTO entries VALUES (1)")
		return 0, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if InsideWrite() || Reading() != nil {
		t.Fatal("write guard remained active after return")
	}
	readValue(t, db.Reader().QueryRow("SELECT COUNT(*) FROM entries"), 0)
	if stats := db.Stats(); stats.Writes != 0 || stats.Failures != 0 {
		t.Fatalf("zero-row transaction was counted: %+v", stats)
	}
}

func TestWriteTakesTheSQLiteLockBeforeItsFirstRead(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := openTestDB(t, dir, WithSchema(exampleSchema))
	other := openTestDB(t, dir)
	tx, err := db.Writer().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	err = other.Write(ctx, func(*sql.Tx) (int64, error) {
		t.Error("second writer entered while the first held BEGIN IMMEDIATE")
		return 0, nil
	})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("competing Write = %v; want ErrBusy", err)
	}
	stats := other.Stats()
	if stats.Failures != 1 || stats.Busy != 1 || stats.Writes != 0 || stats.Failing {
		t.Fatalf("busy transaction was miscounted: %+v", stats)
	}
}

func TestWriteClearsTheGuardAfterACallbackPanics(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, t.TempDir(), WithSchema(exampleSchema))
	callbackPanic := errors.New("test callback panic")
	func() {
		defer func() {
			if got := recover(); got != callbackPanic {
				t.Errorf("panic = %v; want %v", got, callbackPanic)
			}
		}()
		_ = db.Write(ctx, func(tx *sql.Tx) (int64, error) {
			if _, err := tx.Exec("INSERT INTO entries VALUES (1)"); err != nil {
				return 0, err
			}
			panic(callbackPanic)
		})
	}()
	if InsideWrite() {
		t.Fatal("write guard remained active after the panic")
	}
	if err := db.Write(ctx, func(tx *sql.Tx) (int64, error) {
		_, err := tx.Exec("INSERT INTO entries VALUES (1)")
		return 1, err
	}); err != nil {
		t.Fatalf("write after recovered panic: %v", err)
	}
}

func TestClassifyPreservesUnrelatedErrors(t *testing.T) {
	dbErr := errors.New("database is locked")
	if err := Classify(dbErr); !errors.Is(err, ErrBusy) || Classify(err) != err {
		t.Errorf("SQLite lock text classified as %v", err)
	}
	if Classify(nil) != nil || Classify(ErrConflict) != ErrConflict {
		t.Fatal("classification changed an unrelated result")
	}
}
