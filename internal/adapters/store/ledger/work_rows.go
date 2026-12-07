package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// WorkMove is one row of `moves`.
type WorkMove struct {
	Seq      int64
	WorkID   string
	From     work.Place
	To       work.Place
	State    work.ItemState
	Trigger  string
	Actor    string
	Evidence json.RawMessage
	At       time.Time
}

// ErrNoWork is "no work item has that id", distinct from a read that failed.
var ErrNoWork = errors.New("no such work item")

const WorkColumns = `w.id, w.project_id, w.title, COALESCE(w.acceptance, ''), w.created_at, w.created_by,
  w.placed_at, w.version,
  b.state, b.owner, b.commitment, b.cycle_since, b.evidence_at, b.asked_at, b.closed_reason, b.closed_at, b.start_on,
  k.state, k.rank, k.start_on, k.reviewed_at, k.dropped_at,
  (SELECT MIN(d.created_at) FROM decisions d WHERE d.work_id = w.id AND d.state = 'open')`

const WorkFrom = ` FROM work w LEFT JOIN board_items b ON b.work_id = w.id LEFT JOIN backlog k ON k.work_id = w.id`

func ScanWork(sc Scanner) (work.Item, error) {
	var it work.Item
	var created, placed int64
	var bState, bOwner, bCommit, bReason, bStart, kState, kStart sql.NullString
	var bSince, bEvidence, bAsked, bClosed, kRank, kReviewed, kDropped, decided sql.NullInt64
	err := sc.Scan(&it.ID, &it.Project, &it.Title, &it.Acceptance, &created, &it.CreatedBy, &placed, &it.Version,
		&bState, &bOwner, &bCommit, &bSince, &bEvidence, &bAsked, &bReason, &bClosed, &bStart,
		&kState, &kRank, &kStart, &kReviewed, &kDropped, &decided)
	if err == sql.ErrNoRows {
		return work.Item{}, ErrNoWork
	}
	if err != nil {
		return work.Item{}, err
	}
	it.CreatedAt, it.PlacedAt = time.Unix(created, 0), time.Unix(placed, 0)
	at := func(v sql.NullInt64) time.Time {
		if !v.Valid || v.Int64 == 0 {
			return time.Time{}
		}
		return time.Unix(v.Int64, 0)
	}
	// The oldest decision waiting for a person on this item (T4): read with
	// the item, never stored on it.
	it.DecisionSince = at(decided)
	switch {
	case bState.Valid:
		it.Place, it.State = work.PlaceBoard, work.ItemState(bState.String)
		it.Owner, it.Commitment = bOwner.String, work.Commitment(bCommit.String)
		it.Since, it.EvidenceAt, it.AskedAt = at(bSince), at(bEvidence), at(bAsked)
		it.ClosedReason, it.ClosedAt, it.StartOn = bReason.String, at(bClosed), bStart.String
	case kState.Valid:
		it.Place, it.State = work.PlaceBacklog, work.ItemState(kState.String)
		it.Rank, it.StartOn, it.ReviewedAt = kRank.Int64, kStart.String, at(kReviewed)
		if it.State == work.ItemDropped {
			it.ClosedReason, it.ClosedAt = work.ClosedDropped, at(kDropped)
		}
	default:
		it.Place = work.PlaceTodo
	}
	return it, nil
}

func QueryWork(ctx context.Context, db *sql.DB, query string, args ...any) ([]work.Item, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []work.Item{}
	for rows.Next() {
		it, err := ScanWork(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
