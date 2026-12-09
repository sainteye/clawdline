package orchestratorhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// The list's page is cut from a window of the ledger, not from the whole
// history, and it is the page the whole history gave: the same rows in the
// same order, the same counts and the same next cursor, on a store of many
// finished tasks with live ones and unreadable ones among them.
func TestTheTaskListPageIsTheOneTheWholeHistoryGave(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store: daemonports.NewBrokerStoreRepos(st),
		},
	})
	s := New(Runtime{Broker: broker})
	ctx := context.Background()
	base := time.Now().Add(-90 * 24 * time.Hour).Truncate(time.Second)
	put := func(r brokerstate.Record, notice *ledger.BrokerNotice, raw json.RawMessage) {
		t.Helper()
		if raw == nil {
			raw = r.Encode()
		}
		row := ledger.BrokerRow{ID: r.ID, Project: r.ProjectDir, Assistant: r.Assistant, State: string(r.State),
			CreatedAt: r.CreatedAt, UpdatedAt: r.CreatedAt, SecretHash: "h", Record: raw}
		if err := st.Tasks.Broker.SaveBrokerTaskWithNotice(ctx, row, notice, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 400; i++ {
		id := fmt.Sprintf("a0000000-0000-4000-8000-%012d", i)
		// Several share a second, so the tie order is part of the comparison.
		at := base.Add(time.Duration(i/3) * time.Minute)
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude",
			Title: fmt.Sprint("finished ", i), State: model.StateSuccess, CreatedAt: at,
			FinishedAt: at.Add(time.Minute), Claims: []string{"a"}, ProjectDir: "/repo"}
		if i%4 == 0 {
			r.State = model.StateFailure
		}
		var n *ledger.BrokerNotice
		if i%2 == 0 {
			n = &ledger.BrokerNotice{ID: "n-" + id, TaskID: id, State: "acknowledged", CreatedAt: at}
		}
		put(r, n, nil)
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("b0000000-0000-4000-8000-%012d", i)
		// One live task is older than most finished ones; it still rides on
		// the first page.
		at := base.Add(time.Duration(i*100) * time.Minute)
		put(brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", Title: "live",
			State: model.StateBriefed, CreatedAt: at, Claims: []string{}, ProjectDir: "/repo"}, nil, nil)
	}
	// Unreadable rows deep in the history, stored as finished: one is not
	// JSON, the other is JSON of the wrong shape.
	for i, raw := range []string{`{"task_id": "`, `{"task_id": 5}`} {
		id := fmt.Sprintf("c0000000-0000-4000-8000-%012d", i)
		put(brokerstate.Record{ID: id, Assistant: "claude", State: model.StateSuccess,
			CreatedAt: base.Add(time.Duration(i) * time.Minute), ProjectDir: "/repo"}, nil, json.RawMessage(raw))
	}

	whole := func(cursor, limit int) contract.TaskList {
		t.Helper()
		// A broker of its own, so nothing this one holds stands in for
		// reading the table.
		fresh := orchestrator.New(orchestrator.Config{
			Ledger: &brokerstate.TaskLedger{
				Store:     daemonports.NewBrokerStoreRepos(st),
				Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: broker.Ledger.Resources.Tasks},
				Dir:       broker.Ledger.Dir,
			},
		})
		records, unreadable, err := fresh.Ledger.Records(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows, page := ownrecords.TaskPage(s.ownTaskRows(unreadable, records, nil), cursor, limit)
		return contract.TaskList{Tasks: rows, Page: page}
	}
	check := func(what string) {
		t.Helper()
		for _, c := range [][2]int{{0, 50}, {0, 0}, {0, 600}, {50, 50}, {380, 50}, {-3, 50}, {9999, 50}} {
			got, err := s.TaskPage(ctx, c[0], c[1])
			if err != nil {
				t.Fatal(err)
			}
			want := whole(c[0], c[1])
			if !reflect.DeepEqual(got.Tasks, want.Tasks) || got.Page != want.Page {
				t.Errorf("%s, cursor %d limit %d: page %+v with %d rows, want %+v with %d rows",
					what, c[0], c[1], got.Page, len(got.Tasks), want.Page, len(want.Tasks))
			}
		}
	}
	check("cold")
	first, _ := s.TaskPage(ctx, 0, 50)
	if first.Page.Unfinished != 5 || first.Page.Finished != 400 || len(first.Tasks) != 55 {
		t.Fatalf("the first page has %d rows, page %+v; want 3 live, 2 unreadable and 50 of 400 finished",
			len(first.Tasks), first.Page)
	}

	// Writes after the first read: a live task finishes, a new one starts,
	// and an old one is rewritten by a writer whose clock is behind — which
	// the heads written since the last read cannot show, and the tally does.
	live, _, err := broker.Ledger.Record(ctx, "b0000000-0000-4000-8000-000000000002")
	if err != nil {
		t.Fatal(err)
	}
	row := ledger.BrokerRow{ID: live.ID, Project: live.ProjectDir, Assistant: "claude", State: "success",
		CreatedAt: live.CreatedAt, UpdatedAt: time.Now(), SecretHash: "h", Version: 0}
	live.State, live.FinishedAt = model.StateSuccess, time.Now()
	row.Record = live.Encode()
	if err := st.Tasks.Broker.SaveBrokerTask(ctx, row, nil); err != nil {
		t.Fatal(err)
	}
	put(brokerstate.Record{Protocol: brokerstate.Protocol, ID: "d0000000-0000-4000-8000-000000000000",
		Assistant: "claude", Title: "new", State: model.StateQueued, CreatedAt: time.Now(),
		Claims: []string{}, ProjectDir: "/repo"}, nil, nil)
	// Both writes above carry a current updated_at, so the heads written since
	// the last read show them and the tally agrees: this settles on the
	// incremental path alone, before the clock-behind rewrite forces a scan.
	check("after incremental writes")
	if mid, _ := s.TaskPage(ctx, 0, 50); mid.Page.Finished != 401 || mid.Page.Unfinished != 5 {
		t.Errorf("after incremental writes the page is %+v, want 401 finished and 5 unfinished", mid.Page)
	}

	old, _, err := broker.Ledger.Record(ctx, "a0000000-0000-4000-8000-000000000399")
	if err != nil {
		t.Fatal(err)
	}
	old.Title = "rewritten"
	if err := st.Tasks.Broker.SaveBrokerTask(ctx, ledger.BrokerRow{ID: old.ID, Project: "/repo", Assistant: "claude",
		State: string(old.State), CreatedAt: old.CreatedAt, UpdatedAt: base, SecretHash: "h",
		Record: old.Encode()}, nil); err != nil {
		t.Fatal(err)
	}
	check("after writes")
	after, _ := s.TaskPage(ctx, 0, 50)
	if after.Page.Finished != 401 || after.Page.Unfinished != 5 {
		t.Errorf("after writes the page is %+v, want 401 finished and 5 unfinished", after.Page)
	}
	seen := ""
	for _, row := range after.Tasks {
		if row.ID == old.ID {
			seen = row.Title
		}
	}
	if seen != "rewritten" {
		t.Errorf("the rewritten task reads %q; the rewrite behind the clock was not seen", seen)
	}
}
