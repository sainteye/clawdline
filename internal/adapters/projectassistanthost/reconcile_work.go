package projectassistanthost

import (
	"context"
	"log"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ReconcileAffectedWork repairs Bot-owned broker tasks whose chat WorkLink
// projection was missed (such as after work_not_persisted), fell behind a
// collected report or terminal state, or had its completion delivery refused
// with pa_scope_denied. Each missing projection is restored and each pending
// review turn is delivered at most once through WakeWorkCompletion's receipt.
func (h *Host) ReconcileAffectedWork(parent context.Context) {
	h.mu.Lock()
	st, bridge := h.store, h.bridge
	h.mu.Unlock()
	if st == nil || bridge == nil || h.o.Broker == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, h.o.Limits.CleanupTimeout*4)
	defer cancel()
	repairs := workRepairStore(h)
	after := ""
	for {
		ids, err := repairs.AffectedBotWorkRepairs(ctx, h.o.MachineID, after)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("bots: cannot read affected work for reconciliation: %v", err)
			}
			return
		}
		for _, id := range ids {
			after = id
			record, _, err := h.o.Broker.Work.Ledger.Record(ctx, id)
			if err != nil || record.AssistantOwner == nil {
				continue
			}
			snapshot := orchestrator.AssistantWorkSnapshotOf(record)
			if err := syncWork(ctx, h, snapshot); err != nil {
				if ctx.Err() == nil {
					log.Printf("bots: cannot reconcile affected work %s: %s", id, pa.Code(err))
				}
				continue
			}
			if !reconcileOwesReview(record) {
				continue
			}
			if err := reconcileCompleteLink(ctx, h, snapshot.Link, snapshot.Owner.ContinueOnCompletion); err != nil && ctx.Err() == nil {
				log.Printf("bots: cannot deliver reconciled review for work %s: %s", id, pa.Code(err))
			}
		}
		if len(ids) < pa.MaxPageRows {
			return
		}
	}
}

func reconcileOwesReview(r brokerstate.Record) bool {
	if r.AssistantOwner == nil {
		return false
	}
	if r.State == model.StateBriefed && r.AssistantReview != nil &&
		r.Result != nil && r.Result.ReportRound == r.AssistantReview.Round && r.AssistantReview.Pending == "" {
		return true
	}
	if !r.State.Terminal() {
		return false
	}
	if r.State == model.StateCancelled && r.Cancellation != nil && strings.HasPrefix(r.Cancellation.By, "bot:") {
		return false
	}
	if r.AssistantReview != nil && (r.AssistantReview.EndReason == "closed" || r.AssistantReview.EndReason == "cancelled") {
		return false
	}
	return true
}
