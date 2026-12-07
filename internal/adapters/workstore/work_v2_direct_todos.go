package workstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func scanDirectTodoV2(sc scanner) (work.DirectTodoV2, error) {
	var td work.DirectTodoV2
	var created int64
	var sent, read, completed, taken sql.NullInt64
	err := sc.Scan(&td.ID, &td.SessionID, &td.Text, &td.CreatedBy, &created, &sent, &read, &completed,
		&td.CompletedBy, &td.Version, &taken)
	if err == sql.ErrNoRows {
		return td, errors.New("no such direct todo")
	}
	if err != nil {
		return td, err
	}
	td.CreatedAt = time.Unix(created, 0)
	if sent.Valid {
		td.SentAt = time.Unix(sent.Int64, 0)
	}
	if read.Valid {
		td.ReadAt = time.Unix(read.Int64, 0)
	}
	if completed.Valid {
		td.CompletedAt = time.Unix(completed.Int64, 0)
	}
	if taken.Valid {
		td.TakenAt = time.Unix(taken.Int64, 0)
	}
	return td, nil
}

const directTodoV2Columns = `id,session_id,text,created_by,created_at,sent_at,read_at,completed_at,completed_by,version,taken_at`

func (t *TodoTx) CreateDirectTodo(td work.DirectTodoV2) error {
	return t.CreateDirectTodos([]work.DirectTodoV2{td})
}

// CreateDirectTodos adds every row or none: the open-row bound is checked
// against the whole batch before anything is written, so a batch that would
// cross it is refused whole. Rows keep the order they are given in; rows
// created in the same second are read back in insertion (rowid) order.
func (t *TodoTx) CreateDirectTodos(tds []work.DirectTodoV2) error {
	if len(tds) == 0 {
		return nil
	}
	var n int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM session_direct_todos
    WHERE session_id=? AND completed_at IS NULL`, tds[0].SessionID).Scan(&n); err != nil {
		return err
	} else if n+int64(len(tds)) > t.s.policy.DirectTodos {
		return ErrDirectTodoFull
	}
	for _, td := range tds {
		if td.SessionID != tds[0].SessionID {
			return errors.New("a direct to-do batch names one Session")
		}
		if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO session_direct_todos
    (id,session_id,text,created_by,created_at,read_at,version) VALUES (?,?,?,?,?,?,1)`,
			td.ID, td.SessionID, td.Text, td.CreatedBy, td.CreatedAt.Unix(), ledger.ZeroOrUnix(td.ReadAt)); err != nil {
			return err
		}
		t.wrote++
	}
	return nil
}

func (t *TodoTx) AddDirectTodoImage(i work.DirectTodoImageV2, data []byte) error {
	var count, todoBytes, totalBytes int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*),COALESCE(SUM(byte_count),0)
    FROM session_direct_todo_images WHERE todo_id=?`, i.TodoID).Scan(&count, &todoBytes); err != nil {
		return err
	}
	if count >= t.s.policy.Images {
		return ErrDirectTodoImagesFull
	}
	if int64(len(data)) > t.s.policy.ImageItemBytes-todoBytes {
		return ErrDirectTodoImageBytesFull
	}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT
    COALESCE((SELECT SUM(byte_count) FROM work_v2_images),0) +
    COALESCE((SELECT SUM(byte_count) FROM session_direct_todo_images),0)`).Scan(&totalBytes); err != nil {
		return err
	}
	if int64(len(data)) > t.s.policy.ImageStoreBytes-totalBytes {
		return ErrDirectTodoImageBytesFull
	}
	sum, err := (&WorkV2Tx{t.workV2State}).addImageFile(imageRef{i.ID, i.MediaType}, data)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO session_direct_todo_images
    (id,todo_id,title,media_type,sha256,byte_count,width,height,position,created_by,created_at)
    VALUES (?,?,?,?,?,?,?,?,?,?,?)`, i.ID, i.TodoID, i.Title, i.MediaType, sum, len(data), i.Width,
		i.Height, i.Position, i.CreatedBy, i.CreatedAt.Unix())
	if err == nil {
		t.wrote++
	}
	return err
}

func scanDirectTodoImageV2(sc scanner) (work.DirectTodoImageV2, error) {
	var i work.DirectTodoImageV2
	var created int64
	err := sc.Scan(&i.ID, &i.TodoID, &i.Title, &i.MediaType, &i.ByteCount, &i.Width, &i.Height,
		&i.Position, &i.CreatedBy, &created)
	if err != nil {
		return i, err
	}
	i.CreatedAt = time.Unix(created, 0)
	return i, nil
}

const directTodoImageV2Columns = `id,todo_id,title,media_type,byte_count,width,height,position,created_by,created_at`

func (s *MediaStore) DirectTodoV2Images(ctx context.Context, todoID string) ([]work.DirectTodoImageV2, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+directTodoImageV2Columns+`
    FROM session_direct_todo_images WHERE todo_id=? ORDER BY position,id`, todoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DirectTodoImageV2{}
	for rows.Next() {
		i, err := scanDirectTodoImageV2(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

type DirectTodoImagePayload struct {
	Image work.DirectTodoImageV2
	Data  []byte
}

// DirectTodoV2ImagePayloads is a to-do's pictures with their bytes, read from
// their files after the rows: one missing or mismatched file refuses the whole
// set (ErrReferenceImageMissing, ErrReferenceImageMismatch), since a to-do
// typed with a picture left out is not the to-do the person wrote.
func (s *MediaStore) DirectTodoV2ImagePayloads(ctx context.Context, todoID string) ([]DirectTodoImagePayload, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+directTodoImageV2Columns+`,sha256
    FROM session_direct_todo_images WHERE todo_id=? ORDER BY position,id`, todoID)
	if err != nil {
		return nil, err
	}
	out := []DirectTodoImagePayload{}
	var sums []string
	for rows.Next() {
		var p DirectTodoImagePayload
		var created int64
		var sum string
		if err := rows.Scan(&p.Image.ID, &p.Image.TodoID, &p.Image.Title, &p.Image.MediaType, &p.Image.ByteCount,
			&p.Image.Width, &p.Image.Height, &p.Image.Position, &p.Image.CreatedBy, &created, &sum); err != nil {
			rows.Close()
			return nil, err
		}
		p.Image.CreatedAt = time.Unix(created, 0)
		out = append(out, p)
		sums = append(sums, sum)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		data, err := s.images.read(imageRef{out[i].Image.ID, out[i].Image.MediaType}, out[i].Image.ByteCount, sums[i])
		if err != nil {
			return nil, err
		}
		out[i].Data = data
	}
	return out, nil
}

func (t *TodoTx) DirectTodo(id string) (work.DirectTodoV2, error) {
	return scanDirectTodoV2(t.tx.QueryRowContext(t.ctx, `SELECT `+directTodoV2Columns+`
    FROM session_direct_todos WHERE id=?`, id))
}

// OpenDirectTodos is every to-do this Session has not completed, oldest
// first, read inside the transaction that is about to take one. The Session's
// open rows are bounded by its direct to-do capacity.
func (t *TodoTx) OpenDirectTodos(session string) ([]work.DirectTodoV2, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+directTodoV2Columns+` FROM session_direct_todos
    WHERE session_id=? AND completed_at IS NULL ORDER BY created_at,rowid`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []work.DirectTodoV2
	for rows.Next() {
		td, err := scanDirectTodoV2(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, td)
	}
	return out, rows.Err()
}

// OpenDirectTodoTexts is the text of every to-do this Session has not
// completed, read inside the transaction that is about to add or reopen one.
func (t *TodoTx) OpenDirectTodoTexts(session string) ([]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT text FROM session_direct_todos
    WHERE session_id=? AND completed_at IS NULL`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, rows.Err()
}

func (t *TodoTx) PutDirectTodo(prev, next work.DirectTodoV2) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE session_direct_todos SET text=?,created_by=?,sent_at=?,read_at=?,completed_at=?,
    completed_by=?,taken_at=?,version=version+1 WHERE id=? AND version=?`, next.Text, next.CreatedBy,
		ledger.ZeroOrUnix(next.SentAt), ledger.ZeroOrUnix(next.ReadAt), ledger.ZeroOrUnix(next.CompletedAt), next.CompletedBy,
		ledger.ZeroOrUnix(next.TakenAt), prev.ID, prev.Version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	t.wrote++
	return nil
}

// DeleteDirectTodo deletes a to-do, and its pictures' rows with it by the
// cascade; their files go once the delete commits.
func (t *TodoTx) DeleteDirectTodo(id, session string) (bool, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT i.id,i.media_type FROM session_direct_todo_images i
    JOIN session_direct_todos d ON d.id=i.todo_id WHERE d.id=? AND d.session_id=?`, id, session)
	if err != nil {
		return false, err
	}
	var pictures []imageRef
	for rows.Next() {
		var r imageRef
		if err := rows.Scan(&r.id, &r.mediaType); err != nil {
			rows.Close()
			return false, err
		}
		pictures = append(pictures, r)
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	res, err := t.tx.ExecContext(t.ctx, `DELETE FROM session_direct_todos WHERE id=? AND session_id=?`, id, session)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err == nil && n > 0 {
		t.wrote++
		t.dropped = append(t.dropped, pictures...)
	}
	return n > 0, err
}

func (s *TodoStore) DirectTodosV2(ctx context.Context, session string, includeCompleted bool, markRead bool, limit int) ([]work.DirectTodoV2, bool, error) {
	var out []work.DirectTodoV2
	var truncated bool
	stmt := `SELECT ` + directTodoV2Columns + ` FROM session_direct_todos WHERE session_id=?`
	if !includeCompleted {
		stmt += ` AND completed_at IS NULL`
		stmt += ` ORDER BY created_at,rowid LIMIT ?`
	} else {
		// Open work remains the actionable prefix in creation order. Completed
		// rows follow newest first so the bounded person view keeps the most
		// useful confirmations without hiding an old open row.
		stmt += ` ORDER BY completed_at IS NOT NULL,
        CASE WHEN completed_at IS NULL THEN created_at END,
        CASE WHEN completed_at IS NOT NULL THEN completed_at END DESC,rowid LIMIT ?`
	}
	read := func(q interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	}) error {
		rows, err := q.QueryContext(ctx, stmt, session, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			td, err := scanDirectTodoV2(rows)
			if err != nil {
				return err
			}
			out = append(out, td)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out) > limit {
			out, truncated = out[:limit], true
		}
		return nil
	}
	if !markRead {
		err := read(s.base.Reader())
		return out, truncated, err
	}
	err := (&ItemStore{s.repository}).WriteWorkV2(ctx, func(tx *WorkV2Tx) error {
		if err := read(tx.tx); err != nil {
			return err
		}
		now := time.Now().Unix()
		// read_at is a receipt, not an edit: it leaves the version a person's
		// edit or a delivery is checked against untouched.
		res, err := tx.tx.ExecContext(ctx, `UPDATE session_direct_todos SET read_at=?
      WHERE session_id=? AND completed_at IS NULL AND read_at IS NULL`, now, session)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			tx.wrote += n
			for n := range out {
				if out[n].ReadAt.IsZero() {
					out[n].ReadAt = time.Unix(now, 0)
				}
			}
		}
		return nil
	})
	return out, truncated, err
}

func (s *ItemStore) WorkV2Counts(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	for name, q := range map[string]string{
		"items": `SELECT COUNT(*) FROM work_v2_items`, "assignments": `SELECT COUNT(*) FROM work_v2_assignments`,
		"documents": `SELECT COUNT(*) FROM work_v2_documents`, "steps": `SELECT COUNT(*) FROM work_v2_steps`,
		"images": `SELECT COUNT(*) FROM work_v2_images`, "todo_images": `SELECT COUNT(*) FROM session_direct_todo_images`,
		"events": `SELECT COUNT(*) FROM work_v2_events`, "direct_todos": `SELECT COUNT(*) FROM session_direct_todos`,
		"proposals": `SELECT COUNT(*) FROM work_v2_proposals`,
	} {
		var n int64
		if err := s.base.Reader().QueryRowContext(ctx, q).Scan(&n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, nil
}

// WorkV2ProjectCount is the complete item count and the same open count the
// Board's "open" filter calls in progress. Keeping this aggregation in one
// store read lets the Projects catalog summarize every Project without one
// Board request per row.
type WorkV2ProjectCount struct {
	Items int64
	Open  int64
}

// WorkV2ProjectCounts groups the current work-system items by their canonical
// Project path. The start-place id stored by Work System v2 and the retired
// catalog's Project id use different namespaces, while both retain this path.
// Terminal work remains in Items, while Open excludes done and cancelled
// exactly as WorkV2Items(status="open") does.
func (s *ItemStore) WorkV2ProjectCounts(ctx context.Context) (map[string]WorkV2ProjectCount, error) {
	if err := reading(); err != nil {
		return nil, err
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT project_path,COUNT(*),
    SUM(CASE WHEN phase NOT IN ('done','cancelled') THEN 1 ELSE 0 END)
    FROM work_v2_items GROUP BY project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]WorkV2ProjectCount{}
	for rows.Next() {
		var projectPath string
		var count WorkV2ProjectCount
		if err := rows.Scan(&projectPath, &count.Items, &count.Open); err != nil {
			return nil, err
		}
		out[projectPath] = count
	}
	return out, rows.Err()
}

// WorkV2CapacityCounts returns the bounded cardinalities used by diagnostics.
// Per-owner bounds report the fullest owner rather than the total table.
func (s *ItemStore) WorkV2CapacityCounts(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{}
	queries := map[string]string{
		"open":        `SELECT COUNT(*) FROM work_v2_items WHERE closed_at IS NULL`,
		"planning":    `SELECT COUNT(*) FROM work_v2_items WHERE kind = 'plan' AND closed_at IS NULL`,
		"assignments": `SELECT COUNT(*) FROM work_v2_assignments`,
		"documents_per_item": `SELECT COALESCE(MAX(n),0) FROM (SELECT COUNT(*) n FROM work_v2_documents d
      JOIN work_v2_items i ON i.id=d.work_id WHERE d.role<>'completion_report' AND i.closed_at IS NULL GROUP BY d.work_id)`,
		"closed_documents_per_item": `SELECT COALESCE(MAX(n),0) FROM (SELECT COUNT(*) n FROM work_v2_documents d
      JOIN work_v2_items i ON i.id=d.work_id WHERE d.role<>'completion_report' AND i.closed_at IS NOT NULL GROUP BY d.work_id)`,
		"images_per_item": `SELECT COALESCE(MAX(n),0) FROM (
      SELECT COUNT(*) n FROM work_v2_images GROUP BY work_id
      UNION ALL SELECT COUNT(*) n FROM session_direct_todo_images GROUP BY todo_id)`,
		"image_bytes_max": `SELECT COALESCE(MAX(byte_count),0) FROM (
      SELECT byte_count FROM work_v2_images UNION ALL SELECT byte_count FROM session_direct_todo_images)`,
		"image_bytes_per_item": `SELECT COALESCE(MAX(n),0) FROM (
      SELECT SUM(byte_count) n FROM work_v2_images GROUP BY work_id
      UNION ALL SELECT SUM(byte_count) n FROM session_direct_todo_images GROUP BY todo_id)`,
		"image_bytes_total": `SELECT COALESCE(SUM(byte_count),0) FROM (
      SELECT byte_count FROM work_v2_images UNION ALL SELECT byte_count FROM session_direct_todo_images)`,
		"steps_per_item":         `SELECT COALESCE(MAX(n),0) FROM (SELECT COUNT(*) n FROM work_v2_steps GROUP BY work_id)`,
		"direct_todos":           `SELECT COALESCE(MAX(n),0) FROM (SELECT COUNT(*) n FROM session_direct_todos WHERE completed_at IS NULL GROUP BY session_id)`,
		"proposals":              `SELECT COUNT(*) FROM work_v2_proposals p WHERE state='pending' AND NOT EXISTS (SELECT 1 FROM discovery_findings f WHERE f.proposal_id=p.id)`,
		"root_landings_per_item": `SELECT COALESCE(MAX(n),0) FROM (SELECT COUNT(*) n FROM broker_root_landings GROUP BY work_id)`,
	}
	for name, query := range queries {
		var n int64
		if err := s.base.Reader().QueryRowContext(ctx, query).Scan(&n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, nil
}

// WorkV2ItemsAtDocumentLimit identifies the items behind a full document
// reading. Closed items remain visible for diagnosis, but cannot exhaust the
// capacity for an item that can still receive documents.
func (s *ItemStore) WorkV2ItemsAtDocumentLimit(ctx context.Context, closed bool) ([]string, error) {
	condition := "i.closed_at IS NULL"
	if closed {
		condition = "i.closed_at IS NOT NULL"
	}
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT i.id FROM work_v2_items i
      JOIN work_v2_documents d ON d.work_id=i.id
      WHERE d.role<>'completion_report' AND `+condition+`
      GROUP BY i.id HAVING COUNT(*) >= ? ORDER BY i.id LIMIT 4`, s.policy.Documents)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ResetWorkV1 deletes only the daemon's v1 work-system tables. It is never
// called by Open or migrate: the administrative HTTP/CLI boundary must first
// show and bind a dry-run confirmation to these counts.
func (s *BoardStore) WorkV1Counts(ctx context.Context) (map[string]int64, error) {
	counts := map[string]int64{}
	for _, table := range []string{"proposals", "decisions", "digests", "todos", "moves", "board_items", "backlog", "work"} {
		var exists int
		if err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&exists); err != nil {
			return nil, err
		}
		if exists == 0 {
			continue
		}
		var n int64
		if err := s.base.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			return nil, err
		}
		counts[table] = n
	}
	return counts, nil
}

func (s *BoardStore) ResetWorkV1(ctx context.Context) (map[string]int64, error) {
	counts := map[string]int64{}
	err := s.base.Write(ctx, func(tx *sql.Tx) (int64, error) {
		// V1 protected its move history from ordinary deletion. This explicit
		// administrative transaction removes and restores that guard around the
		// exact reset; no other writer can enter between BEGIN IMMEDIATE and
		// commit.
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS moves_no_delete`); err != nil {
			return 0, err
		}
		tables := []string{"proposals", "decisions", "digests", "todos", "moves", "board_items", "backlog", "work"}
		var wrote int64
		for _, table := range tables {
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&exists); err != nil {
				return 0, err
			}
			if exists == 0 {
				continue
			}
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
				return 0, err
			}
			counts[table] = n
			res, err := tx.ExecContext(ctx, `DELETE FROM `+table)
			if err != nil {
				return 0, fmt.Errorf("clear %s: %w", table, err)
			}
			if changed, _ := res.RowsAffected(); changed > 0 {
				wrote += changed
			}
		}
		if _, err := tx.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS moves_no_delete BEFORE DELETE ON moves
          BEGIN SELECT RAISE(ABORT, 'moves_append_only'); END`); err != nil {
			return 0, err
		}
		return wrote, nil
	})
	return counts, err
}

// WorkV2DoneSince is every Feature, Issue and Refactor that reached done at
// or after since, the newest first, at most limit; more says there were
// others. Epics and Plans are left out: their work is their children's.
func (s *ItemStore) WorkV2DoneSince(ctx context.Context, since time.Time, limit int) ([]work.ItemV2, bool, error) {
	if err := reading(); err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		return nil, false, fmt.Errorf("work v2 limit is required")
	}
	items, err := queryWorkV2(ctx, s.base.Reader(), `SELECT `+workV2Columns+` FROM work_v2_items
	  WHERE phase='done' AND closed_at >= ? AND kind IN ('feature','issue','refactor')
	  ORDER BY closed_at DESC, id DESC LIMIT ?`, since.Unix(), limit+1)
	if len(items) > limit {
		return items[:limit], true, err
	}
	return items, false, err
}

// HasPendingDirectTodos avoids terminal scans on ordinary, already-bound queues.
func (s *TodoStore) HasPendingDirectTodos(ctx context.Context) (bool, error) {
	var found bool
	err := s.base.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_direct_todos WHERE session_id LIKE 'pending:%')`).Scan(&found)
	return found, err
}

// BindDirectTodos moves the existing rows, including their image references and
// first-send reservations. A terminal identity is never a permanent Session id.
func (t *TodoTx) BindDirectTodos(from, to string) error {
	var source, target int
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM session_direct_todos WHERE session_id=? AND completed_at IS NULL`, from).Scan(&source); err != nil {
		return err
	}
	if source > 0 {
		if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM session_direct_todos WHERE session_id=? AND completed_at IS NULL`, to).Scan(&target); err != nil {
			return err
		}
		if int64(source+target) > t.s.policy.DirectTodos {
			return ErrDirectTodoFull
		}
	}
	res, err := t.tx.ExecContext(t.ctx, `UPDATE session_direct_todos SET session_id=? WHERE session_id=?`, to, from)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	t.wrote += n
	return err
}

// FirstTodoSend returns whether an irreversible first-send attempt exists and
// whether the terminal confirmed submission. A crash leaves an honest unknown.
func (t *TodoTx) FirstTodoSend(id string) (exists, submitted bool, err error) {
	err = t.tx.QueryRowContext(t.ctx, `SELECT submitted FROM session_direct_todo_first_sends WHERE todo_id=?`, id).Scan(&submitted)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	return err == nil, submitted, err
}

func (t *TodoTx) ReserveFirstTodoSend(id string) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO session_direct_todo_first_sends(todo_id) VALUES (?)`, id)
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *TodoTx) FinishFirstTodoSend(id string, unsent bool) error {
	query := `UPDATE session_direct_todo_first_sends SET submitted=1 WHERE todo_id=?`
	if unsent {
		query = `DELETE FROM session_direct_todo_first_sends WHERE todo_id=?`
	}
	_, err := t.tx.ExecContext(t.ctx, query, id)
	if err == nil {
		t.wrote++
	}
	return err
}
