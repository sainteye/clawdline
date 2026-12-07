package orchestrator

import (
	"context"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
)

var (
	errOutboxStoreUnavailable = errors.New("orchestrator outbox store unavailable")
	errLedgerStoreUnavailable = errors.New("orchestrator ledger store unavailable")
)

// OutboxStorePort is the narrow storage boundary needed by outbox effect
// execution, settlement, receipt release, dead-letter reporting, and push deduplication.
type OutboxStorePort interface {
	Effects(ctx context.Context, kind, subject string) ([]store.Effect, error)
	StartEffect(ctx context.Context, id int64) (store.Effect, error)
	FinishEffect(ctx context.Context, id int64, state, outcome string, events []store.Event, receipt *store.ReceiptAnswer) error
	ReleaseReceipt(ctx context.Context, key store.ReceiptKey) error
	NotificationCounts(ctx context.Context, taskID string) (perTask, perHour int, err error)
	RecordNotification(ctx context.Context, taskID, title, body string) (perTask, perHour int, err error)
}

// LedgerReadStorePort is the narrow read-only task ledger surface used by
// Broker.Record, Broker.ledger, Broker.TaskWindow, Broker.SessionTasks, and
// ledgerSnapshot incremental sync.
type LedgerReadStorePort interface {
	BrokerTask(ctx context.Context, id string) (store.BrokerRow, error)
	BrokerTaskTally(ctx context.Context) (store.BrokerTally, error)
	BrokerTaskHeads(ctx context.Context) ([]store.BrokerHead, error)
	BrokerTaskHeadsSince(ctx context.Context, since time.Time) ([]store.BrokerHead, error)
	BrokerTaskRecords(ctx context.Context, ids []string) (map[string]store.BrokerRow, error)
	BrokerNotice(ctx context.Context, taskID string) (store.BrokerNotice, error)
	BrokerNotices(ctx context.Context) (map[string]store.BrokerNotice, error)
	BrokerNoticesFor(ctx context.Context, ids []string) (map[string]store.BrokerNotice, error)
}

// Compile-time checks that *store.Store satisfies every narrow Store Port.
var (
	_ OutboxStorePort     = (*store.Store)(nil)
	_ LedgerReadStorePort = (*store.Store)(nil)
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
