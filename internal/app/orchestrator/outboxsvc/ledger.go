package outboxsvc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

var ErrLedgerStoreUnavailable = errors.New("orchestrator ledger store unavailable")

type LedgerTaskReader interface {
	BrokerTaskTally(context.Context) (ledger.BrokerTally, error)
	BrokerTaskHeads(context.Context) ([]ledger.BrokerHead, error)
	BrokerTaskHeadsSince(context.Context, time.Time) ([]ledger.BrokerHead, error)
	BrokerTaskRecords(context.Context, []string) (map[string]ledger.BrokerRow, error)
	BrokerNoticesFor(context.Context, []string) (map[string]ledger.BrokerNotice, error)
}

type LedgerNoticeReader interface {
	BrokerNotices(context.Context) (map[string]ledger.BrokerNotice, error)
}

type LedgerStore struct {
	Tasks   LedgerTaskReader
	Notices LedgerNoticeReader
}

// LedgerCodec describes the record's stored representation and the fields
// used by each history projection.
type LedgerCodec[R any] struct {
	Decode          func(json.RawMessage) (R, error)
	ID              func(R) string
	Terminal        func(R) bool
	ChildTerminalID func(R) string
	LandingPending  func(R) bool
	SetNotice       func(*R, *model.Notice)
}

// Unreadable is a stored row this daemon wrote and cannot decode.
//
// It is not a state a task moves through. It is what the row is called while
// nobody can say what it holds, and it is listed rather than skipped because
// "I could not read that task" and "there is no such task" are different
// sentences (docs/design-decisions.md D05 ②): the first time this broker met a
// row it could not read, it `continue`d past it, and the next dispatch with the
// same id upserted a new task over it. The columns lifted beside the record
// are still readable, so they are carried — they say where and whose the row
// was, never what it claims or how far it got.
type Unreadable struct {
	ID         string
	Project    string
	Repository string
	Assistant  string
	// StoredState is the state column as last written. It is a hint, not the
	// task's state: the record it summarised is the part that cannot be read.
	StoredState string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Cause       string
}

// snapshot is every task head this broker has read, each with the
// record decoded at that head's version, newest first.
//
// It is not a second copy of a fact. It is used only after the store's tally
// says the table is exactly what the snapshot was taken from, and a row is
// used from here only while the store still says it is at this version — so a
// reader holding one of these holds exactly what it would have read, minus
// the reading. Rows are never deleted from the table, so it is bounded by it.
//
// Bringing it up to date costs the tally, then the heads written since the
// last one it saw, then the records whose version moved (G33). A tally that
// still disagrees after that — a writer whose clock was behind, a migration
// that moved a version and not updated_at — falls back to every head. One
// whose clock was ahead does not: the heads are read from when the last
// tally was asked for, if that is earlier than the newest updated_at.
type snapshot[R any] struct {
	mu     sync.Mutex
	synced bool
	tally  ledger.BrokerTally
	rows   map[string]decodedRecord[R]
	// order is every id in rows, as BrokerTaskHeads orders them: newest
	// created first, then descending id.
	order []string
	// at is this machine's clock when the tally the snapshot holds was asked
	// for. A write stamped by an honest clock after it is stamped at or after
	// it, so sync looks from here when the newest updated_at is later —
	// which only a writer whose clock ran ahead can make it.
	at time.Time
}

type decodedRecord[R any] struct {
	head   ledger.BrokerHead
	record R
	err    error
	// row is the stored row an unreadable record came from, kept for its
	// lifted columns. Nil for a record that decoded.
	row *ledger.BrokerRow
}

// sync brings the snapshot up to the table. The caller holds l.mu.
func (l *snapshot[R]) sync(ctx context.Context, st LedgerStore, decode func(json.RawMessage) (R, error)) error {
	if st.Tasks == nil {
		return ErrLedgerStoreUnavailable
	}
	now := time.Now()
	tally, err := st.Tasks.BrokerTaskTally(ctx)
	if err != nil {
		return err
	}
	if l.synced && tally == l.tally {
		l.at = now
		return nil
	}
	if l.synced {
		// The earlier of the two, so a future updated_at costs re-reading
		// its own row, not every head until the clock reaches it.
		since := min(l.tally.Through, l.at.Unix())
		heads, err := st.Tasks.BrokerTaskHeadsSince(ctx, time.Unix(since, 0))
		if err != nil {
			return err
		}
		if err := l.merge(ctx, st, heads, false, decode); err != nil {
			return err
		}
		if l.tallied() == tally {
			l.tally, l.at = tally, now
			return nil
		}
	}
	heads, err := st.Tasks.BrokerTaskHeads(ctx)
	if err != nil {
		return err
	}
	if err := l.merge(ctx, st, heads, true, decode); err != nil {
		return err
	}
	// The tally of what was read, not of what was asked about first: a write
	// between the two is then a disagreement the next sync settles.
	l.tally, l.synced, l.at = l.tallied(), true, now
	return nil
}

// merge takes heads into the snapshot, fetching and decoding only the rows
// whose version it does not hold. With whole set, heads is every row, and
// the snapshot becomes exactly them.
func (l *snapshot[R]) merge(ctx context.Context, st LedgerStore, heads []ledger.BrokerHead, whole bool, decode func(json.RawMessage) (R, error)) error {
	stale := []string{}
	for _, h := range heads {
		if got, ok := l.rows[h.ID]; !ok || got.head.Version != h.Version {
			stale = append(stale, h.ID)
		}
	}
	fetched := map[string]ledger.BrokerRow{}
	if len(stale) > 0 {
		var err error
		if fetched, err = st.Tasks.BrokerTaskRecords(ctx, stale); err != nil {
			return err
		}
	}
	next := l.rows
	if whole || next == nil {
		next = make(map[string]decodedRecord[R], len(heads))
	}
	added := false
	for _, h := range heads {
		if row, ok := fetched[h.ID]; ok {
			r, err := decode(row.Record)
			// The row's own columns, which are newer than the head's if a
			// write landed between the two reads.
			d := decodedRecord[R]{record: r, err: err, head: ledger.BrokerHead{
				ID: row.ID, Project: row.Project, Repository: row.Repository, Assistant: row.Assistant,
				State: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Version: row.Version}}
			if err != nil {
				kept := row
				d.row = &kept
			}
			if _, ok := next[h.ID]; !ok {
				added = true
			}
			next[h.ID] = d
			continue
		}
		if got, ok := l.rows[h.ID]; ok && got.head.Version == h.Version {
			next[h.ID] = got
		}
		// Otherwise gone between the two reads: it is not in this snapshot,
		// and its tally will say so.
	}
	l.rows = next
	if whole {
		l.order = make([]string, 0, len(heads))
		for _, h := range heads {
			if _, ok := next[h.ID]; ok {
				l.order = append(l.order, h.ID)
			}
		}
		return nil
	}
	if added {
		l.order = l.order[:0]
		for id := range next {
			l.order = append(l.order, id)
		}
		sort.Slice(l.order, func(i, j int) bool {
			a, b := next[l.order[i]].head, next[l.order[j]].head
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.After(b.CreatedAt)
			}
			return a.ID > b.ID
		})
	}
	return nil
}

// tallied is the tally of the rows the snapshot holds.
func (l *snapshot[R]) tallied() ledger.BrokerTally {
	t := ledger.BrokerTally{Rows: int64(len(l.rows))}
	for _, d := range l.rows {
		t.Versions += d.head.Version
		if u := d.head.UpdatedAt.Unix(); u > t.Through {
			t.Through = u
		}
	}
	return t
}

// ledger reads every task this broker holds, each joined to its completion
// envelope, and names every row it could not decode.
//
// It is the whole history, and it is for the readers that need it. It costs
// what the snapshot's sync costs, plus every envelope and a Record for every
// row; the task list's first page reads TaskWindow instead. The long prose is
// never read here: a list shows titles, not instructions.
func (s *Service[R]) Ledger(ctx context.Context, st LedgerStore, codec LedgerCodec[R]) ([]R, []Unreadable, error) {
	if st.Tasks == nil || st.Notices == nil {
		return nil, nil, model.StoreError(ErrLedgerStoreUnavailable)
	}
	l := &s.snapshot
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.sync(ctx, st, codec.Decode); err != nil {
		return nil, nil, model.StoreError(err)
	}
	notices, err := st.Notices.BrokerNotices(ctx)
	if err != nil {
		return nil, nil, model.StoreError(err)
	}
	out := make([]R, 0, len(l.order))
	bad := []Unreadable{}
	for _, id := range l.order {
		d := l.rows[id]
		if d.err != nil {
			bad = append(bad, UnreadableRow(*d.row, d.err))
			continue
		}
		r := d.record
		if n, ok := notices[codec.ID(r)]; ok {
			codec.SetNotice(&r, NoticeOf(n))
		}
		out = append(out, r)
	}
	return out, bad, nil
}

// TaskWindow is what the task list's page shows of the ledger: every task
// not yet finished, every row that could not be decoded, and the newest
// finished tasks — not the whole history.
type TaskWindow[R any] struct {
	// Live is every readable task whose state is not terminal, newest first.
	Live []R
	// Finished is the newest finished tasks, newest first, at most as many
	// as were asked for.
	Finished []R
	// FinishedTotal is how many finished tasks the broker holds.
	FinishedTotal int
	Unreadable    []Unreadable
}

// TaskWindow reads the window the task list's page is cut from, with the
// newest finished tasks up to finished of them. Every Record in it is the one
// Records would have answered for that task, envelope included; what it does
// not do is build one for each of the thousands of tasks that finished
// before them, or read their envelopes.
func (s *Service[R]) TaskWindow(ctx context.Context, st LedgerStore, codec LedgerCodec[R], finished int) (TaskWindow[R], error) {
	if st.Tasks == nil {
		return TaskWindow[R]{}, model.StoreError(ErrLedgerStoreUnavailable)
	}
	l := &s.snapshot
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.sync(ctx, st, codec.Decode); err != nil {
		return TaskWindow[R]{}, model.StoreError(err)
	}
	out := TaskWindow[R]{Live: []R{}, Finished: []R{}, Unreadable: []Unreadable{}}
	ids := []string{}
	for _, id := range l.order {
		d := l.rows[id]
		switch {
		case d.err != nil:
			out.Unreadable = append(out.Unreadable, UnreadableRow(*d.row, d.err))
		case !codec.Terminal(d.record):
			out.Live = append(out.Live, d.record)
			ids = append(ids, id)
		default:
			out.FinishedTotal++
			if len(out.Finished) < finished {
				out.Finished = append(out.Finished, d.record)
				ids = append(ids, id)
			}
		}
	}
	notices, err := st.Tasks.BrokerNoticesFor(ctx, ids)
	if err != nil {
		return TaskWindow[R]{}, model.StoreError(err)
	}
	for _, rows := range [][]R{out.Live, out.Finished} {
		for i := range rows {
			if n, ok := notices[codec.ID(rows[i])]; ok {
				codec.SetNotice(&rows[i], NoticeOf(n))
			}
		}
	}
	return out, nil
}

// SessionTasks reads what the Session list's rows can be told by, and no
// more of the history: every task not yet finished, every task whose landing
// is still pending, every task whose child terminal is one of terminals, and
// every row that could not be decoded — in Records' order, each the Record
// Records would have answered.
//
// A finished task reaches a row only through its child terminal: the root a
// task names holds that Session open only while the task runs or while its
// landing is pending (Owed), and every other fact a row shows of a finished
// task is read through the terminal its child was in. What it does not do is
// build a Record and read the notice of every other task that ever finished.
func (s *Service[R]) SessionTasks(ctx context.Context, st LedgerStore, codec LedgerCodec[R], terminals []string) ([]R, []Unreadable, error) {
	onScreen := make(map[string]bool, len(terminals))
	for _, id := range terminals {
		onScreen[id] = true
	}
	if st.Tasks == nil {
		return nil, nil, model.StoreError(ErrLedgerStoreUnavailable)
	}
	l := &s.snapshot
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.sync(ctx, st, codec.Decode); err != nil {
		return nil, nil, model.StoreError(err)
	}
	out := []R{}
	bad := []Unreadable{}
	ids := []string{}
	for _, id := range l.order {
		d := l.rows[id]
		if d.err != nil {
			bad = append(bad, UnreadableRow(*d.row, d.err))
			continue
		}
		r := d.record
		if codec.Terminal(r) && !codec.LandingPending(r) && !onScreen[codec.ChildTerminalID(r)] {
			continue
		}
		out = append(out, r)
		ids = append(ids, id)
	}
	notices, err := st.Tasks.BrokerNoticesFor(ctx, ids)
	if err != nil {
		return nil, nil, model.StoreError(err)
	}
	for i := range out {
		if n, ok := notices[codec.ID(out[i])]; ok {
			codec.SetNotice(&out[i], NoticeOf(n))
		}
	}
	return out, bad, nil
}

func UnreadableRow(row ledger.BrokerRow, err error) Unreadable {
	return Unreadable{
		ID: row.ID, Project: row.Project, Repository: row.Repository, Assistant: row.Assistant,
		StoredState: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Cause: err.Error(),
	}
}
