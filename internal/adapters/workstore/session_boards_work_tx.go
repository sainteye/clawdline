package workstore

import (
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	sb "github.com/sainteye/clawdline/internal/domain/sessionboard"
)

// TransferSessionBoards moves the still-active membership captured by the
// handoff. Old handoff records may list multiple boards. Deleting the sender
// first leaves room on a full board.
func (t *WorkV2Tx) TransferSessionBoards(project, from string, to sb.Actor, ids []string) error {
	for _, id := range ids {
		res, err := t.tx.ExecContext(t.ctx, `DELETE FROM session_board_members WHERE board=? AND actor=?
			AND EXISTS (SELECT 1 FROM session_boards WHERE id=? AND project=? AND archived_at=0)`, id, from, id, project)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		members, err := sessionstore.SessionBoardMembers(t.ctx, t.tx, id)
		if err != nil {
			return err
		}
		if err := sessionstore.InsertSessionBoardMembers(t.ctx, t.tx, id, members, []sb.Actor{to}); err != nil {
			return err
		}
		if _, err := t.tx.ExecContext(t.ctx, `UPDATE session_boards SET lead=? WHERE id=? AND lead=?`, to.ID, id, from); err != nil {
			return err
		}
		t.wrote++
	}
	return nil
}
