package projectassistanthost

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (h *Host) legacyRootOpener(ctx context.Context, old orchestrator.RootBotOwner) (pa.Turn, error) {
	receipt, err := h.store.Receipt(ctx, old.Command)
	if err != nil {
		return pa.Turn{}, err
	}
	if receipt == nil || receipt.ResourceID == "" {
		return pa.Turn{}, failure(pa.NotFound, "root_dispatch_receipt")
	}
	main, err := h.store.BackgroundOwner(ctx, old.Command.Key)
	if err != nil {
		return pa.Turn{}, err
	}
	if main != old.Fence.Key {
		return pa.Turn{}, failure(pa.ScopeDenied, "root_dispatch_owner")
	}
	return h.store.Turn(ctx, old.Command.Key, receipt.ResourceID)
}

func (h *Host) rootReminded(ctx context.Context, d orchestrator.RootReminder, owner orchestrator.RootBotOwner) error {
	link, id, err := h.bridge.SyncRootReminder(ctx, d, owner)
	if err != nil || id == "" {
		return err
	}
	x, err := h.store.Bot(ctx, owner.Fence.Key)
	if err != nil || !x.ReviewsWork() {
		return err
	}
	runtime, err := h.runtime()
	if err != nil {
		return err
	}
	feature, source, err := h.background(ctx, owner.Fence.Key, true)
	if err != nil {
		return err
	}
	return runtime.WakeRootReminder(ctx, link, id, feature, source)
}

func (h *Host) workerReminded(ctx context.Context, d orchestrator.WorkerReminder, owner orchestrator.AssistantOwner) error {
	link, id, err := h.bridge.SyncWorkerReminder(ctx, d, owner)
	if err != nil || id == "" {
		return err
	}
	x, err := h.store.Bot(ctx, owner.Fence.Key)
	if err != nil || (!x.ReviewsWork() && !owner.ContinueOnCompletion) {
		return err
	}
	runtime, err := h.runtime()
	if err != nil {
		return err
	}
	feature, source, err := h.background(ctx, owner.Fence.Key, true)
	if err != nil {
		return err
	}
	return runtime.WakeWorkerReminder(ctx, link, id, feature, source)
}
