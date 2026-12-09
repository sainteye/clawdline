package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func TestChildLingerDeadlineAndRecordSurviveTheStreamTransition(t *testing.T) {
	s := intOrchServer(t)
	local, _ := intOrchTokens(t, s)
	h := s.Handler()
	server := httptest.NewServer(h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id := "7ab00002-0000-4000-8000-000000000002"
	end := time.Now().Truncate(time.Second)
	deadline := end.Add(3 * time.Minute)
	r := brokerstate.Record{ID: id, Title: "Completed task", Assistant: "claude",
		State: model.StateSuccess, CreatedAt: end.Add(-time.Minute), FinishedAt: end,
		ChildTerminalID: "%1", ChildBackend: "tmux", Result: &taskdir.Result{Summary: "Retained after closing"}}
	_, err := s.broker.Ledger.Store.Events.(*store.Store).Tasks.Broker.CreateBrokerTaskTx(ctx, ledger.BrokerRow{ID: id, State: string(r.State),
		Assistant: r.Assistant, CreatedAt: r.CreatedAt, Record: r.Encode()}, nil, nil, func(tx *taskstore.Tx) error {
		return tx.PutLinger(ledger.Linger{Task: id, Pane: r.ChildTerminalID, Backend: r.ChildBackend,
			Deadline: deadline, CreatedAt: end})
	})
	if err != nil {
		t.Fatal(err)
	}
	// Changing the setting applies to other tasks, not to a close already owed.
	s.broker.Host.Settings = brokerstate.SettingsPolicyPortFuncs{OnChildLinger: func() time.Duration { return -time.Second }}
	readDetail := func(want int64) {
		t.Helper()
		path := "/v1/orchestrator/tasks/" + id

		w := intOrchServe(h, intOrchRequest(http.MethodGet, path, "", local, "", ""))
		var body contract.BrokerTaskEnvelope
		if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != http.StatusOK || err != nil {
			t.Fatalf("task detail: %d %s (%v)", w.Code, w.Body.String(), err)
		}
		if body.Task.Tab == nil || body.Task.Tab.CloseAt != want {
			t.Errorf("task detail close_at: %s, want %d", w.Body.String(), want)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "127.0.0.1:7757"
	req.Header.Set("Authorization", "Bearer "+local)
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	stream := bufio.NewScanner(res.Body)
	readRow := func(want int64) {
		t.Helper()
		for stream.Scan() {
			if stream.Text() != "event: orchestrator" || !stream.Scan() {
				continue
			}
			var frame struct{ Tasks []map[string]any }
			if err := json.Unmarshal([]byte(strings.TrimPrefix(stream.Text(), "data: ")), &frame); err != nil {
				t.Fatal(err)
			}
			for _, row := range frame.Tasks {
				if row["id"] != id {
					continue
				}
				at, _ := row["lingerCloseAt"].(float64)
				if int64(at) != want || row["childHistory"] != true {
					t.Errorf("stream record: %v, want deadline %d and retained entry", row, want)
				}
				return
			}
		}
		t.Fatalf("no orchestrator frame for %s: %v", id, stream.Err())
	}
	readDetail(deadline.Unix())
	readRow(deadline.Unix())
	if _, err := proposalstore.NewHandover(s.broker.Ledger.Store.Events.(*store.Store).DB()).TakeLinger(ctx, id, nil, nil); err != nil {
		t.Fatal(err)
	}
	readDetail(0)
	readRow(0)
	path := "/v1/orchestrator/tasks/" + id + "/record"

	w := intOrchServe(h, intOrchRequest(http.MethodGet, path, "", local, "", ""))
	var retained contract.ChildTaskRecord
	if err := json.Unmarshal(w.Body.Bytes(), &retained); w.Code != http.StatusOK || err != nil ||
		retained.ID != id || retained.Summary != r.Result.Summary || retained.FinishedAt != end.Unix() {
		t.Fatalf("retained child record: %d %s (%v)", w.Code, w.Body.String(), err)
	}
}
