package outboxsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type WorkBoardStore interface {
	WriteWork(context.Context, func(ports.BrokerWorkTx) error) error
	WorkItem(context.Context, string) (work.Item, error)
}

type WorkItemStore interface {
	WriteWorkV2(context.Context, func(ports.BrokerWorkV2Tx) error) error
	WorkV2Item(context.Context, string) (work.ItemV2, error)
}

type LineStore struct {
	Board WorkBoardStore
	Items WorkItemStore
}

type LineTask struct {
	WorkID, WorkFrom, Kind, ProjectDir string
	AlsoWorkIDs                        []string
}

type PlanReviewDecoder func(json.RawMessage) (work.PlanReviewSummary, bool)

// lineFor is the line a stored task on no line is to be bound to: the line
// the newest proposal about it named, or else the rules' (work.LineOf). The
// proposals are read in a transaction of the board's own.
func LineFor(ctx context.Context, st LineStore, f work.LineFacts) (workID, from string, err error) {
	var prior []work.Proposal
	err = st.Board.WriteWork(ctx, func(tx ports.BrokerWorkTx) error {
		var err error
		prior, err = tx.PriorProposals("", f.Task)
		return err
	})
	if err != nil {
		return "", "", err
	}
	f.Proposed = work.ProposedLine(prior, f.Task)
	workID, from = work.LineOf(f)
	return workID, from, nil
}

// checkNamedWork refuses a dispatch that names a work item it cannot be bound
// to, before the task, its tab or its checkout exist. A store that did not
// answer is not an absent item: it refuses too, because admitting the
// dispatch would decide the question by not asking it.
func CheckNamedWork(ctx context.Context, st LineStore, r LineTask, decode PlanReviewDecoder) error {
	if r.WorkID == "" || r.WorkFrom != work.WorkNamed {
		return nil
	}
	if err := checkLineWork(ctx, st, r, decode); err != nil {
		return err
	}
	return checkAlsoWork(ctx, st, r)
}

// checkAlsoWork refuses a dispatch carrying a further item it cannot be
// bound to. Each is a Board (v2) item, because only a Board item finds its
// tasks by every id the task carries (store's WorkV2Tx.Tasks); the legacy
// board reads work_id alone. Each is checked as work_id is: same Project, not
// closed, and a store that did not answer refuses.
func checkAlsoWork(ctx context.Context, st LineStore, r LineTask) error {
	for _, id := range r.AlsoWorkIDs {
		v2, err := st.Items.WorkV2Item(ctx, id)
		switch {
		case errors.Is(err, ledger.ErrNoWorkV2):
			return model.RefuseRawWith(http.StatusUnprocessableEntity, "also_work_not_found",
				"also_work_ids names "+id+", which is no Board item. Name Board items only, or dispatch it separately.",
				map[string]any{"work_id": id})
		case err != nil:
			return model.Refuse(http.StatusServiceUnavailable, "store_unavailable",
				"The board could not be read, so the work items this dispatch names could not be checked; nothing was started.")
		}
		also := r
		also.WorkID = id
		if err := nameableV2(v2, also); err != nil {
			return err
		}
	}
	return nil
}

// checkLineWork is checkNamedWork for the task's own line, work_id.
func checkLineWork(ctx context.Context, st LineStore, r LineTask, decode PlanReviewDecoder) error {
	it, err := st.Board.WorkItem(ctx, r.WorkID)
	found := true
	switch {
	case errors.Is(err, ledger.ErrNoWork):
		// A Board (v2) item is a line too: an Epic's owner dispatches the
		// review of its plan with --work-id <item> (work-system.md).
		if v2, v2err := st.Items.WorkV2Item(ctx, r.WorkID); v2err == nil {
			if err := nameableV2(v2, r); err != nil {
				return err
			}
			return checkPlanReviewBlocking(ctx, st, v2, r, decode)
		} else if !errors.Is(v2err, ledger.ErrNoWorkV2) {
			return model.Refuse(http.StatusServiceUnavailable, "store_unavailable",
				"The board could not be read, so the work item this dispatch names could not be checked; nothing was started.")
		}
		found = false
	case err != nil:
		return model.Refuse(http.StatusServiceUnavailable, "store_unavailable",
			"The board could not be read, so the work item this dispatch names could not be checked; nothing was started.")
	}
	var ref *work.Refusal
	if err := work.Nameable(it, found, r.ProjectDir); errors.As(err, &ref) {
		return model.RefuseRawWith(ref.Status, ref.Code, ref.Message, map[string]any{"work_id": r.WorkID})
	}
	return nil
}

// commitNamedWork puts the item a dispatch named onto the board, with the
// move that says which root committed to it. It runs once the task is
// durable, because the commitment rests on the task: an item moved by a
// dispatch that then failed to be recorded would be a commitment to nothing.
//
// Its failure does not fail the dispatch — the work has started, and saying
// otherwise would leave a task running that its caller believes was refused.
// The sweep's dispatch rule makes the same change within a tick, from the
// same facts; the dispatcher is told with a warning that it has not happened
// yet.
func CommitNamedWork(ctx context.Context, st LineStore, r LineTask, f work.TaskFacts, clock func() time.Time) error {
	if r.WorkID == "" || r.WorkFrom != work.WorkNamed {
		return nil
	}
	return st.Board.WriteWork(ctx, func(tx ports.BrokerWorkTx) error {
		it, err := tx.Item(r.WorkID)
		if errors.Is(err, ledger.ErrNoWork) {
			// A Board (v2) item: its owner and phase are the Session's to
			// move, and the task is found on it by its work_id.
			return nil
		}
		if err != nil {
			return err
		}
		// Decided again here, inside the write, from the row as it is now: a
		// person may have moved the item between the check and this (DG-6).
		c, ok := work.DispatchChange(it, f)
		if !ok {
			return nil
		}
		now := clock()
		return tx.Put(it, c.Apply(it, now), ledger.MoveOf(it.ID, c, now))
	})
}

// checkPlanReviewBlocking applies the planning gate's blocking-finding rule
// to a dispatch bound to a Board item (work.PlanReviewDispatchGate): while the
// item's latest plan review has a blocking finding, only a new plan review is
// dispatched for it. A store that did not answer refuses, as above.
func checkPlanReviewBlocking(ctx context.Context, st LineStore, it work.ItemV2, r LineTask, decode PlanReviewDecoder) error {
	if r.Kind == work.DocumentPlanReview || it.Phase != work.PhaseAssigned {
		return nil
	}
	// Read as the phase route reads it — plan documents in insertion order,
	// the review task in the same transaction (the store has one connection).
	var docs []work.DocumentV2
	review := work.PlanReviewSummary{Legacy: true}
	if err := st.Items.WriteWorkV2(ctx, func(tx ports.BrokerWorkV2Tx) error {
		var err error
		if docs, err = tx.PlanDocuments(it.ID); err != nil {
			return err
		}
		ref := ""
		for _, d := range docs {
			if d.Role == work.DocumentPlanReview {
				ref = d.Reference
			}
		}
		if ref == "" {
			return nil
		}
		row, err := tx.BrokerTask(ref)
		if errors.Is(err, ledger.ErrNoTask) {
			return nil
		}
		if err != nil {
			return err
		}
		if decoded, ok := decode(row.Record); ok {
			review = decoded
		}
		return nil
	}); err != nil {
		return model.Refuse(http.StatusServiceUnavailable, "store_unavailable",
			"The board could not be read, so the plan review this dispatch's item stands on could not be checked; nothing was started.")
	}
	var refusal work.RefusalV2
	if err := work.PlanReviewDispatchGate(it, r.Kind, docs, review); errors.As(err, &refusal) {
		return model.RefuseRawWith(http.StatusUnprocessableEntity, refusal.Code, refusal.Message, map[string]any{"work_id": r.WorkID})
	} else if err != nil {
		return err
	}
	return nil
}

// nameableV2 is Nameable for a Board (v2) item: in this dispatch's Project and
// not closed.
func nameableV2(it work.ItemV2, r LineTask) error {
	switch {
	case it.ProjectPath != r.ProjectDir:
		return model.RefuseRawWith(http.StatusUnprocessableEntity, work.RefusedWorkOtherProject,
			"That Board item belongs to "+it.ProjectPath+", and this dispatch is in "+r.ProjectDir+
				". An item follows the work of one project.", map[string]any{"work_id": r.WorkID})
	case it.Phase.Terminal():
		return model.RefuseRawWith(http.StatusUnprocessableEntity, work.RefusedWorkClosed,
			"That Board item is already "+string(it.Phase)+". Name an open item, or leave work_id out.",
			map[string]any{"work_id": r.WorkID})
	}
	return nil
}
