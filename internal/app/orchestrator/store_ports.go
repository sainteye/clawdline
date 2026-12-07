package orchestrator

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/store"
)

// OutboxStorePort is the narrow storage boundary needed by outbox effect
// execution, settlement, dead-letter reporting, and push deduplication.
type OutboxStorePort interface {
	Effects(ctx context.Context, kind, subject string) ([]store.Effect, error)
	StartEffect(ctx context.Context, id int64) (store.Effect, error)
	FinishEffect(ctx context.Context, id int64, state, outcome string, events []store.Event, receipt *store.ReceiptAnswer) error
	NotificationCounts(ctx context.Context, taskID string) (perTask, perHour int, err error)
	RecordNotification(ctx context.Context, taskID, title, body string) (perTask, perHour int, err error)
}

// LedgerReadStorePort is the narrow read-only task ledger surface.
type LedgerReadStorePort interface {
	BrokerTask(ctx context.Context, id string) (store.BrokerRow, error)
	BrokerTaskHeads(ctx context.Context) ([]store.BrokerHead, error)
	BrokerTaskRecords(ctx context.Context, ids []string) (map[string]store.BrokerRow, error)
	BrokerTasks(ctx context.Context, repository string) ([]store.BrokerRow, error)
}

// BotWorkStorePort is the narrow storage boundary used by Bot work-session
// coordination (continuations, completion notifications, and pending effect lookups).
type BotWorkStorePort interface {
	BrokerTask(ctx context.Context, id string) (store.BrokerRow, error)
	BrokerTasksInState(ctx context.Context, states []string) ([]store.BrokerRow, error)
	Effects(ctx context.Context, kind, subject string) ([]store.Effect, error)
	RecordIntent(ctx context.Context, events []store.Event, effects []store.Effect) ([]int64, error)
}

// Compile-time checks that *store.Store satisfies every narrow Store Port.
var (
	_ OutboxStorePort     = (*store.Store)(nil)
	_ LedgerReadStorePort = (*store.Store)(nil)
	_ BotWorkStorePort    = (*store.Store)(nil)
)

func (b *Broker) outboxStore() OutboxStorePort {
	if b.OutboxStore != nil {
		return b.OutboxStore
	}
	if b.Store != nil {
		return b.Store
	}
	return nil
}

func (b *Broker) ledgerReadStore() LedgerReadStorePort {
	if b.LedgerStore != nil {
		return b.LedgerStore
	}
	if b.Store != nil {
		return b.Store
	}
	return nil
}

func (b *Broker) botWorkStore() BotWorkStorePort {
	if b.BotStore != nil {
		return b.BotStore
	}
	if b.Store != nil {
		return b.Store
	}
	return nil
}
