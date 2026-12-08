package dispatchsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Settle records a terminal outcome and opens the notice that tells the root.
//
// Exactly once. A `/complete` and the beat's collection of result.json can both
// arrive for one task, and before this was a precondition inside mutate they
// both settled it — and minted two notice ids, the second overwriting the one
// the root had already been told to acknowledge.
//
// A result is recorded only as the child wrote it. With none, `why` is the
// broker's own sentence and is kept as that (Record.Verdict); the first version
// of this function wrapped it in a Result, which is how a `/complete` body
// came to stand in for the file (D15).
func (b *Service) Settle(ctx context.Context, id string, state model.State, why string, result *task.Result) (brokerstate.Record, error) {
	r, ids, err := b.SettleResult(ctx, id, state, why, result)
	if err == nil {
		b.runtime.RunRecorded(ctx, ids)
	}
	return r, err
}

// SettleResult is Settle that also records the effects the settlement owes — a
// spawn_failed child's session to close — in the same transaction, and
// answers their ids for the caller to run after the commit.
func (b *Service) SettleResult(ctx context.Context, id string, state model.State, why string, result *task.Result, effects ...ledger.Effect) (brokerstate.Record, []int64, error) {
	return b.SettleWith(ctx, id, state, why, result, nil, effects...)
}

// SettleWith is settle with one more change to the record, made in the same
// transaction after the settlement's own — the cancellation's caller and key
// (cancel.go), which must not be written by a settlement that lost the race.
func (b *Service) SettleWith(ctx context.Context, id string, state model.State, why string, result *task.Result,
	also func(*brokerstate.Record), effects ...ledger.Effect) (brokerstate.Record, []int64, error) {
	before := func(r *brokerstate.Record) error {
		if also != nil {
			also(r)
		}
		return nil
	}
	return b.SettleGuarded(ctx, id, state, why, result, before, effects...)
}

func (b *Service) SettleGuarded(ctx context.Context, id string, state model.State, why string, result *task.Result,
	before func(*brokerstate.Record) error, effects ...ledger.Effect) (brokerstate.Record, []int64, error) {
	r, ids, err := b.settleOnce(ctx, id, state, why, result, before, effects...)
	// A callback has no session for the usage ledger to read, so it is given
	// no end marker that could never be settled.
	if err == nil && b.tasks.Outbox.WorkUnitEdge != nil && r.Callback == nil {
		b.tasks.Outbox.WorkUnitEdge(id, "end", string(state), r.FinishedAt)
	}
	if err == nil {
		b.runtime.ResourceService().ScheduleCleanup(ctx, false)
	}
	return r, ids, err
}

func (b *Service) settleOnce(ctx context.Context, id string, state model.State, why string, result *task.Result,
	before func(*brokerstate.Record) error, effects ...ledger.Effect) (brokerstate.Record, []int64, error) {
	now := b.tasks.Now()
	original, _, err := b.tasks.Record(ctx, id)
	if err != nil {
		return brokerstate.Record{}, nil, err
	}
	if original.State.Terminal() {
		return original, nil, brokerstate.ErrAlreadyTerminal
	}
	var saved *brokerstate.WorkPreservation
	if original.BotWorker() && original.Worktree != nil {
		// Preflight the same guard the settlement checks again in the ledger.
		// No Git operation runs under the store's write transaction.
		if err := before(&original); err != nil {
			return original, nil, err
		}
		run, cancel := outboxsvc.EffectContext(ctx)
		saved, err = b.beatService.PreserveBotWork(run, original)
		cancel()
		if err != nil {
			return original, nil, brokerstate.WorkPreservationRefusal(err)
		}
	}
	// What the delivery branch holds as the task ends, asked of git before the
	// write right is taken (D08) and applied inside it only to the branch it
	// was read from (D17, G17). What it carries past its base is asked in the
	// same breath and kept on the landing, because this is the last moment
	// anybody can act on the answer (LandingSettlement).
	head, settled, commits := b.maintenance.Settlement(ctx, original)
	// And, for an isolated child that declared it writes nothing, what its
	// own branch and checkout show it wrote — read here, outside the write
	// right, because a read-only child owes no landing unless they show one.
	readOnly, wrote := b.maintenance.ReadOnlyEvidence(ctx, id, state)
	// And for one failing before its tab opened, the same reading: nobody ran
	// in that checkout, so declared writes are not owed (settleEmpty).
	unopened, unopenedWrote := b.maintenance.UnopenedEvidence(ctx, id, state)
	// The settlement's event says what the end did to the child's tab and by
	// which rule (tabPolicy), so "why is this tab still open" has an answer
	// in the store rather than only in this code.
	extra := map[string]any{}
	return b.tasks.MutateEvent(ctx, id, "task."+string(state), extra, func(tx ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
		if r.State.Terminal() {
			return nil, brokerstate.ErrAlreadyTerminal
		}
		if err := before(r); err != nil {
			return nil, err
		}
		if state == model.StateSuccess && r.Kind == "plan_review" && r.WorkID != "" {
			effects = append(effects, ledger.Effect{Kind: brokerstate.EffectPlanReviewDocument, Subject: r.ID})
		}
		r.State = state
		r.FinishedAt = now
		if saved != nil {
			r.Preservation = saved
			extra["work_preservation"] = saved
		}
		if result != nil {
			r.Result, r.ReportedInputRevision = result, original.WorkInputRevision
		} else if why != "" {
			r.Verdict = brokerstate.Truncate(why, brokerstate.SummaryLimit)
		}
		// Empty when the branch is gone or could not be read: the base it
		// held at creation is no longer a claim anybody can stand on.
		settlement := brokerstate.LandingSettlement("")
		if head.Asked && r.Worktree != nil && r.Worktree.Branch == head.Branch {
			brokerstate.ApplySettledWorktreeHead(r, head.Commit)
			settlement = settled
		}
		// A task that declared paths to write still owes a landing, and so
		// does an isolated one, whose branch is its delivery. A shared task
		// that declared none owes nothing: "writes nothing" is an answer.
		// Delivered is not landed, and the obligation is what keeps the
		// difference visible to the next root rather than to nobody.
		//
		// It opens with no target (D19): which branch the work belongs on is
		// the root's to say, the first time it records this landing, and
		// until then every reader treats the target as not decided — never as
		// whatever the repository's HEAD happens to be.
		//
		// A child that declared `"claims": []`, or whose tab never opened,
		// and whose branch and checkout show nothing is recorded
		// nothing_to_land as it ends, with the note that says why; one that wrote anyway, or could not be read, owes the
		// landing and its note names the evidence. Unknown is never empty.
		writes, known := r.DeclaredWrites()
		if r.Gate == nil && r.Landing == nil {
			switch {
			case readOnly && wrote == "" && known && len(writes) == 0:
				r.Landing = &brokerstate.Landing{State: model.LandingNothingToLand, Note: brokerstate.LandingEmptyNote, At: now,
					Settlement: settlement}
				extra["landing"] = string(model.LandingNothingToLand)
			case unopened && unopenedWrote == "" && settlement == brokerstate.SettlementEmpty && brokerstate.TabNeverOpened(*r):
				r.Landing = &brokerstate.Landing{State: model.LandingNothingToLand, Note: brokerstate.LandingUnopenedNote, At: now,
					Settlement: settlement}
				extra["landing"] = string(model.LandingNothingToLand)
			case readOnly && wrote != "" && known && len(writes) == 0:
				r.Landing = &brokerstate.Landing{
					State:      model.LandingPending,
					Note:       "it declared no writes, but " + wrote,
					Settlement: settlement,
				}
			case len(writes) > 0 || r.Worktree != nil:
				// Declared writes, or a checkout whose evidence was not
				// read: a child that timed out or was cancelled may still
				// be writing, and an unread checkout is not an empty one.
				note := brokerstate.SettlementNote(settlement)
				if state == model.StateCancelled && settlement == brokerstate.SettlementCarried {
					note = cancelledBranchNote(r.Worktree.Branch, commits)
				}
				r.Landing = &brokerstate.Landing{
					State:      model.LandingPending,
					Note:       note,
					Settlement: settlement,
				}
			}
		}
		if r.Root != nil && r.Notice == nil {
			r.Notice = &model.Notice{
				ID:          b.AllocateTaskID(),
				State:       model.NoticePending,
				CreatedAt:   now,
				NextRetryAt: now,
			}
		}
		// The child's tab is owed a close a little later, and the debt is
		// written with the settlement that incurs it, so a restart in
		// between cannot forget it (#26, linger.go).
		if r.ChildTerminalID != "" {
			extra["tab"] = brokerstate.TabPlanPayload(brokerstate.TabPolicy(*r, state, b.beatService.ChildLinger()))
		}
		if l, ok := b.beatService.LingerFor(*r, now); ok {
			if err := tx.PutLinger(l); err != nil {
				return nil, err
			}
		}
		if r.ChildBackend == "owned" && (state == model.StateTimeout || state == model.StateSpawnFailed) {
			owed := false
			for _, e := range effects {
				if e.Kind == brokerstate.EffectCloseChild {
					owed = true
				}
			}
			if !owed {
				effects = append(effects, b.beatService.CloseChild(*r, true)...)
			}
		}
		batchEffects, err := b.runtime.BatchFinishedEffects(tx, *r)
		if err != nil {
			return nil, err
		}
		effects = append(effects, batchEffects...)
		return effects, nil
	})
}

func (b *Service) AllocateTaskID() string {
	if b.LaunchOptions.NewID != nil {
		return b.LaunchOptions.NewID()
	}
	return uuidLike()
}

// uuidLike mints the hyphenated lowercase-hex id a notice is addressed by. It
// is a v4 UUID in shape; nothing downstream parses it as one, but a person
// reading two logs should not have to learn a second id format.
func uuidLike() string {
	raw := brokerstate.NewSecret()[:32]
	return raw[0:8] + "-" + raw[8:12] + "-4" + raw[13:16] + "-a" + raw[17:20] + "-" + raw[20:32]
}
