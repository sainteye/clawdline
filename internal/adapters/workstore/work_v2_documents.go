package workstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// AddDocument inserts a new document. The limit counts every document but the
// item's one completion_report, which always has its own place: a second one
// is a revision (ReviseDocument), never a second row.
func (t *DocumentTx) AddDocument(d work.DocumentV2) error {
	var n int64
	if d.Role == work.DocumentCompletionReport {
		if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_documents WHERE work_id=? AND role=?`,
			d.WorkID, work.DocumentCompletionReport).Scan(&n); err != nil {
			return err
		} else if n >= 1 {
			return domainledger.ErrWorkV2DocsFull
		}
	} else if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_documents WHERE work_id=? AND role<>?`,
		d.WorkID, work.DocumentCompletionReport).Scan(&n); err != nil {
		return err
	} else if n >= t.s.policy.Documents {
		return domainledger.ErrWorkV2DocsFull
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_documents
    (id,work_id,role,title,body,reference,position,version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.WorkID, d.Role, d.Title, d.Body, d.Reference, d.Position, d.Version, d.CreatedAt.Unix(), d.UpdatedAt.Unix())
	if err == nil {
		t.wrote++
	}
	return err
}

// RevisableDocument is the document a write with this role and title would
// revise in place: the item's completion_report whatever its title, otherwise
// the one with the same role and title. The earliest wins when an older store
// holds duplicates. The caller keeps plan, plan_review and the review
// boundary away from it (work.DocumentRevisable).
func (t *DocumentTx) RevisableDocument(workID, role, title string) (work.DocumentV2, bool, error) {
	q, args := `SELECT id,work_id,role,title,body,reference,position,version,created_at,updated_at
    FROM work_v2_documents WHERE work_id=? AND role=? AND title=? ORDER BY created_at,rowid LIMIT 1`,
		[]any{workID, role, title}
	if role == work.DocumentCompletionReport {
		q, args = `SELECT id,work_id,role,title,body,reference,position,version,created_at,updated_at
    FROM work_v2_documents WHERE work_id=? AND role=? ORDER BY created_at,rowid LIMIT 1`, []any{workID, role}
	}
	var d work.DocumentV2
	var created, updated int64
	err := t.tx.QueryRowContext(t.ctx, q, args...).Scan(&d.ID, &d.WorkID, &d.Role, &d.Title, &d.Body,
		&d.Reference, &d.Position, &d.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return work.DocumentV2{}, false, nil
	}
	if err != nil {
		return work.DocumentV2{}, false, err
	}
	d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return d, true, nil
}

// ReviseDocument replaces one document's title, body, reference and position
// and stores its new version, keeping its id and creation time. It never
// counts against the limit: the row is already there.
func (t *DocumentTx) ReviseDocument(d work.DocumentV2) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_documents SET title=?,body=?,reference=?,position=?,
    version=?,updated_at=? WHERE id=? AND work_id=?`, d.Title, d.Body, d.Reference, d.Position, d.Version,
		d.UpdatedAt.Unix(), d.ID, d.WorkID)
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

// ItemDocument is one document of one item, with whether it is the item's
// latest plan, read inside the transaction that may delete it. A document of
// another item is not found.
func (t *DocumentTx) ItemDocument(workID, docID string) (work.DocumentV2, bool, bool, error) {
	var d work.DocumentV2
	var created, updated int64
	var latestPlan int
	err := t.tx.QueryRowContext(t.ctx, `SELECT d.id,d.work_id,d.role,d.title,d.body,d.reference,d.position,d.version,
      d.created_at,d.updated_at, d.role='plan' AND d.rowid=(SELECT p.rowid FROM work_v2_documents p
        WHERE p.work_id=d.work_id AND p.role='plan' ORDER BY p.created_at DESC, p.rowid DESC LIMIT 1)
    FROM work_v2_documents d WHERE d.id=? AND d.work_id=?`, docID, workID).Scan(&d.ID, &d.WorkID, &d.Role,
		&d.Title, &d.Body, &d.Reference, &d.Position, &d.Version, &created, &updated, &latestPlan)
	if errors.Is(err, sql.ErrNoRows) {
		return work.DocumentV2{}, false, false, nil
	}
	if err != nil {
		return work.DocumentV2{}, false, false, err
	}
	d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return d, latestPlan == 1, true, nil
}

// DeleteDocument removes a document and frees a slot on its item.
func (t *DocumentTx) DeleteDocument(workID, docID string) error {
	res, err := t.tx.ExecContext(t.ctx, `DELETE FROM work_v2_documents WHERE id=? AND work_id=?`, docID, workID)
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

// PlanDocuments includes the review boundary declarations in the same
// insertion order as plans and reviews. Seconds tie, so rowid breaks it. A
// plan_review carries its reference, the review task whose receipt the
// planning gate reads.
func (t *DocumentTx) PlanDocuments(workID string) ([]work.DocumentV2, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT role, title, body, reference, created_at FROM work_v2_documents
    WHERE work_id=? AND (role IN ('plan','plan_review') OR
      (role='other' AND title=?)) ORDER BY created_at, rowid`, workID,
		work.ReviewBoundaryTitle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DocumentV2{}
	for rows.Next() {
		var d work.DocumentV2
		var created int64
		if err := rows.Scan(&d.Role, &d.Title, &d.Body, &d.Reference, &created); err != nil {
			return nil, err
		}
		d.WorkID, d.CreatedAt = workID, time.Unix(created, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}

// PlanReviewDocument is the plan_review an item already holds for one review
// task, read inside the transaction that would otherwise add a second. The
// earliest wins when an older store holds duplicates.
func (t *DocumentTx) PlanReviewDocument(workID, reference string) (work.DocumentV2, bool, error) {
	var d work.DocumentV2
	var created, updated int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT id,work_id,role,title,body,reference,position,version,created_at,updated_at
    FROM work_v2_documents WHERE work_id=? AND role='plan_review' AND reference=? ORDER BY created_at,rowid LIMIT 1`,
		workID, reference).Scan(&d.ID, &d.WorkID, &d.Role, &d.Title, &d.Body, &d.Reference, &d.Position,
		&d.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return work.DocumentV2{}, false, nil
	}
	if err != nil {
		return work.DocumentV2{}, false, err
	}
	d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return d, true, nil
}

// BrokerTask reads one broker task inside a work transaction: the store has
// one connection, so a read beside the transaction would wait on it forever.
func (t *WorkV2Tx) BrokerTask(id string) (BrokerRow, error) {
	return ledger.ScanBroker(t.tx.QueryRowContext(t.ctx, `SELECT `+ledger.BrokerColumns+` FROM broker_tasks WHERE id = ?`, id))
}

func (s *ItemStore) WorkV2Documents(ctx context.Context, workID string) ([]work.DocumentV2, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT id,work_id,role,title,body,reference,position,version,created_at,updated_at
    FROM work_v2_documents WHERE work_id=? ORDER BY position,id`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.DocumentV2{}
	for rows.Next() {
		var d work.DocumentV2
		var created, updated int64
		if err := rows.Scan(&d.ID, &d.WorkID, &d.Role, &d.Title, &d.Body, &d.Reference, &d.Position,
			&d.Version, &created, &updated); err != nil {
			return nil, err
		}
		d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (t *DocumentTx) AddImage(i work.ImageV2, data []byte) error {
	var count, itemBytes, totalBytes int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*),COALESCE(SUM(byte_count),0)
    FROM work_v2_images WHERE work_id=?`, i.WorkID).Scan(&count, &itemBytes); err != nil {
		return err
	}
	if count >= t.s.policy.Images {
		return domainledger.ErrWorkV2ImagesFull
	}
	if int64(len(data)) > t.s.policy.ImageItemBytes-itemBytes {
		return domainledger.ErrWorkV2ImageBytesFull
	}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT
    COALESCE((SELECT SUM(byte_count) FROM work_v2_images),0) +
    COALESCE((SELECT SUM(byte_count) FROM session_direct_todo_images),0)`).Scan(&totalBytes); err != nil {
		return err
	}
	if int64(len(data)) > t.s.policy.ImageStoreBytes-totalBytes {
		return domainledger.ErrWorkV2ImageBytesFull
	}
	sum, err := (&WorkV2Tx{t.workV2State}).addImageFile(imageRef{i.ID, i.MediaType}, data)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_images
    (id,work_id,title,media_type,sha256,byte_count,width,height,position,created_by,created_at)
    VALUES (?,?,?,?,?,?,?,?,?,?,?)`, i.ID, i.WorkID, i.Title, i.MediaType, sum, len(data), i.Width,
		i.Height, i.Position, i.CreatedBy, i.CreatedAt.Unix())
	if err == nil {
		t.wrote++
	}
	return err
}

// addImageFile writes a picture's file before its row is inserted, and
// remembers it so a transaction that does not commit takes it back.
func (t *WorkV2Tx) addImageFile(r imageRef, data []byte) (string, error) {
	sum, err := t.s.images.write(r, data)
	if err != nil {
		return "", err
	}
	t.added = append(t.added, r)
	return sum, nil
}

func scanWorkV2Image(sc scanner) (work.ImageV2, error) {
	var i work.ImageV2
	var created int64
	err := sc.Scan(&i.ID, &i.WorkID, &i.Title, &i.MediaType, &i.ByteCount, &i.Width, &i.Height,
		&i.Position, &i.CreatedBy, &created)
	if err != nil {
		return i, err
	}
	i.CreatedAt = time.Unix(created, 0)
	return i, nil
}

const workV2ImageColumns = `id,work_id,title,media_type,byte_count,width,height,position,created_by,created_at`

func (t *DocumentTx) Image(id string) (work.ImageV2, error) {
	return scanWorkV2Image(t.tx.QueryRowContext(t.ctx, `SELECT `+workV2ImageColumns+` FROM work_v2_images WHERE id=?`, id))
}

func (t *DocumentTx) DeleteImage(id string) error {
	r := imageRef{id: id}
	if err := t.tx.QueryRowContext(t.ctx, `SELECT media_type FROM work_v2_images WHERE id=?`, id).Scan(&r.mediaType); err != nil {
		return err
	}
	res, err := t.tx.ExecContext(t.ctx, `DELETE FROM work_v2_images WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return sql.ErrNoRows
	}
	t.wrote++
	t.dropped = append(t.dropped, r)
	return nil
}

func (s *MediaStore) WorkV2Images(ctx context.Context, workID string) ([]work.ImageV2, error) {
	rows, err := s.base.Reader().QueryContext(ctx, `SELECT `+workV2ImageColumns+`
    FROM work_v2_images WHERE work_id=? ORDER BY position,id`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.ImageV2{}
	for rows.Next() {
		i, err := scanWorkV2Image(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// WorkV2ImageBytes returns a durable Board or Session-to-do reference image
// without exposing the database or the picture files to the HTTP layer.
//
// The media type is the one recorded with the row: image/png, or image/jpeg
// for a photograph stored since photographs stayed JPEG. A row whose file is
// gone or is not the bytes it recorded answers ErrReferenceImageMissing or
// ErrReferenceImageMismatch, with ok true: the image exists and cannot be read.
func (s *MediaStore) WorkV2ImageBytes(ctx context.Context, id string) ([]byte, string, bool, error) {
	if err := reading(); err != nil {
		return nil, "", false, err
	}
	r, byteCount, sum, ok, err := s.referenceImage(ctx, id)
	if !ok || err != nil {
		return nil, "", ok, err
	}
	data, err := s.images.read(r, byteCount, sum)
	return data, r.mediaType, true, err
}

func (t *ItemTx) AddStep(s work.StepV2) error {
	var n int64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM work_v2_steps WHERE work_id=?`, s.WorkID).Scan(&n); err != nil {
		return err
	} else if n >= t.s.policy.Steps {
		return domainledger.ErrWorkV2StepsFull
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO work_v2_steps
    (id,work_id,title,done,position,created_by,completed_by,created_at,completed_at,version,cancelled_at,cancelled_by,cancel_reason)
    VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, s.ID, s.WorkID, s.Title, s.Done, s.Position, s.CreatedBy, s.CompletedBy,
		s.CreatedAt.Unix(), ledger.ZeroOrUnix(s.CompletedAt), s.Version, ledger.ZeroOrUnix(s.CancelledAt), s.CancelledBy, s.CancelReason)
	if err == nil {
		t.wrote++
	}
	return err
}

func (t *ItemTx) Step(id string) (work.StepV2, error) {
	return scanWorkV2Step(t.tx.QueryRowContext(t.ctx, `SELECT id,work_id,title,done,position,created_by,completed_by,created_at,completed_at,version,cancelled_at,cancelled_by,cancel_reason
    FROM work_v2_steps WHERE id=?`, id))
}

func scanWorkV2Step(row scanner) (work.StepV2, error) {
	var st work.StepV2
	var created int64
	var completed, cancelled sql.NullInt64
	err := row.Scan(&st.ID, &st.WorkID, &st.Title, &st.Done, &st.Position,
		&st.CreatedBy, &st.CompletedBy, &created, &completed, &st.Version,
		&cancelled, &st.CancelledBy, &st.CancelReason)
	if err != nil {
		return st, err
	}
	st.CreatedAt = time.Unix(created, 0)
	if completed.Valid {
		st.CompletedAt = time.Unix(completed.Int64, 0)
	}
	if cancelled.Valid {
		st.CancelledAt = time.Unix(cancelled.Int64, 0)
	}
	return st, nil
}

func (t *ItemTx) Steps(workID string) ([]work.StepV2, error) {
	return queryWorkV2Steps(t.ctx, t.tx, workID)
}

func (t *ItemTx) PutStep(prev, next work.StepV2) error {
	res, err := t.tx.ExecContext(t.ctx, `UPDATE work_v2_steps SET title=?,done=?,position=?,completed_by=?,completed_at=?,cancelled_at=?,cancelled_by=?,cancel_reason=?,version=version+1
    WHERE id=? AND version=?`, next.Title, next.Done, next.Position, next.CompletedBy, ledger.ZeroOrUnix(next.CompletedAt), ledger.ZeroOrUnix(next.CancelledAt), next.CancelledBy, next.CancelReason, prev.ID, prev.Version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	t.wrote++
	t.changes = append(t.changes, domainledger.WorkV2Change{Step: true, PrevStep: prev, NextStep: next})
	return nil
}

func (s *ItemStore) WorkV2Steps(ctx context.Context, workID string) ([]work.StepV2, error) {
	return queryWorkV2Steps(ctx, s.base.Reader(), workID)
}

func queryWorkV2Steps(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, workID string) ([]work.StepV2, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,work_id,title,done,position,created_by,completed_by,created_at,completed_at,version,cancelled_at,cancelled_by,cancel_reason
    FROM work_v2_steps WHERE work_id=? ORDER BY position,id`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.StepV2{}
	for rows.Next() {
		st, err := scanWorkV2Step(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}
