// Package refusalmetricsstore implements refusalmetrics.Store over an
// owner-local SQLite database with DELETE journaling and bounded tables.
package refusalmetricsstore

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
)

const storageSchema = `
CREATE TABLE IF NOT EXISTS refusal_buckets (
	hour_ms    INTEGER NOT NULL,
	source     TEXT    NOT NULL,
	kind       TEXT    NOT NULL,
	status     INTEGER NOT NULL,
	code       TEXT    NOT NULL,
	target     TEXT    NOT NULL,
	caller     TEXT    NOT NULL,
	rule       TEXT    NOT NULL,
	count      INTEGER NOT NULL,
	last_at_ms INTEGER NOT NULL,
	PRIMARY KEY (hour_ms, source, kind, status, code, target, caller, rule)
);
CREATE INDEX IF NOT EXISTS idx_refusal_buckets_hour ON refusal_buckets(hour_ms);
CREATE TABLE IF NOT EXISTS refusal_recent (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	at_ms   INTEGER NOT NULL,
	source  TEXT    NOT NULL,
	kind    TEXT    NOT NULL,
	status  INTEGER NOT NULL,
	code    TEXT    NOT NULL,
	target  TEXT    NOT NULL,
	caller  TEXT    NOT NULL,
	rule    TEXT    NOT NULL,
	subject TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_refusal_recent_at ON refusal_recent(at_ms);
`

// Store is a SQLite-backed refusalmetrics.Store.
type Store struct {
	db     *sql.DB
	path   string
	limits map[string]int64
}

// Open opens or initializes the owner-local refusal metrics database under
// dir/refusal-metrics/history.sqlite using resolved capacity limits.
func Open(dir string, limits map[string]int64) (refusalmetrics.Store, error) {
	caps := refusalmetrics.HardLimits()
	for k, v := range limits {
		if v > 0 {
			caps[k] = v
		}
	}
	sub := filepath.Join(dir, "refusal-metrics")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(sub, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(sub, "history.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return nil, statErr
	}
	if info.Size() > 0 {
		var header [18]byte
		_, readErr := f.ReadAt(header[:], 0)
		if readErr != nil || string(header[:16]) != "SQLite format 3\x00" || binary.BigEndian.Uint16(header[16:]) != 4096 {
			_ = f.Close()
			return nil, refusalmetrics.ErrUnavailable
		}
	}
	_ = f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err != nil || info.Size() > caps["store"] {
		return nil, refusalmetrics.ErrUnavailable
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(e error) (refusalmetrics.Store, error) {
		_ = db.Close()
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout(caps))
	defer cancel()
	for _, stmt := range []string{
		"PRAGMA busy_timeout=0",
		"PRAGMA journal_mode=DELETE",
		"PRAGMA synchronous=FULL",
		"PRAGMA page_size=4096",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fail(err)
		}
	}
	var pageSize int64
	if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil || pageSize != 4096 || caps["store"] < pageSize {
		return fail(refusalmetrics.ErrUnavailable)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", caps["store"]/pageSize)); err != nil {
		return fail(err)
	}
	if _, err := db.ExecContext(ctx, storageSchema); err != nil {
		return fail(err)
	}
	return &Store{db: db, path: path, limits: caps}, nil
}

// Counts reports current bucket rows, recent rows, and file byte size. Each
// measurement is checked independently so a partial failure keeps its validity
// flag false rather than presenting an unreadable count as zero.
func (s *Store) Counts(ctx context.Context) (refusalmetrics.StoreCounts, error) {
	var out refusalmetrics.StoreCounts
	var firstErr error
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM refusal_buckets`).Scan(&out.BucketRows); err == nil {
		out.HasBucketRows = true
	} else if firstErr == nil {
		firstErr = err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM refusal_recent`).Scan(&out.RecentRows); err == nil {
		out.HasRecentRows = true
	} else if firstErr == nil {
		firstErr = err
	}
	if info, err := os.Stat(s.path); err == nil {
		out.StoreBytes = info.Size()
		out.HasStoreBytes = true
	} else if firstErr == nil {
		firstErr = err
	}
	return out, firstErr
}

// Flush prunes expired/excess rows, writes the batch (retrying once after
// emergency pruning on SQLITE_FULL), and returns refreshed counts measured
// under an independent bounded timeout context.
func (s *Store) Flush(ctx context.Context, batch []refusalmetrics.Event, nowMS int64) (refusalmetrics.StoreCounts, error) {
	// Prune in its own transaction before inserting so a full database can
	// commit freed pages instead of rolling back pruning along with the insert.
	if err := s.prune(ctx, nowMS, false); err != nil {
		return refusalmetrics.StoreCounts{}, err
	}
	if err := writeBatch(ctx, s.db, batch); err != nil {
		if !isStorageFullErr(err) {
			return refusalmetrics.StoreCounts{}, err
		}
		if pruneErr := s.prune(ctx, nowMS, true); pruneErr != nil {
			return refusalmetrics.StoreCounts{}, err
		}
		if retryErr := writeBatch(ctx, s.db, batch); retryErr != nil {
			return refusalmetrics.StoreCounts{}, retryErr
		}
	}
	_ = s.prune(ctx, nowMS, false)
	countCtx, cancel := context.WithTimeout(context.Background(), queryTimeout(s.limits))
	defer cancel()
	counts, _ := s.Counts(countCtx)
	return counts, nil
}

// Query computes bounded window totals, top groups/codes, timeline, and recent rows.
func (s *Store) Query(ctx context.Context, f refusalmetrics.Filter, startHourMS, endHourMS int64, topLimit int) (refusalmetrics.QueryResult, error) {
	out := refusalmetrics.QueryResult{
		Totals: refusalmetrics.Totals{
			BySource: map[string]int64{
				refusalmetrics.SourceHTTP:    0,
				refusalmetrics.SourceBotTool: 0,
				refusalmetrics.SourceCloud:   0,
			},
		},
		TopPermissions: []refusalmetrics.GroupRow{},
		TopErrors:      []refusalmetrics.GroupRow{},
		TopCodes:       []refusalmetrics.CodeRow{},
		Timeline:       []refusalmetrics.TimelinePoint{},
		Recent:         []refusalmetrics.RecentRow{},
	}

	whereSQL, args := buildBucketWhere(startHourMS, endHourMS, f.Source, f.Kind)
	var err error
	if err = queryTotals(ctx, s.db, whereSQL, args, &out.Totals); err != nil {
		return refusalmetrics.QueryResult{}, err
	}
	if f.Kind == "" || f.Kind == refusalmetrics.KindPermissionDenied {
		w, a := buildBucketWhere(startHourMS, endHourMS, f.Source, refusalmetrics.KindPermissionDenied)
		if out.TopPermissions, err = queryGroupRows(ctx, s.db, w, append(a, topLimit)); err != nil {
			return refusalmetrics.QueryResult{}, err
		}
	}
	if f.Kind == "" || f.Kind == refusalmetrics.KindError {
		w, a := buildBucketWhere(startHourMS, endHourMS, f.Source, refusalmetrics.KindError)
		if out.TopErrors, err = queryGroupRows(ctx, s.db, w, append(a, topLimit)); err != nil {
			return refusalmetrics.QueryResult{}, err
		}
	}
	if out.TopCodes, err = queryTopCodes(ctx, s.db, whereSQL, args, topLimit); err != nil {
		return refusalmetrics.QueryResult{}, err
	}
	if out.Timeline, err = queryTimeline(ctx, s.db, whereSQL, args, startHourMS, endHourMS, f.Hours); err != nil {
		return refusalmetrics.QueryResult{}, err
	}
	if out.Recent, err = queryRecent(ctx, s.db, startHourMS, f); err != nil {
		return refusalmetrics.QueryResult{}, err
	}
	return out, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func queryTimeout(limits map[string]int64) time.Duration {
	sec := limits["query_seconds"]
	if sec <= 0 {
		sec = refusalmetrics.MaxQuerySeconds
	}
	return time.Duration(sec) * time.Second
}

func isStorageFullErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database or disk is full") || strings.Contains(msg, "sqlite_full")
}

func writeBatch(ctx context.Context, db *sql.DB, batch []refusalmetrics.Event) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	upsert, err := tx.PrepareContext(ctx, `
		INSERT INTO refusal_buckets (hour_ms, source, kind, status, code, target, caller, rule, count, last_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT(hour_ms, source, kind, status, code, target, caller, rule) DO UPDATE SET
			count = refusal_buckets.count + 1,
			last_at_ms = CASE WHEN excluded.last_at_ms > refusal_buckets.last_at_ms THEN excluded.last_at_ms ELSE refusal_buckets.last_at_ms END
	`)
	if err != nil {
		return err
	}
	defer upsert.Close()

	insertRecent, err := tx.PrepareContext(ctx, `
		INSERT INTO refusal_recent (at_ms, source, kind, status, code, target, caller, rule, subject)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer insertRecent.Close()

	for _, e := range batch {
		atMS := e.At.UnixMilli()
		hMS := refusalmetrics.HourFloorMS(atMS)
		if _, err := upsert.ExecContext(ctx, hMS, e.Source, e.Kind, e.Status, e.Code, e.Target, e.Caller, e.Rule, atMS); err != nil {
			return err
		}
		if _, err := insertRecent.ExecContext(ctx, atMS, e.Source, e.Kind, e.Status, e.Code, e.Target, e.Caller, e.Rule, e.Subject); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) prune(ctx context.Context, nowMS int64, emergency bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	cutoffHourMS := refusalmetrics.HourFloorMS(nowMS) - (s.limits["hours"]-1)*3600*1000
	if _, err := tx.ExecContext(ctx, `DELETE FROM refusal_buckets WHERE hour_ms < ?`, cutoffHourMS); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM refusal_recent WHERE at_ms < ?`, cutoffHourMS); err != nil {
		return err
	}

	maxRecent := s.limits["recent_rows"]
	if emergency && maxRecent > 1 {
		maxRecent = maxRecent / 2
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM refusal_recent
		WHERE id NOT IN (SELECT id FROM refusal_recent ORDER BY id DESC LIMIT ?)
	`, maxRecent); err != nil {
		return err
	}

	var bucketCount int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM refusal_buckets`).Scan(&bucketCount); err != nil {
		return err
	}
	excess := bucketCount - s.limits["bucket_rows"]
	if emergency && bucketCount > 0 {
		drop := bucketCount / 4
		if drop < 1 {
			drop = 1
		}
		if drop > excess {
			excess = drop
		}
	}
	if excess > 0 {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM refusal_buckets
			WHERE rowid IN (SELECT rowid FROM refusal_buckets ORDER BY hour_ms ASC, last_at_ms ASC LIMIT ?)
		`, excess); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func buildBucketWhere(startHourMS, endHourMS int64, source, kind string) (string, []any) {
	parts := []string{"hour_ms >= ?", "hour_ms <= ?"}
	args := []any{startHourMS, endHourMS}
	if source != "" {
		parts = append(parts, "source = ?")
		args = append(args, source)
	}
	if kind != "" {
		parts = append(parts, "kind = ?")
		args = append(args, kind)
	}
	return strings.Join(parts, " AND "), args
}

func queryTotals(ctx context.Context, db *sql.DB, whereSQL string, args []any, totals *refusalmetrics.Totals) error {
	rows, err := db.QueryContext(ctx, `
		SELECT source, kind, COALESCE(SUM(count), 0)
		FROM refusal_buckets
		WHERE `+whereSQL+`
		GROUP BY source, kind
	`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var src, kind string
		var cnt int64
		if err := rows.Scan(&src, &kind, &cnt); err != nil {
			return err
		}
		totals.Total += cnt
		totals.BySource[src] += cnt
		if kind == refusalmetrics.KindPermissionDenied {
			totals.PermissionDenied += cnt
		} else {
			totals.Error += cnt
		}
	}
	return rows.Err()
}

func queryTopCodes(ctx context.Context, db *sql.DB, whereSQL string, args []any, topLimit int) ([]refusalmetrics.CodeRow, error) {
	codeArgs := append(append([]any(nil), args...), topLimit)
	rows, err := db.QueryContext(ctx, `
		SELECT code, kind, source, SUM(count) AS total_count, MAX(last_at_ms) AS last_at
		FROM refusal_buckets
		WHERE `+whereSQL+`
		GROUP BY code, kind, source
		ORDER BY total_count DESC, last_at DESC
		LIMIT ?
	`, codeArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []refusalmetrics.CodeRow{}
	for rows.Next() {
		var row refusalmetrics.CodeRow
		if err := rows.Scan(&row.Code, &row.Kind, &row.Source, &row.Count, &row.LastAtMS); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func queryTimeline(ctx context.Context, db *sql.DB, whereSQL string, args []any, startHourMS, endHourMS int64, hours int) ([]refusalmetrics.TimelinePoint, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT hour_ms,
		       COALESCE(SUM(CASE WHEN kind = 'permission_denied' THEN count ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN kind = 'error' THEN count ELSE 0 END), 0)
		FROM refusal_buckets
		WHERE `+whereSQL+`
		GROUP BY hour_ms
		ORDER BY hour_ms ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tlMap := map[int64]refusalmetrics.TimelinePoint{}
	for rows.Next() {
		var pt refusalmetrics.TimelinePoint
		if err := rows.Scan(&pt.HourMS, &pt.PermissionDenied, &pt.Error); err != nil {
			return nil, err
		}
		tlMap[pt.HourMS] = pt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]refusalmetrics.TimelinePoint, 0, hours)
	for h := startHourMS; h <= endHourMS; h += 3600 * 1000 {
		if pt, ok := tlMap[h]; ok {
			out = append(out, pt)
		} else {
			out = append(out, refusalmetrics.TimelinePoint{HourMS: h})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HourMS < out[j].HourMS })
	return out, nil
}

func queryRecent(ctx context.Context, db *sql.DB, fromMS int64, f refusalmetrics.Filter) ([]refusalmetrics.RecentRow, error) {
	parts := []string{"at_ms >= ?"}
	args := []any{fromMS}
	if f.Source != "" {
		parts = append(parts, "source = ?")
		args = append(args, f.Source)
	}
	if f.Kind != "" {
		parts = append(parts, "kind = ?")
		args = append(args, f.Kind)
	}
	args = append(args, f.RecentLimit)
	rows, err := db.QueryContext(ctx, `
		SELECT at_ms, source, kind, status, code, target, caller, rule, subject
		FROM refusal_recent
		WHERE `+strings.Join(parts, " AND ")+`
		ORDER BY at_ms DESC, id DESC
		LIMIT ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []refusalmetrics.RecentRow{}
	for rows.Next() {
		var row refusalmetrics.RecentRow
		if err := rows.Scan(&row.AtMS, &row.Source, &row.Kind, &row.Status, &row.Code, &row.Target, &row.Caller, &row.Rule, &row.Subject); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func queryGroupRows(ctx context.Context, db *sql.DB, whereSQL string, args []any) ([]refusalmetrics.GroupRow, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT source, kind, status, code, target, caller, rule, SUM(count) AS total_count, MAX(last_at_ms) AS last_at
		FROM refusal_buckets
		WHERE `+whereSQL+`
		GROUP BY source, kind, status, code, target, caller, rule
		ORDER BY total_count DESC, last_at DESC
		LIMIT ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []refusalmetrics.GroupRow{}
	for rows.Next() {
		var row refusalmetrics.GroupRow
		if err := rows.Scan(&row.Source, &row.Kind, &row.Status, &row.Code, &row.Target, &row.Caller, &row.Rule, &row.Count, &row.LastAtMS); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
