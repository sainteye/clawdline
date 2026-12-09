package orchestrator

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

type countingLedgerStore struct {
	brokerstate.BrokerTaskRepository
	fullScans int
}

func (s *countingLedgerStore) BrokerTaskHeads(ctx context.Context) ([]ledger.BrokerHead, error) {
	s.fullScans++
	return s.BrokerTaskRepository.BrokerTaskHeads(ctx)
}

// A writer whose clock ran ahead stamps a row with an updated_at that has
// not happened yet. The snapshot must not then read every head after each
// later honest write until the clock catches up: those writes are stamped
// after the snapshot last synced, and that is where it looks.
func TestAFutureUpdatedAtDoesNotKeepTheLedgerOnFullScans(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	create := func(id string, at time.Time) {
		t.Helper()
		row := ledger.BrokerRow{ID: id, Project: "/repo", Repository: "/repo", Assistant: "claude",
			State: string(model.StateBriefed), CreatedAt: at, UpdatedAt: at, Record: (brokerstate.Record{ID: id, State: model.StateBriefed}).Encode()}
		if _, err := st.Tasks.Broker.CreateBrokerTask(ctx, row, nil); err != nil {
			t.Fatal(err)
		}
	}
	create("skewed", time.Now().Add(time.Hour))
	repos := newTestStoreRepos(st)
	counted := &countingLedgerStore{BrokerTaskRepository: repos.Tasks}
	repos.Tasks = counted
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store: repos,
		},
	})
	if _, _, err := b.Ledger.Records(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"honest-1", "honest-2", "honest-3"} {
		create(id, time.Now())
		rows, unreadable, err := b.Ledger.Records(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(unreadable) != 0 || !slices.ContainsFunc(rows, func(r brokerstate.Record) bool { return r.ID == id }) {
			t.Fatalf("%s is not in the readable ledger after its write", id)
		}
	}
	if counted.fullScans != 1 {
		t.Fatalf("sync read every head %d times, want 1 (the first): each honest write after a future-stamped row fell back to a full scan", counted.fullScans)
	}
}
