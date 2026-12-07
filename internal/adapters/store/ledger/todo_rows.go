package ledger

import (
	"database/sql"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// TodoRow is a to-do as stored: the rules' own value, and the compare-and-set
// counter a write must still find.
type TodoRow struct {
	work.Todo
	Version int64
}

// ErrNoTodo is "no to-do has that id". It is distinct from a read that failed.
var ErrNoTodo = errors.New("no such to-do")

const TodoColumns = `id, COALESCE(work_id, ''), owner_session, owner_assistant, origin, COALESCE(task_id, ''),
  project, title, state, reason, COALESCE(handed_to, ''), created_at, updated_at,
  COALESCE(handed_off_at, 0), COALESCE(closed_at, 0), version`

func ScanTodo(sc Scanner) (TodoRow, error) {
	var r TodoRow
	var origin, state string
	var created, updated, handed, closed int64
	err := sc.Scan(&r.ID, &r.WorkID, &r.Owner, &r.OwnerAssistant, &origin, &r.Task, &r.Project, &r.Title,
		&state, &r.Reason, &r.HandedTo, &created, &updated, &handed, &closed, &r.Version)
	if err == sql.ErrNoRows {
		return TodoRow{}, ErrNoTodo
	}
	if err != nil {
		return TodoRow{}, err
	}
	r.Origin, r.State = work.TodoOrigin(origin), work.TodoState(state)
	r.CreatedAt, r.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	r.HandedOffAt, r.ClosedAt = UnixOrZero(handed), UnixOrZero(closed)
	return r, nil
}

func UnixOrZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}

func ZeroOrUnix(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Unix()
}

func EmptyOrNull(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func UnixOrZeroTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func TimeOrZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}
