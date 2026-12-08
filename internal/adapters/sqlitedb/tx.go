package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"

	"modernc.org/sqlite"
)

// The write right (docs/design-decisions.md D08).
//
// A write is one `BEGIN IMMEDIATE` transaction: the read that decides, the
// decision and the write happen inside it, and SQLite's own lock is what keeps
// every other writer out — another goroutine, a CLI, a second daemon on the
// same file. It replaces the broker's in-process `writeMu`, which only ever
// held off writers in this process, while the upsert under it let anybody else
// write over a row without being stopped or noticed.
//
// Holding the write right is holding the only connection this handle has, so
// two rules come with it and both are enforced here rather than by naming:
//
//   - nothing inside the transaction may ask this store for anything else.
//     With one connection it would wait for itself for ever; here it is
//     refused at once with ErrNestedWrite.
//   - nothing inside it may reach outside the process — a terminal, git, a
//     push. InsideWrite is how the callers that do those things find out they
//     are being asked to from inside a transaction, and refuse (the broker's
//     effect guard). The store's own I/O is not "outside": it is what the lock
//     is protecting.

// ErrBusy is SQLite's "another connection holds the write lock", after this
// handle has waited busy_timeout for it. It says the store is contended, not
// broken: nothing was written, and the same request can be tried again.
var ErrBusy = domainreceipt.ErrBusy

var ErrConflict = ledger.ErrConflict

// ErrNestedWrite is a store call made from inside a write transaction's own
// callback. It would deadlock on the one connection; it is refused instead.
var ErrNestedWrite = errors.New("store call from inside a write transaction")

// busyTimeoutMS is D25's `busy_timeout=1000`: how long a writer waits for
// another connection's write lock before it is told ErrBusy.
const busyTimeoutMS = 1000

// Classify turns the driver's busy answer into ErrBusy, keeping its text.
func Classify(err error) error {
	if err == nil || errors.Is(err, ErrBusy) {
		return err
	}
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xff == 5 { // SQLITE_BUSY and its extended codes
		return fmt.Errorf("%w (%v)", ErrBusy, err)
	}
	msg := err.Error()
	if strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked") {
		return fmt.Errorf("%w (%v)", ErrBusy, err)
	}
	return err
}

// IsSQLiteError identifies driver failures, including previously classified contention.
func IsSQLiteError(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) || errors.Is(Classify(err), ErrBusy)
}

func InsideWrite() bool { return ports.InsideWrite() }

// Write runs fn as one write transaction and records what it cost. fn answers
// how many rows it changed; zero means it wrote nothing, and a transaction
// that wrote nothing is rolled back rather than committed.
func (d *DB) Write(ctx context.Context, fn func(tx *sql.Tx) (int64, error)) error {
	if InsideWrite() {
		return ErrNestedWrite
	}
	return d.TimedWrite(func() (int64, error) {
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			return 0, Classify(err)
		}
		defer tx.Rollback()
		n, err := func() (int64, error) {
			leave := ports.EnterWrite()
			defer leave()
			return fn(tx)
		}()
		if err != nil {
			return 0, Classify(err)
		}
		if n == 0 {
			return 0, nil
		}
		if err := tx.Commit(); err != nil {
			return 0, Classify(err)
		}
		return n, nil
	})
}

// WriteStatement runs one data change and returns its committed row count.
func (d *DB) WriteStatement(ctx context.Context, statement string, args ...any) (int64, error) {
	var rows int64
	err := d.Write(ctx, func(tx *sql.Tx) (int64, error) {
		result, err := tx.ExecContext(ctx, statement, args...)
		if err != nil {
			return 0, err
		}
		rows, err = result.RowsAffected()
		return rows, err
	})
	if err != nil {
		return 0, err
	}
	return rows, nil
}

// Reading refuses a read made from inside a write callback, which would wait
// on this handle's one connection for ever.
func Reading() error {
	if InsideWrite() {
		return ErrNestedWrite
	}
	return nil
}
