package observability

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// usageFixture is a server over a store seeded with ledger rows, behind the
// real gate, and a home directory the ledger looks for transcripts in.
type usageFixture struct {
	t    *testing.T
	s    *Service
	st   *store.Store
	f    *gateFixture
	h    http.Handler
	home string
	at   time.Time
}

func newUsageFixture(t *testing.T) *usageFixture {
	t.Helper()
	f := newGateFixture(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := New(t.TempDir())
	s.BindRuntime(Runtime{Store: func() *store.Store { return st }})
	home := t.TempDir()
	useLedger(s, newUsageLedger(st, home))
	return &usageFixture{t: t, s: s, st: st, f: f, h: f.use(s), home: home, at: time.Unix(1_790_000_000, 0)}
}

// useLedger puts ledger behind s's usage routes in place of the one it would make.
func useLedger(s *Service, ledger *app.UsageLedger) {
	s.usageOnce.Do(func() {})
	s.usage = ledger
}

// row stores one transcript's reading: spent is cost by category (every
// category a token count of ten times its cost), state the reader's.
func (u *usageFixture) row(r domainledger.UsageRow, spent map[string]float64, state string) {
	u.t.Helper()
	cats := map[string]map[string]float64{}
	var measured float64
	for c, cost := range spent {
		cats[c] = map[string]float64{"input": cost * 4, "cache_read": cost * 5, "output": cost, "cost": cost}
		measured += cost * 10
	}
	r.Spent, _ = json.Marshal(cats)
	r.Measured, _ = json.Marshal(map[string]float64{"input": measured * 0.4, "cache_read": measured * 0.5, "output": measured * 0.1})
	if state == "" {
		state = "{}"
	}
	r.State = json.RawMessage(state)
	if r.Path == "" {
		r.Path = "/nowhere/" + r.Conversation + ".jsonl"
	}
	if err := usagestore.NewUsage(u.st.DB()).SaveUsageRow(context.Background(), r); err != nil {
		u.t.Fatal(err)
	}
}

func (u *usageFixture) get(path string, headers map[string]string) (int, []byte) {
	u.t.Helper()
	if headers == nil {
		headers = map[string]string{machineHeader: u.f.machine}
	}
	rec := call{method: http.MethodGet, path: path, headers: headers}.do(u.h)
	return rec.Code, rec.Body.Bytes()
}

// seed is the ledger every route test reads: a session read and dispatched as
// a child, its subagent, a session whose transcript is gone, a task only the
// broker knows, a transcript on disk the ledger has not reached, and a Board
// item the first session owns.
func (u *usageFixture) seed() {
	u.t.Helper()
	u.row(domainledger.UsageRow{Assistant: "claude", Conversation: "sess-read", TaskID: "task-1", ReadAt: u.at, OpeningRead: true},
		map[string]float64{"impl": 6, "rules": 2, "protocol": 1},
		`{"calls":12,"peak_context":150000,"compactions":1,"calls_above":2,"above":{"input":10,"cost":0.5}}`)
	u.row(domainledger.UsageRow{Assistant: "claude", Conversation: "agent-1", Parent: "sess-read", ReadAt: u.at},
		map[string]float64{"impl": 1}, `{"calls":3,"peak_context":9000}`)
	u.row(domainledger.UsageRow{Assistant: "claude", Conversation: "sess-gone", ReadAt: u.at, Reason: domainledger.UsageTranscriptMissing},
		map[string]float64{"talk": 4}, `{"calls":5,"peak_context":20000}`)
	task := domainledger.BrokerRow{ID: "task-2", Project: "/p", Assistant: "claude", State: "running", CreatedAt: u.at,
		UpdatedAt: u.at, SecretHash: "h", Record: json.RawMessage(`{"id":"task-2","root":{"session_id":"sess-read"}}`)}
	if err := u.st.Tasks.Broker.SaveBrokerTask(context.Background(), task, nil); err != nil {
		u.t.Fatal(err)
	}
	dir := filepath.Join(u.home, ".claude", "projects", "-p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		u.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sess-new.jsonl"), []byte("{}\n"), 0o644); err != nil {
		u.t.Fatal(err)
	}
	item := work.ItemV2{ID: "10000000-0000-4000-8000-000000000001", ProjectID: "p", ProjectPath: "/p",
		Kind: work.KindIssue, Title: "Fix it", Description: "Fix it", Phase: work.PhaseImplementing,
		DeploymentPolicy: work.DeployAgentDecides, OwnerSession: "sess-read", CreatedBy: "local",
		CreatedAt: u.at.Add(-time.Hour), UpdatedAt: u.at, Cycle: 1, Version: 1}
	if err := u.st.Work.Items.WriteWorkV2(context.Background(), func(tx *store.WorkV2Tx) error {
		return tx.Items().CreateItem(item, "local", `{}`)
	}); err != nil {
		u.t.Fatal(err)
	}
}

func category(t *testing.T, bill contract.UsageBill, name contract.UsageCategoryName) contract.UsageCategory {
	t.Helper()
	for _, c := range bill.Categories {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("the bill has no %s: %+v", name, bill)
	return contract.UsageCategory{}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// A session read: every category in the ledger's order, its subagent folded
// into delegate, shares of the cost that sum to one, rules marked as an upper
// bound, and the session's own calls, peak, compactions and calls above 200k.
func TestUsageSessionAnswersItsBill(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	code, body := u.get("/v1/usage/sessions/sess-read", nil)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var got contract.UsageSession
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Reason != "" || got.ReadAt != u.at.Unix() || got.TaskID != "task-1" || got.Assistant != "claude" {
		t.Fatalf("session: %+v", got)
	}
	if got.Calls != 12 || got.PeakContext != 150000 || got.Compactions != 1 || got.CallsAbove != 2 || !near(got.Above.Cost, 0.5) {
		t.Fatalf("long-session numbers: %+v", got)
	}
	if len(got.Bill.Categories) != len(contract.UsageCategoryNameValues) || got.Bill.Categories[0].Name != contract.UsageCategoryNameBoard {
		t.Fatalf("categories: %+v", got.Bill.Categories)
	}
	for i, c := range got.Bill.Categories {
		if c.Name != contract.UsageCategoryNameValues[i] {
			t.Errorf("category %d = %s, want %s: the ledger and the wire list them in one order", i, c.Name, contract.UsageCategoryNameValues[i])
		}
	}
	// A reading stored before wait existed has no wait key: the bill still
	// answers, with nothing in wait.
	if w := category(t, got.Bill, contract.UsageCategoryNameWait); w.Tokens.Total != 0 {
		t.Fatalf("wait from a reading that never had it: %+v", w)
	}
	if got.Bill.ShareOf != contract.UsageShareOfCost || !near(got.Bill.Total.Cost, 10) || !got.Bill.Total.CostKnown {
		t.Fatalf("total: %+v", got.Bill)
	}
	sum := 0.0
	for _, c := range got.Bill.Categories {
		sum += c.Share
		if c.UpperBound != (c.Name == contract.UsageCategoryNameRules) {
			t.Errorf("%s upper_bound = %v", c.Name, c.UpperBound)
		}
	}
	if !near(sum, 1) {
		t.Fatalf("shares sum to %v", sum)
	}
	impl, rules, delegate := category(t, got.Bill, "impl"), category(t, got.Bill, "rules"), category(t, got.Bill, "delegate")
	if !near(impl.Share, 0.6) || !near(rules.Share, 0.2) || !near(delegate.Share, 0.1) || !near(impl.Tokens.CacheRead, 30) {
		t.Fatalf("impl %+v rules %+v delegate %+v", impl, rules, delegate)
	}
	if len(got.Subagents) != 1 || got.Subagents[0].Conversation != "agent-1" || got.Subagents[0].Calls != 3 {
		t.Fatalf("subagents: %+v", got.Subagents)
	}
	if len(got.Gaps) != 0 || got.Composition != nil {
		t.Fatalf("gaps %+v composition %+v", got.Gaps, got.Composition)
	}
}

// A session with no current reading answers why, never an empty total: gone
// keeps its last reading and says so; one whose transcript is on disk and not
// yet read says not_yet_read.
func TestUsageSessionSaysWhyItHasNoCurrentReading(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	for _, tc := range []struct {
		id     string
		reason contract.UsageReason
		cost   float64
	}{
		{"sess-gone", contract.UsageReasonTranscriptMissing, 4},
		{"sess-new", contract.UsageReasonNotYetRead, 0},
	} {
		code, body := u.get("/v1/usage/sessions/"+tc.id, nil)
		var got contract.UsageSession
		if code != http.StatusOK || json.Unmarshal(body, &got) != nil {
			t.Fatalf("%s: %d %s", tc.id, code, body)
		}
		if got.Reason != tc.reason || !near(got.Bill.Total.Cost, tc.cost) {
			t.Errorf("%s: reason %q cost %v", tc.id, got.Reason, got.Bill.Total.Cost)
		}
		if len(got.Gaps) != 1 || got.Gaps[0].Reason != tc.reason || got.Gaps[0].Counted != (tc.cost > 0) {
			t.Errorf("%s: gaps %+v", tc.id, got.Gaps)
		}
	}
}

// A task is every session that names it; a task only the broker knows is
// not_yet_read. An item is its owner's bill plus what it dispatched.
func TestUsageTaskAndItemAnswerTheirBills(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	code, body := u.get("/v1/usage/tasks/task-1", nil)
	var task contract.UsageTask
	if code != http.StatusOK || json.Unmarshal(body, &task) != nil {
		t.Fatalf("task-1: %d %s", code, body)
	}
	if task.Reason != "" || len(task.Sessions) != 1 || task.Calls != 12 || task.PeakContext != 150000 || !near(task.Bill.Total.Cost, 10) {
		t.Fatalf("task-1: %+v", task)
	}
	code, body = u.get("/v1/usage/tasks/task-2", nil)
	var unread contract.UsageTask
	if code != http.StatusOK || json.Unmarshal(body, &unread) != nil {
		t.Fatalf("task-2: %d %s", code, body)
	}
	if unread.Reason != contract.UsageReasonNotYetRead || len(unread.Gaps) != 1 || unread.Gaps[0].Kind != "task" {
		t.Fatalf("task-2: %+v", unread)
	}
	code, body = u.get("/v1/usage/items/10000000-0000-4000-8000-000000000001", nil)
	var item contract.UsageItem
	if code != http.StatusOK || json.Unmarshal(body, &item) != nil {
		t.Fatalf("item: %d %s", code, body)
	}
	if len(item.Owners) != 1 || item.Owners[0].Session != "sess-read" || len(item.Sessions) != 1 ||
		len(item.Tasks) != 1 || item.Tasks[0].TaskID != "task-2" || !near(item.Bill.Total.Cost, 10) || item.Calls != 12 {
		t.Fatalf("item: %+v", item)
	}
}

// An id nobody knows is a typed 404; one that cannot be an id is a 400; a
// subagent asked for as a session names its session.
func TestUsageRefusesWhatItDoesNotKnow(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	for _, tc := range []struct {
		path string
		want int
		code string
	}{
		{"/v1/usage/sessions/sess-none", http.StatusNotFound, "unknown_session"},
		{"/v1/usage/sessions/agent-1", http.StatusNotFound, "unknown_session"},
		{"/v1/usage/tasks/task-9", http.StatusNotFound, "unknown_task"},
		{"/v1/usage/items/10000000-0000-4000-8000-00000000ffff", http.StatusNotFound, "unknown_item"},
		{"/v1/usage/sessions/a*b", http.StatusBadRequest, "bad_request"},
		{"/v1/usage/projects/p", http.StatusNotImplemented, "not_implemented"},
	} {
		code, body := u.get(tc.path, nil)
		var r contract.Refusal
		if code != tc.want || json.Unmarshal(body, &r) != nil || r.Error != tc.code {
			t.Errorf("%s: %d %s", tc.path, code, body)
		}
	}
}

// Read like the daemon's other machine-read routes: a paired device or this
// machine's orchestrator token, and nobody else.
func TestUsageIsReadWithADeviceOrTheOrchestratorToken(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"no token", map[string]string{}, http.StatusUnauthorized},
		{"a wrong orchestrator token", map[string]string{machineHeader: "not-it"}, http.StatusUnauthorized},
		{"a paired device", map[string]string{"Authorization": "Bearer " + u.f.read}, http.StatusOK},
		{"the orchestrator token", map[string]string{machineHeader: u.f.machine}, http.StatusOK},
	} {
		if code, body := u.get("/v1/usage/sessions/sess-read", tc.headers); code != tc.want {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}
}

// The reading loop reports itself in /v1/diagnostics: fresh after a pass,
// stalled once no pass has ended for three intervals.
func TestDiagnosticsSayWhetherTheLedgerIsStalled(t *testing.T) {
	u := newUsageFixture(t)
	var now atomic.Int64
	now.Store(u.at.UnixNano())
	ledger := newUsageLedger(u.st, u.home)
	ledger.Now = func() time.Time { return time.Unix(0, now.Load()) }
	ledger.Log = func(string, ...any) {}
	useLedger(u.s, ledger)

	read := func() contract.UsageDiagnostics {
		t.Helper()
		d := u.s.UsageDiagnostics()
		if d == nil {
			t.Fatal("no usage diagnostics")
		}
		return *d
	}
	if d := read(); d.Running || d.Stalled || d.At != 0 {
		t.Fatalf("before Run: %+v", d)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ledger.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for ledger.Pulse().At.IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("no pass ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
	d := read()
	if !d.Running || d.Stalled || d.At != u.at.Unix() || d.EverySeconds != 60 || d.StallAfterSeconds != 180 {
		t.Fatalf("fresh: %+v", d)
	}
	now.Store(u.at.Add(3*time.Minute + time.Second).UnixNano())
	if d := read(); !d.Stalled || d.At != u.at.Unix() {
		t.Fatalf("three intervals on: %+v", d)
	}
}

// GET /v1/usage/compare-compaction groups the child tasks by the window their
// records say they were launched with, over the ledger's bills, and names the
// ones it leaves out. It is read like the other usage routes, and a query it
// does not read is refused rather than ignored.
func TestUsageCompareCompactionAnswersTheGroups(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	task := domainledger.BrokerRow{ID: "task-1", Project: "/p", Assistant: "claude", State: "success", CreatedAt: u.at,
		UpdatedAt: u.at, SecretHash: "h", Record: json.RawMessage(`{"task_id":"task-1","assistant":"claude","state":"success",` +
			`"auto_compact_window":300000,"spawned_at":"2026-09-21T00:00:00Z"}`)}
	if err := u.st.Tasks.Broker.SaveBrokerTask(context.Background(), task, nil); err != nil {
		t.Fatal(err)
	}
	code, body := u.get("/v1/usage/compare-compaction?since=1789000000", nil)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var got contract.UsageCompactionComparison
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Since != 1_789_000_000 || got.MinTasks != 5 || len(got.Groups) != 1 {
		t.Fatalf("answer: %s", body)
	}
	g := got.Groups[0]
	// sess-read's own 9 and its subagent's 1.
	if g.Group != "300000" || g.Window != 300_000 || g.Tasks != 1 || g.Sessions != 1 || math.Abs(g.CostTotal-10) > 1e-9 ||
		g.Success != 1 || !g.TooFew || g.SuccessRate != nil || g.Above200kShare != nil {
		t.Fatalf("group: %+v", g)
	}
	if got.Excluded != 1 || len(got.ExcludedTasks) != 1 || got.ExcludedTasks[0].TaskID != "task-2" ||
		got.ExcludedTasks[0].Reason != contract.UsageCompareExcludedReasonNotLaunched {
		t.Fatalf("excluded: %s", body)
	}
	if len(got.NotRecorded) != 1 || got.NotRecorded[0].Name != "finish_refusals" {
		t.Fatalf("not recorded: %s", body)
	}

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/v1/usage/compare-compaction?since=14w", http.StatusBadRequest},
		{"/v1/usage/compare-compaction?limit=3", http.StatusBadRequest},
		{"/v1/usage/compare-compaction?since=1d&since=2d", http.StatusBadRequest},
		{"/v1/usage/compare-compaction/more", http.StatusNotImplemented},
	} {
		code, body := u.get(tc.path, nil)
		if code != tc.want {
			t.Errorf("%s: %d %s", tc.path, code, body)
		}
	}
	if code, _ := u.get("/v1/usage/compare-compaction", map[string]string{}); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, body := u.get("/v1/usage/compare-compaction", map[string]string{"Authorization": "Bearer " + u.f.read}); code != http.StatusOK {
		t.Fatalf("a paired device: %d %s", code, body)
	}
}

// Each session's usage says the window Clawdline launched it with, from the
// record of its task or Root Assignment; a session Clawdline did not launch
// says null, not 0.
func TestUsageSaysWhichWindowASessionWasLaunchedWith(t *testing.T) {
	u := newUsageFixture(t)
	u.seed()
	st := u.st
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       u.s.dir,
		},
	})
	u.s.runtime.Broker = func() *BrokerPort {
		return &BrokerPort{Ledger: broker.Ledger, Coordination: broker.Coordination, Maintenance: broker.Maintenance, Runner: broker}
	}
	ctx := context.Background()
	record, _ := json.Marshal(brokerstate.Record{ID: "task-1", Assistant: "claude", RecordLaunchOptions: brokerstate.RecordLaunchOptions{AutoCompactWindow: ptr(int64(60000))}})
	if err := st.Tasks.Broker.SaveBrokerTask(ctx, domainledger.BrokerRow{ID: "task-1", Project: "/p", Assistant: "claude", State: "running",
		CreatedAt: u.at, UpdatedAt: u.at, SecretHash: "h", Record: record}, nil); err != nil {
		t.Fatal(err)
	}
	assignment, _ := json.Marshal(map[string]any{"id": "ra-1", "assistant": "claude",
		"executor": map[string]any{"terminal_id": "%5", "backend": "tmux", "opened_at": 1, "auto_compact_window": 0}})
	if err := proposalstore.NewHandover(st.DB()).CreateOpened(ctx, domainledger.TableRootAssignments, domainledger.Opened{ID: "ra-1", State: "briefed",
		Record: assignment, CreatedAt: u.at, UpdatedAt: u.at}, nil); err != nil {
		t.Fatal(err)
	}
	u.row(domainledger.UsageRow{Assistant: "claude", Conversation: "sess-root", RootAssignment: "ra-1", ReadAt: u.at, OpeningRead: true},
		map[string]float64{"impl": 1}, `{"calls":2,"peak_context":1000}`)

	window := func(path string) *int64 {
		t.Helper()
		code, body := u.get(path, nil)
		var s contract.UsageSession
		if code != http.StatusOK || json.Unmarshal(body, &s) != nil {
			t.Fatalf("%s: %d %s", path, code, body)
		}
		return s.AutoCompactWindow
	}
	if w := window("/v1/usage/sessions/sess-read"); w == nil || *w != 60000 {
		t.Fatalf("a child launched at 60000 answers %v", w)
	}
	if w := window("/v1/usage/sessions/sess-root"); w == nil || *w != 0 {
		t.Fatalf("a Root Assignment launched with none answers %v, want 0", w)
	}
	if w := window("/v1/usage/sessions/sess-gone"); w != nil {
		t.Fatalf("a session Clawdline did not launch answers %d, want null", *w)
	}
	code, body := u.get("/v1/usage/tasks/task-1", nil)
	var task contract.UsageTask
	if code != http.StatusOK || json.Unmarshal(body, &task) != nil || len(task.Sessions) != 1 {
		t.Fatalf("task-1: %d %s", code, body)
	}
	if w := task.Sessions[0].AutoCompactWindow; w == nil || *w != 60000 {
		t.Fatalf("the task's session answers %v", w)
	}
}

func ptr[T any](v T) *T { return &v }
