package http

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// What a task's end does to its child's tab used to be readable only in the
// child's own CHILD.md, so "is this tab still being open normal or not" could
// only be answered by opening somebody else's files. It is a field on the task
// now, and it names the rule *this* task's end chose rather than repeating the
// machine's setting.

func brokerWith(linger time.Duration) *orchestrator.Broker {
	return &orchestrator.Broker{Settings: orchestrator.SettingsPolicyPortFuncs{OnChildLinger: func() time.Duration { return linger }}}
}

func TestChildLingerDeadlineAndRecordSurviveTheStreamTransition(t *testing.T) {
	p := &pane{s: session.Session{ID: "%1", Backend: session.BackendTmux,
		Assistant: session.AssistantClaude, State: session.StateIdle}}
	s, server := streamServer(t, p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id := "7ab00002-0000-4000-8000-000000000002"
	end := time.Now().Truncate(time.Second)
	deadline := end.Add(3 * time.Minute)
	r := orchestrator.Record{ID: id, Title: "Completed task", Assistant: "claude",
		State: orchestrator.StateSuccess, CreatedAt: end.Add(-time.Minute), FinishedAt: end,
		ChildTerminalID: "%1", ChildBackend: "tmux", Result: &taskdir.Result{Summary: "Retained after closing"}}
	_, err := s.broker.Store.CreateBrokerTaskTx(ctx, store.BrokerRow{ID: id, State: string(r.State),
		Assistant: r.Assistant, CreatedAt: r.CreatedAt, Record: r.Encode()}, nil, nil, func(tx *store.Tx) error {
		return tx.PutLinger(store.Linger{Task: id, Pane: r.ChildTerminalID, Backend: r.ChildBackend,
			Deadline: deadline, CreatedAt: end})
	})
	if err != nil {
		t.Fatal(err)
	}
	// Changing the setting applies to other tasks, not to a close already owed.
	s.broker.Settings = orchestrator.SettingsPolicyPortFuncs{OnChildLinger: func() time.Duration { return -time.Second }}
	readDetail := func(want int64) {
		t.Helper()
		w := httptest.NewRecorder()
		path := "/v1/orchestrator/tasks/" + id
		s.orchestratorTaskRoute(w, httptest.NewRequest(http.MethodGet, path, nil))
		var body contract.BrokerTaskEnvelope
		if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != http.StatusOK || err != nil {
			t.Fatalf("task detail: %d %s (%v)", w.Code, w.Body.String(), err)
		}
		if body.Task.Tab == nil || body.Task.Tab.CloseAt != want {
			t.Errorf("task detail close_at: %s, want %d", w.Body.String(), want)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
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
	if _, err := s.broker.Store.TakeLinger(ctx, id, nil, nil); err != nil {
		t.Fatal(err)
	}
	readDetail(0)
	readRow(0)
	w := httptest.NewRecorder()
	path := "/v1/orchestrator/tasks/" + id + "/record"
	s.orchestratorTaskRoute(w, httptest.NewRequest(http.MethodGet, path, nil))
	var retained contract.ChildTaskRecord
	if err := json.Unmarshal(w.Body.Bytes(), &retained); w.Code != http.StatusOK || err != nil ||
		retained.ID != id || retained.Summary != r.Result.Summary || retained.FinishedAt != end.Unix() {
		t.Fatalf("retained child record: %d %s (%v)", w.Code, w.Body.String(), err)
	}
}

// Three ends, three different answers.
func TestTheTabPlanNamesThisTasksRule(t *testing.T) {
	end := time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC)
	linger := 3 * time.Minute
	ended := func(r orchestrator.Record, state orchestrator.State) orchestrator.Record {
		r.State, r.FinishedAt, r.ChildTerminalID = state, end, "%1"
		return r
	}
	scheduled := orchestrator.Record{ScheduleID: "5c000000-0000-4000-8000-000000000004",
		ScheduleCloseTab: "always"}

	cases := []struct {
		name    string
		r       orchestrator.Record
		linger  time.Duration
		rule    contract.BrokerTabRule
		close   bool
		what    string
		closeAt int64
	}{
		{"it ended normally", ended(orchestrator.Record{}, orchestrator.StateSuccess), linger,
			contract.BrokerTabRuleChildLinger, true, "closed about 180 seconds after it ends", 0},
		{"it timed out", ended(orchestrator.Record{}, orchestrator.StateTimeout), linger,
			contract.BrokerTabRuleUnfinishedLeftOpen, false, "left open", 0},
		{"its schedule says close_tab: always", ended(scheduled, orchestrator.StateFailure), linger,
			contract.BrokerTabRuleScheduleAlways, true, "closed as soon as it is at rest", end.Unix()},
	}
	answers := map[contract.BrokerTabRule]bool{}
	for _, c := range cases {
		tab := brokerTab(brokerWith(c.linger).TabPolicy(context.Background(), c.r))
		if tab.Applied == nil {
			t.Errorf("%s: a task that ended carries no rule", c.name)
			continue
		}
		if tab.Applied.Rule != c.rule || tab.Applied.Close != c.close || tab.Applied.What != c.what {
			t.Errorf("%s: applied %+v, want rule %s close %v what %q",
				c.name, *tab.Applied, c.rule, c.close, c.what)
		}
		if tab.Applied.End != contract.TaskState(c.r.State) {
			t.Errorf("%s: applied to %s, want %s", c.name, tab.Applied.End, c.r.State)
		}
		if tab.CloseAt != c.closeAt {
			t.Errorf("%s: close_at %d, want %d", c.name, tab.CloseAt, c.closeAt)
		}
		if len(tab.Ends) == 0 {
			t.Errorf("%s: the answer states no ends", c.name)
		}
		answers[c.rule] = true
	}
	if len(answers) != len(cases) {
		t.Errorf("%d answers for %d tasks: the field repeats itself", len(answers), len(cases))
	}
}

// A task still running carries the table and no applied rule: which rule
// applies is decided by how it ends, and `applied` is absent rather than a
// guess. A key that is absent is checked on the bytes, because that is what a
// reader gets.
func TestARunningTasksTabPlanNamesNoRuleYet(t *testing.T) {
	tab := brokerTab(brokerWith(3*time.Minute).TabPolicy(context.Background(),
		orchestrator.Record{State: orchestrator.StateBriefed, ChildTerminalID: "%1"}))
	raw, err := json.Marshal(tab)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if _, named := body["applied"]; named {
		t.Errorf("a running task already named a rule: %s", raw)
	}
	if _, owed := body["close_at"]; owed {
		t.Errorf("a running task is already owed a close: %s", raw)
	}
	if body["setting"] != orchestrator.TabSettingLinger || body["value"] != "180" {
		t.Errorf("the answer does not say which setting decided it: %s", raw)
	}
	ends, _ := body["ends"].([]any)
	if len(ends) != 4 {
		t.Fatalf("the answer states %d ends: %s", len(ends), raw)
	}
	first, _ := ends[0].(map[string]any)
	if first["end"] != "success" || first["rule"] != string(contract.BrokerTabRuleChildLinger) {
		t.Errorf("the first end is not this task's success row: %s", raw)
	}
}

// Every rule the broker can reach is a value the contract allows, and every
// value the contract allows is one the broker can reach. A rule added on one
// side only is a task answering with a word its readers do not have.
func TestTheTabRulesAndTheContractNameTheSameRules(t *testing.T) {
	scheduled := func(closeTab string) orchestrator.Record {
		return orchestrator.Record{ScheduleID: "5c000000-0000-4000-8000-000000000005",
			ScheduleCloseTab: closeTab}
	}
	shapes := []orchestrator.Record{{}, {ChildBackend: "owned"}, {AssistantReview: &orchestrator.AssistantReview{Round: 1}},
		scheduled("on_success"), scheduled("always"), scheduled("never")}
	ends := []orchestrator.State{orchestrator.StateSuccess, orchestrator.StateFailure,
		orchestrator.StateTimeout, orchestrator.StateCancelled, orchestrator.StateSpawnFailed}

	reached := map[contract.BrokerTabRule]bool{}
	for _, linger := range []time.Duration{3 * time.Minute, -1} {
		b := brokerWith(linger)
		for _, shape := range shapes {
			for _, end := range ends {
				r := shape
				r.State = end
				tab := brokerTab(b.TabPolicy(context.Background(), r))
				for _, e := range append(tab.Ends, *tab.Applied) {
					reached[e.Rule] = true
				}
			}
		}
	}
	allowed := map[contract.BrokerTabRule]bool{}
	for _, v := range contract.BrokerTabRuleValues {
		allowed[v] = true
		if !reached[v] {
			t.Errorf("the contract allows %q and no task reaches it", v)
		}
	}
	for rule := range reached {
		if !allowed[rule] {
			t.Errorf("a task answers %q, which the contract does not allow", rule)
		}
	}
}

// The whole way through: a task read back from the store answers GET
// /v1/orchestrator/tasks/{id} with its tab plan, so a root judging "should
// this tab be gone by now" reads the task rather than the child's CHILD.md.
func TestTheTaskAnswerCarriesItsTabPlan(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	end := time.Date(2026, 9, 20, 6, 0, 0, 0, time.UTC)
	id := "7ab00002-0000-4000-8000-000000000001"
	rec := orchestrator.Record{ID: id, Kind: "custom", Title: "a task that ran out of time",
		Assistant: "claude", State: orchestrator.StateTimeout, CreatedAt: end.Add(-time.Hour),
		FinishedAt: end, ChildTerminalID: "%1", ChildBackend: "tmux"}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	row := store.BrokerRow{ID: id, Assistant: "claude", State: string(rec.State),
		CreatedAt: rec.CreatedAt, Record: raw}
	if err := st.SaveBrokerTask(ctx, row, nil); err != nil {
		t.Fatal(err)
	}

	s := &Server{broker: &orchestrator.Broker{Store: st,
		Settings: orchestrator.SettingsPolicyPortFuncs{OnChildLinger: func() time.Duration { return 3 * time.Minute }}}}
	w := httptest.NewRecorder()
	s.orchestratorTaskRoute(w, httptest.NewRequest(http.MethodGet, "/v1/orchestrator/tasks/"+id, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("the task answered %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Task struct {
			Tab *contract.BrokerTab `json:"tab"`
		} `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	tab := body.Task.Tab
	if tab == nil {
		t.Fatalf("the task's answer carries no tab plan: %s", w.Body.String())
	}
	if tab.Applied == nil || tab.Applied.Rule != contract.BrokerTabRuleUnfinishedLeftOpen ||
		tab.Applied.Close || tab.CloseAt != 0 {
		t.Errorf("a timed-out task does not read as one whose tab is left open: %s", w.Body.String())
	}
	if tab.Setting != orchestrator.TabSettingLinger || tab.Value != "180" || len(tab.Ends) != 4 {
		t.Errorf("the answer does not state which setting decided it: %s", w.Body.String())
	}
}
