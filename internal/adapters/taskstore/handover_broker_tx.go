package taskstore

import "github.com/sainteye/clawdline/internal/adapters/proposalstore"

// PutLinger records a tab owed a close, inside the transaction that settles
// its task. A second settlement of the same task cannot happen (it is
// terminal), so an existing row is left as it is.
func (t *Tx) PutLinger(l proposalstore.Linger) error {
	res, err := t.tx.ExecContext(t.ctx,
		`INSERT INTO broker_lingers (task_id, backend, pane, session, deadline, created_at)
		 VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(task_id) DO NOTHING`,
		l.Task, l.Backend, l.Pane, l.Session, l.Deadline.Unix(), l.CreatedAt.Unix())
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	t.wrote += n
	return nil
}
