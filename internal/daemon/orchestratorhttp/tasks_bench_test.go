package orchestratorhttp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// BenchmarkTaskListWithHistory is the list producer's two-second build — the
// first page of 50 — over 3,000 finished tasks, each with its acknowledged
// notice, and 3 live ones: the shape of this machine's store when the
// daemon was profiled (2,650 rows, 2,591 notices).
func BenchmarkTaskListWithHistory(bm *testing.B) {
	st, err := store.Open(bm.TempDir())
	if err != nil {
		bm.Fatal(err)
	}
	bm.Cleanup(func() { _ = st.Close() })
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store: daemonports.NewBrokerStoreRepos(st),
		},
	})
	s := New(Runtime{Broker: broker})
	ctx := context.Background()
	start := time.Now().Add(-30 * 24 * time.Hour)
	for i := 0; i < 3003; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		r := brokerstate.Record{Protocol: brokerstate.Protocol, Assistant: "claude", CreatedAt: at,
			Claims: []string{"internal/app"}, ProjectDir: "/repo", Repository: "/repo",
			Root: &model.RootRef{SessionID: "11111111-1111-4111-8111-111111111111", Assistant: "claude"}}
		var n *ledger.BrokerNotice
		if i < 3000 {
			r.ID = fmt.Sprintf("e0000000-0000-4000-8000-%012d", i)
			r.Title, r.State, r.FinishedAt = fmt.Sprint("finished ", i), model.StateSuccess, at.Add(time.Minute)
			n = &ledger.BrokerNotice{ID: "n-" + r.ID, TaskID: r.ID, State: "acknowledged", CreatedAt: at}
		} else {
			r.ID = fmt.Sprintf("e1111111-1111-4111-8111-%012d", i)
			r.Title, r.State = "live", model.StateBriefed
		}
		row := ledger.BrokerRow{ID: r.ID, Project: r.ProjectDir, Repository: r.Repository, Assistant: r.Assistant,
			State: string(r.State), CreatedAt: at, UpdatedAt: at, SecretHash: "h", Record: r.Encode()}
		if err := broker.Ledger.Store.Events.(*store.Store).Tasks.Broker.SaveBrokerTaskWithNotice(ctx, row, n, nil); err != nil {
			bm.Fatal(err)
		}
	}
	if list, err := s.TaskPage(ctx, 0, 50); err != nil || len(list.Tasks) != 53 {
		bm.Fatalf("first page: %d rows, %v", len(list.Tasks), err)
	}
	bm.ReportAllocs()
	bm.ResetTimer()
	for i := 0; i < bm.N; i++ {
		if _, err := s.TaskPage(ctx, 0, 50); err != nil {
			bm.Fatal(err)
		}
	}
}
