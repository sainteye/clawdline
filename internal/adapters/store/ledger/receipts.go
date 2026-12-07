package ledger

import (
	"context"
	"database/sql"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
)

// ReceiptKey names one request.
type ReceiptKey = domainreceipt.Key

// ReceiptAnswer is the answer a request receipt is completed with.
type ReceiptAnswer = domainreceipt.Answer

// ReceiptLimit is how many receipts one scope may hold inside its window. It
// is the register's `store.receipts` row: at it, a new request in that scope
// is refused with a Retry-After until the oldest receipt ages out.
const ReceiptLimit = 4096

// ReceiptWindow is how long a receipt answers a resend, unless its scope says
// otherwise (D03: 24 hours by default).
const ReceiptWindow = 24 * time.Hour

// completeReceipt files the answer to a request this handle holds, inside a
// transaction somebody else owns — the one that made the change the answer
// reports (D03).
func CompleteReceipt(ctx context.Context, tx *sql.Tx, owner string, k ReceiptKey, a ReceiptAnswer) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE request_receipts SET state = 'complete', status = ?, body = ?, completed_at = ?
		 WHERE scope = ? AND actor = ? AND key = ? AND state = 'pending' AND owner = ?`,
		a.Status, a.Body, time.Now().Unix(), k.Scope, k.Actor, k.Key, owner)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return sqlitedb.ErrConflict
	}
	return nil
}
