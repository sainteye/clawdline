package projectassistant

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
)

// SyncWorkCloseBlocked updates the work link, which owns the single current
// close card. The work transcript remains append-only.
func (b *BrokerWorkBridge) SyncWorkCloseBlocked(ctx context.Context, d botsvc.WorkCloseBlocked) error {
	if d.Terminal == "" {
		return nil // An older outbox entry has no current observation to compare.
	}
	unlock := b.lockProjection(d.Link.Fence.Key)
	defer unlock()
	current, err := botsvc.LatestWorkCloseNotice(ctx, b.o.Broker.Ledger.RootSweepJournal(), d.Terminal)
	if err != nil || current.Link.ID != d.Link.ID || current.Conversation != d.Conversation || current.VisibleCode() != d.VisibleCode() {
		return err
	}
	if current.Link.RootReportID != "" && current.VisibleCode() != "" {
		root, err := b.o.Broker.Coordination.RootAssignmentByID(ctx, current.Link.TaskID)
		if err != nil {
			return err
		}
		if root.Closure != nil {
			current.Code = ""
		}
	}
	export, err := b.o.Repository.Export(ctx, d.Link.Fence.Key)
	if err != nil {
		return err
	}
	for _, link := range export.WorkLinks {
		if link.ID != d.Link.ID || link.Fence != d.Link.Fence || link.WorkerTerminal != d.Terminal {
			continue
		}
		if link.CloseBlocker == current.VisibleCode() {
			return nil
		}
		link.CloseBlocker = current.VisibleCode()
		return b.persistExportLinkWithKey(ctx, export, link.Fence, link, "", nil, "bridge-work-close-"+current.ID+"-"+current.VisibleCode())
	}
	return nil
}
