package outboxsvc

import (
	"context"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// The manual path a dead letter needs, as the Swift app has it
// (RemoteServer.swift `/v1/orchestrator/completions`, `…/reconcile`).
//
// A notice goes to dead letter when eight attempts found nobody to
// acknowledge it. That is the end of the machine's patience, not of the
// person's: they can list what nobody acknowledged, fix what was wrong (the
// root was closed, or kept a menu open for an hour), and put an envelope back
// at the start of its ladder with its notice id kept, so the ACK it asks for
// is the one the root would have sent. Or they can acknowledge it themselves
// through the ordinary ACK route, which takes a dead letter as it takes any
// other state.

const (
	// reconcileBatch is the Swift app's per-call ceiling on re-arming.
	reconcileBatch = 25
	// completionsLookback is how far back `pending=false` reads acknowledged
	// envelopes (the Swift app's lookback_seconds).
	completionsLookback = 7 * 24 * time.Hour
	// CompletionsPage bounds one listing.
	CompletionsPage = 500
)

// Completion is one envelope with the task it announces.
type Completion[R any] struct {
	Record R
	Notice model.Notice
}

type NoticeReader interface {
	BrokerNotice(context.Context, string) (ledger.BrokerNotice, error)
}

type CompletionNoticeReader interface {
	CompletionNotices(context.Context, time.Time, bool, int) ([]ledger.BrokerNotice, error)
}

type CompletionReader struct {
	Notices NoticeReader
	Coord   CompletionNoticeReader
}

// Completions lists the completion ledger: every envelope nobody has
// acknowledged — dead letters included, which the Swift app's `pending=true`
// left out and which are the ones a person is looking for — or, with all,
// the acknowledged ones of the last week as well.
func Completions[R any](ctx context.Context, store CompletionReader, since time.Time, all bool,
	record func(context.Context, string) (R, error), unreadable func(string) R) ([]Completion[R], error) {
	rows, err := store.Coord.CompletionNotices(ctx, since.Add(-completionsLookback), all, CompletionsPage)
	if err != nil {
		return nil, model.StoreError(err)
	}
	out := make([]Completion[R], 0, len(rows))
	for _, n := range rows {
		r, err := record(ctx, n.TaskID)
		if err != nil {
			// Listed from the envelope alone: an envelope whose task cannot
			// be read is still an envelope nobody acknowledged.
			r = unreadable(n.TaskID)
		}
		out = append(out, Completion[R]{Record: r, Notice: *NoticeOf(n)})
	}
	return out, nil
}

// Rearm puts envelopes back at the start of their ladder: pending, zero
// attempts, due now, no error, notice id kept. Without includeDeadLetter only
// envelopes still on the ladder are touched — re-arming a dead letter is the
// person's decision, taken once its cause is fixed. At most reconcileBatch
// per call; limited says there were more.
func Rearm(ctx context.Context, store CompletionReader, taskID string, includeDeadLetter bool,
	now func() time.Time, move func(context.Context, string, model.Notice, string, func(*model.Notice)) bool,
	forget func(string)) (rearmed []string, limited bool, err error) {
	var rows []ledger.BrokerNotice
	if taskID != "" {
		n, err := store.Notices.BrokerNotice(ctx, taskID)
		if err != nil {
			return nil, false, model.Refuse(http.StatusNotFound, "not_found", "That task has no completion envelope.")
		}
		rows = []ledger.BrokerNotice{n}
	} else {
		rows, err = store.Coord.CompletionNotices(ctx, time.Time{}, false, CompletionsPage)
		if err != nil {
			return nil, false, model.StoreError(err)
		}
	}
	rearmed = []string{}
	for _, n := range rows {
		seen := *NoticeOf(n)
		if seen.State == model.NoticeAcknowledged || (seen.State == model.NoticeDeadLetter && !includeDeadLetter) {
			continue
		}
		if len(rearmed) >= reconcileBatch {
			return rearmed, true, nil
		}
		at := now()
		if move(ctx, n.TaskID, seen, "task.completion.rearmed", func(x *model.Notice) {
			x.State = model.NoticePending
			x.Attempts = 0
			x.NextRetryAt = at
			x.LastError = nil
			x.DeadLetterAt = time.Time{}
		}) {
			forget(seen.ID)
			rearmed = append(rearmed, n.TaskID)
		}
	}
	return rearmed, false, nil
}
