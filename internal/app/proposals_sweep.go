package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ——— The sweep ———

// Sweep lets every safe default whose wait is over stand — a proposal
// nobody answered stays with its to-dos, a decision nobody answered takes
// its default, a push that never recorded an outcome is unknown — and writes
// the digests that are due. Each change is decided again inside its write.
func (p *Participation) Sweep(ctx context.Context) error {
	now := p.now()
	var errs []error
	errs = append(errs, p.WithdrawProposals(ctx))
	due, err := p.Board.Store.DueProposals(ctx, now)
	errs = append(errs, err)
	for _, id := range due {
		errs = append(errs, p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
			prev, err := tx.Proposal(id)
			if err != nil {
				return err
			}
			next, ok := work.ExpireProposal(prev, now)
			if !ok {
				return nil
			}
			return tx.PutProposal(next, &prev, 0)
		}))
	}
	owed, err := p.Board.Store.DueDecisions(ctx, now)
	errs = append(errs, err)
	for _, id := range owed {
		var closed *DecisionClosure
		err := p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
			closed = nil
			prev, err := tx.Decision(id)
			if err != nil {
				return err
			}
			next, ok := work.DefaultDecision(prev, now)
			if !ok {
				return nil
			}
			if err := tx.PutDecision(next, &prev, 0); err != nil {
				return err
			}
			next.Version = prev.Version + 1
			closed, err = p.decisionMove(tx, next, "", nil, now)
			return err
		})
		if err == nil {
			p.tellClosed(ctx, closed)
		}
		errs = append(errs, err)
	}
	stale, err := p.Board.Store.StalePushes(ctx, now.Add(-stalePush))
	errs = append(errs, err)
	for _, id := range stale {
		errs = append(errs, p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
			prev, err := tx.Decision(id)
			if err != nil || prev.Push != work.PushPending {
				return err
			}
			next := prev
			next.Push = work.PushUnknown
			return tx.PutDecision(next, &prev, 0)
		}))
	}
	_, err = p.RuleProposals(ctx)
	errs = append(errs, err)
	for _, kind := range []work.DigestKind{work.DigestDaily, work.DigestWeekly} {
		_, err := p.WriteDigest(ctx, kind)
		errs = append(errs, err)
	}
	for _, e := range errs {
		if e != nil && !errors.Is(e, store.ErrConflict) {
			return e
		}
	}
	return nil
}

// WithdrawProposals is the exit a proposal was missing: every pending one is
// re-decided against its own subject, and the ones whose question has stopped
// being a question are taken back with the fact that ended it
// (work.WithdrawProposal).
//
// It runs first in the sweep, before the expiry, so a question that is over
// leaves as what it is — withdrawn, with a reason — rather than waiting out
// seven days to be recorded as one a person ignored. Each row is decided
// again inside its own write, from the rows it was made from.
func (p *Participation) WithdrawProposals(ctx context.Context) error {
	ids, err := p.Board.Store.PendingProposals(ctx, withdrawLimit)
	if err != nil {
		return err
	}
	now := p.now()
	for _, id := range ids {
		err := p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
			prev, err := tx.Proposal(id)
			if err != nil {
				return err
			}
			facts, err := tx.SubjectOf(prev.WorkID)
			if err != nil {
				return err
			}
			next, ok := work.WithdrawProposal(prev, facts, now)
			if !ok {
				return nil
			}
			return tx.PutProposal(next, &prev, 0)
		})
		if err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	return nil
}

// RuleProposals is §6's "session to-do → board (promotion)": a line of work the
// rules find worth following is proposed without anybody calling anything —
// a design that waits for an agent to remember a call misses what 43.6% of
// runs missed (board-redesign §3.1). Such a proposal is never asked in a
// conversation: it waits in the "to confirm" area and the digest.
//
// A line is one whose tasks carry a work_id — every dispatch with a root is
// on one from its admission (lines.go) — that has no work item yet and whose
// to-do is still owed. Work that is over, landed or owing nothing, is never
// put in front of a person. A line is proposed only once its root has had
// the policy's RuleAfter to propose it itself: the root may ask in the
// conversation while the person is there, and a rule's proposal first would
// be the duplicate that takes that ask away. The gate's refusals stand: a
// line with no signal, or one already proposed, is left alone and nothing is
// written.
func (p *Participation) RuleProposals(ctx context.Context) (int, error) {
	lines, err := p.Board.Store.UnproposedLines(ctx, ruleLineLimit)
	if err != nil {
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}
	ids := make([]string, len(lines))
	for i, l := range lines {
		ids[i] = l.WorkID
	}
	bound, err := p.Board.Store.WorkTasks(ctx, ids)
	if err != nil {
		return 0, err
	}
	now := p.now()
	made := 0
	for _, l := range lines {
		// Decided from a read first, so a line with nothing to say costs no
		// write; decided again inside the write.
		facts, unknown := Facts(bound[l.WorkID])
		if unknown > 0 || l.Project == "" || l.Title == "" {
			continue
		}
		first := time.Time{}
		for _, f := range facts {
			if first.IsZero() || f.CreatedAt.Before(first) {
				first = f.CreatedAt
			}
		}
		if !work.RuleDue(first, p.Proposals, now) {
			continue
		}
		todos, err := p.Board.Store.TodosOfWork(ctx, l.WorkID)
		if err != nil {
			return made, err
		}
		if signals, _ := work.SignalsOf(facts, todos, nil, now); !work.RuleWorthy(signals) {
			// I1 on its own is every dispatch there is; the gate refuses it
			// too, and this saves the write that would be rolled back.
			continue
		}
		title := l.Title
		if utf8.RuneCountInString(title) > workTitleLimit {
			title = string([]rune(title)[:workTitleLimit])
		}
		if _, err := p.Propose(ctx, ProposalRequest{Session: l.Owner, WorkID: l.WorkID, TaskID: l.Task,
			Title: title, Project: l.Project, ByRule: true}, nil); err == nil {
			made++
		}
	}
	return made, nil
}

// ——— The digest ———

// DigestLine is one line of a digest: a work item, a proposal or a decision,
// what happened to it, and when.
type DigestLine struct {
	WorkID string `json:"work_id,omitempty"`
	ID     string `json:"id,omitempty"`
	Title  string `json:"title"`
	What   string `json:"what"`
	At     int64  `json:"at"`
}

// DigestSection is a total and at most digestLineLimit of its lines.
type DigestSection struct {
	Total int          `json:"total"`
	Lines []DigestLine `json:"lines"`
}

func (s *DigestSection) add(l DigestLine) {
	s.Total++
	if len(s.Lines) < digestLineLimit {
		s.Lines = append(s.Lines, l)
	}
}

func section() DigestSection { return DigestSection{Lines: []DigestLine{}} }

// DigestBody is what one digest says (board-redesign §8's Periodic and Planning
// rows): what finished, what went back to the Backlog, every automatic move
// (D2), what waits for a person, and — weekly — the Backlog nobody has looked
// at for thirty days, each asked about once, kept unless a person says so.
type DigestBody struct {
	Kind string `json:"kind"`
	Key  string `json:"key"`
	From int64  `json:"from"`
	To   int64  `json:"to"`

	Completed   DigestSection `json:"completed"`
	Landed      int           `json:"landed"`
	Stalled     DigestSection `json:"stalled"`
	FromBacklog DigestSection `json:"from_backlog"`
	Automatic   DigestSection `json:"automatic"`
	// MovesTruncated says the window held more moves than one digest reads;
	// the totals are then of the ones read.
	MovesTruncated bool `json:"moves_truncated"`

	ProposalsPending int64         `json:"proposals_pending"`
	ProposalsExpired DigestSection `json:"proposals_expired"`
	// ProposalsWithdrawn is what the server took back that day and why — the
	// only place a question that left on its own is said to have left.
	ProposalsWithdrawn DigestSection `json:"proposals_withdrawn"`
	DecisionsOpen      int64         `json:"decisions_open"`
	DecisionsDefaulted DigestSection `json:"decisions_defaulted"`
	AwaitingClosure    int           `json:"awaiting_closure"`
	// ClosureAsked is the deliveries this digest asks a person about, once;
	// seven days from here each closes as unconfirmed.
	ClosureAsked   DigestSection `json:"closure_asked"`
	HandedOffTodos int64         `json:"handed_off_todos"`

	// BacklogStale is the weekly digest's question: keep these? Kept unless a
	// person drops them.
	BacklogStale DigestSection `json:"backlog_stale"`
}

var errDigestWritten = errors.New("the digest is already written")

// WriteDigest writes the digest of kind due now, once: false when it is
// already written. The daily digest asks about each delivery that has waited
// three days to be closed, in the transaction that writes the digest, so a
// delivery is asked about exactly when a digest says it was.
func (p *Participation) WriteDigest(ctx context.Context, kind work.DigestKind) (bool, error) {
	now := p.now()
	key, from, to := work.DigestWindow(kind, now, p.Digests)
	if has, err := p.Board.Store.HasDigest(ctx, key); err != nil || has {
		return false, err
	}
	body := DigestBody{Kind: string(kind), Key: key, From: from.Unix(), To: to.Unix(),
		Stalled: section(), FromBacklog: section(), Automatic: section(), Completed: section(),
		ProposalsExpired: section(), ProposalsWithdrawn: section(), DecisionsDefaulted: section(),
		ClosureAsked: section(), BacklogStale: section()}
	candidates := []string{}
	if kind == work.DigestDaily {
		if err := p.daily(ctx, &body, from, to); err != nil {
			return false, err
		}
		items, _, err := p.Board.Store.WorkBoard(ctx, "", now, workScanLimit)
		if err != nil {
			return false, err
		}
		for _, it := range items {
			if it.State == work.ItemAwaitingClosure {
				body.AwaitingClosure++
				candidates = append(candidates, it.ID)
			}
		}
	} else if err := p.weekly(ctx, &body, now); err != nil {
		return false, err
	}
	wrote := false
	err := p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
		for _, id := range candidates {
			it, err := tx.Item(id)
			if err != nil {
				return err
			}
			rows, err := tx.Tasks(id)
			if err != nil {
				return err
			}
			facts, unknown := Facts(rows)
			if unknown > 0 {
				continue
			}
			d := work.Derive(it, facts, p.Board.Policy, now)
			if !work.ClosureAskDue(it, d, p.Digests, now) {
				continue
			}
			c := work.ClosureAsked(it, key)
			if err := tx.Put(it, c.Apply(it, now), store.MoveOf(it.ID, c, now)); err != nil {
				return err
			}
			body.ClosureAsked.add(DigestLine{WorkID: it.ID, Title: it.Title, What: work.TriggerClosureAsked, At: now.Unix()})
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		ok, err := tx.PutDigest(store.DigestRow{Key: key, Kind: kind, From: from, To: to, Body: raw, CreatedAt: now},
			limitOr(p.DigestLimit, store.DigestKeepLimit))
		if err != nil {
			return err
		}
		if !ok {
			return errDigestWritten
		}
		wrote = true
		return nil
	})
	if errors.Is(err, errDigestWritten) {
		return false, nil
	}
	return wrote, err
}

// daily fills the day's facts: the moves made in the window, the proposals
// that expired and the decisions that took their default in it, and what
// waits now.
func (p *Participation) daily(ctx context.Context, b *DigestBody, from, to time.Time) error {
	st := p.Board.Store
	moves, total, err := st.MovesBetween(ctx, from, to, digestMoveLimit)
	if err != nil {
		return err
	}
	b.MovesTruncated = total > len(moves)
	for _, m := range moves {
		line := DigestLine{WorkID: m.WorkID, Title: m.Title, What: m.Trigger, At: m.At.Unix()}
		if work.Automatic(m.Actor) {
			b.Automatic.add(line)
		}
		switch {
		case m.Trigger == work.TriggerStalled || m.Trigger == work.TriggerMissed:
			b.Stalled.add(line)
		case m.From == work.PlaceBacklog && m.To == work.PlaceBoard:
			b.FromBacklog.add(line)
		}
		// Where it ended up, not where it came from: an item a person closes
		// as done elsewhere (BD-17) comes onto the board in the same move it
		// closes in, and it did finish that day.
		if m.State == work.ItemDone && m.To == work.PlaceBoard {
			b.Completed.add(line)
			if m.Trigger == work.TriggerLanded {
				b.Landed++
			}
		}
	}
	expired, err := st.ProposalsClosedBetween(ctx, work.ProposalExpired, from, to, digestLineLimit+1)
	if err != nil {
		return err
	}
	for _, e := range expired {
		b.ProposalsExpired.add(DigestLine{WorkID: e.WorkID, ID: e.ID, Title: e.Title, What: "expired",
			At: e.ExpiresAt.Unix()})
	}
	withdrawn, err := st.ProposalsClosedBetween(ctx, work.ProposalWithdrawn, from, to, digestLineLimit+1)
	if err != nil {
		return err
	}
	for _, e := range withdrawn {
		b.ProposalsWithdrawn.add(DigestLine{WorkID: e.WorkID, ID: e.ID, Title: e.Title, What: e.WithdrawnReason,
			At: e.WithdrawnAt.Unix()})
	}
	defaulted, err := st.DecisionsClosedBetween(ctx, work.DecisionDefaulted, from, to, digestLineLimit+1)
	if err != nil {
		return err
	}
	for _, d := range defaulted {
		b.DecisionsDefaulted.add(DigestLine{WorkID: d.WorkID, ID: d.ID, Title: d.Question, What: d.Answer,
			At: d.AnsweredAt.Unix()})
	}
	tally, err := st.ProposalTally(ctx)
	if err != nil {
		return err
	}
	b.ProposalsPending = tally.ByState[work.ProposalPending]
	counts, err := st.DecisionCounts(ctx)
	if err != nil {
		return err
	}
	b.DecisionsOpen = counts[work.DecisionOpen]
	b.HandedOffTodos, err = st.HandedOffTodos(ctx)
	return err
}

// weekly fills the Backlog question: planned items nobody has looked at for
// the window, less those an earlier weekly digest already asked about inside
// it.
func (p *Participation) weekly(ctx context.Context, b *DigestBody, now time.Time) error {
	st := p.Board.Store
	asked := map[string]bool{}
	earlier, err := st.Digests(ctx, work.DigestWeekly, 0, weeklyLookback)
	if err != nil {
		return err
	}
	for _, d := range earlier {
		if now.Sub(d.CreatedAt) >= p.Digests.BacklogStale {
			continue
		}
		var prev DigestBody
		if json.Unmarshal(d.Body, &prev) == nil {
			for _, l := range prev.BacklogStale.Lines {
				asked[l.WorkID] = true
			}
		}
	}
	items, err := st.StaleBacklog(ctx, now.Add(-p.Digests.BacklogStale), int(store.WorkOpenLimit))
	if err != nil {
		return err
	}
	for _, it := range items {
		if asked[it.ID] || !work.BacklogStale(it, p.Digests, now) {
			continue
		}
		b.BacklogStale.add(DigestLine{WorkID: it.ID, Title: it.Title, What: "keep?", At: it.PlacedAt.Unix()})
	}
	return nil
}

// DigestPage is one read of the digests.
type DigestPage struct {
	Rows []store.DigestRow
	Next string
}

// DigestList reads one page of digests, newest first.
func (p *Participation) DigestList(ctx context.Context, kind work.DigestKind, cursor string) (DigestPage, error) {
	var before int64
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || n <= 0 {
			return DigestPage{}, errCursor
		}
		before = n
	}
	rows, err := p.Board.Store.Digests(ctx, kind, before, WorkPageSize+1)
	if err != nil {
		return DigestPage{}, participationRefusal(err)
	}
	page := DigestPage{Rows: rows}
	if len(rows) > WorkPageSize {
		page.Rows = rows[:WorkPageSize]
		page.Next = strconv.FormatInt(page.Rows[len(page.Rows)-1].From.Unix(), 10)
	}
	return page, nil
}

// ——— Diagnostics ———

// ProposalCounts is /v1/diagnostics.proposals: what the server decided and
// what the sessions did, counted from the rows. Matched says every proposal
// the server let be asked was reported asked and none it said not to ask
// was; a difference is a briefing not followed, or an ask not yet reported.
type ProposalCounts struct {
	AskTrue     int64
	AskFalse    int64
	AskedInline int64
	Unprompted  int64
	Pending     int64
	Matched     bool
	Oldest      time.Time
}

// Counts reads the proposal counts.
func (p *Participation) Counts(ctx context.Context) (ProposalCounts, error) {
	t, err := p.Board.Store.ProposalTally(ctx)
	if err != nil {
		return ProposalCounts{}, err
	}
	return ProposalCounts{AskTrue: t.AskTrue, AskFalse: t.AskFalse, AskedInline: t.AskedInline,
		Unprompted: t.Unprompted, Pending: t.ByState[work.ProposalPending],
		Matched: t.AskedInline == t.AskTrue && t.Unprompted == 0, Oldest: t.OldestPending}, nil
}
