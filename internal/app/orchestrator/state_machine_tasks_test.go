package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/task"
)

var machineClaims = [machineSlots]string{"src", "src/child.go", "src/nested", "other", "other/file.go", "src-peer"}

// The model represents the overlap graph directly, independent of the
// broker's path normalization and prefix matching. Each slot uses its own root.
var machineOverlaps = [machineSlots]uint8{
	1<<1 | 1<<2, 1 << 0, 1 << 0, 1 << 4, 1 << 3, 0,
}

type machineTask struct {
	state      model.State
	accepted   time.Time
	noticeID   string
	acked      time.Time
	firstSend  time.Time
	deliveries int
	sends      int
	due        time.Time
}

func (m *brokerMachine) dispatch(slot int, fail bool) {
	m.t.Helper()
	id := machineID('c', slot)
	want := &m.tasks[slot]
	launcher := m.host.Host.Launcher.(*machineLauncher)
	before := launcher.opens.Load()
	launcher.fail = fail
	req := dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true}
	if want.state != "" {
		// An admitted key still replays after its inventory receipt gets stale.
		res, err := m.broker.Dispatch.Dispatch(m.ctx, req)
		m.must(err)
		if !res.Replayed || res.Record.ID != id || res.Record.State != want.state || launcher.opens.Load() != before {
			m.t.Fatalf("dispatch replay for %s returned %+v or opened a second tab", id, res)
		}
		return
	}
	req = m.freshDispatchRequest(slot)
	for i, other := range m.tasks {
		if other.state != "" && !other.state.Terminal() && machineOverlaps[slot]&(1<<i) != 0 {
			_, err := m.broker.Dispatch.Dispatch(m.ctx, req)
			m.code(err, "workspace_busy")
			if launcher.opens.Load() != before {
				m.t.Fatal("a refused dispatch opened a tab")
			}
			return
		}
	}
	got, err := m.broker.Dispatch.Dispatch(m.ctx, req)
	m.must(err)
	want.state = model.StateSpawning
	if fail {
		want.state = model.StateSpawnFailed
		m.rememberNotice(want, got.Record)
	}
	if got.Replayed || got.Record.ID != id || got.Record.State != want.state || launcher.opens.Load() != before+1 {
		m.t.Fatalf("first dispatch for %s returned state %s, wanted %s (spawn: %q, launches: %d→%d)",
			id, got.Record.State, want.state, got.Record.SpawnError, before, launcher.opens.Load())
	}
}

func (m *brokerMachine) freshDispatchRequest(slot int) dispatchsvc.DispatchRequest {
	m.t.Helper()
	return m.prepareDispatchRequest(slot, slot, brokerstate.IsolationNone)
}

func (m *brokerMachine) prepareDispatchRequest(slot, root int, isolation string, graphs ...*outboxsvc.Graph) dispatchsvc.DispatchRequest {
	m.t.Helper()
	id := machineID('c', slot)
	brief := map[string]any{
		"isolation": isolation, "claims": []string{machineClaims[slot]},
		"root": map[string]any{"session_id": machineID('b', root), "assistant": "claude"},
	}
	if len(graphs) > 0 {
		brief["graph"] = graphs[0]
	}
	writeBrief(m.t, m.broker, id, m.project, brief)
	inv, err := m.broker.Maintenance.ReadInventory(m.ctx, m.project, nil)
	// The inventory route currently recognizes slash-rooted repositories.
	// Dispatch permits a missing receipt when that route cannot read the project.
	if filepath.Separator == '/' {
		m.must(err)
	}
	return dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true, Generation: inv.Generation}
}

func (m *brokerMachine) moveTask(op machineOp, slot int) {
	m.t.Helper()
	want := &m.tasks[slot]
	if want.state == "" {
		return
	}
	id := machineID('c', slot)
	switch op {
	case opAccept:
		got, err := m.broker.Ledger.Accept(m.ctx, id, w1Secret)
		if want.state.Terminal() {
			m.code(err, "not_live")
			return
		}
		m.must(err)
		if want.accepted.IsZero() {
			want.accepted = m.now
		}
		want.state = model.StateBriefed
		if !got.AcceptedAt.Equal(want.accepted) {
			m.t.Fatalf("acceptance receipt changed: got %v want %v", got.AcceptedAt, want.accepted)
		}
	case opCancel:
		got, err := m.broker.Dispatch.CancelTask(m.ctx, id, "cancelled by test", id, dispatchsvc.CancelCaller{Person: true, Principal: "test"})
		if want.state.Terminal() && want.state != model.StateCancelled {
			m.code(err, "task_already_terminal")
			return
		}
		m.must(err)
		if got.Replayed != (want.state == model.StateCancelled) {
			m.t.Fatalf("cancellation replay = %v for state %s", got.Replayed, want.state)
		}
		want.state = model.StateCancelled
		m.rememberNotice(want, got.Record)
	case opSuccess, opFailure:
		m.completeTask(want, id, op)
	}
}

func (m *brokerMachine) completeTask(want *machineTask, id string, op machineOp) {
	m.t.Helper()
	if want.state.Terminal() {
		m.code(m.broker.Complete(m.ctx, id, w1Secret), "already_done")
		return
	}
	want.state = model.StateSuccess
	if op == opFailure {
		want.state = model.StateFailure
	}
	result := task.Result{Protocol: brokerstate.Protocol, TaskID: id, Secret: w1Secret, Status: string(want.state), Summary: "fixture result"}
	body, err := json.Marshal(result)
	m.must(err)
	m.must(os.WriteFile(filepath.Join(m.broker.Ledger.Resources.Tasks.Path(id), "result.json"), body, 0o600))
	m.must(m.broker.Complete(m.ctx, id, w1Secret))
	r, _, err := m.broker.Ledger.Record(m.ctx, id)
	m.must(err)
	m.rememberNotice(want, r)
}

func (m *brokerMachine) rememberNotice(want *machineTask, got brokerstate.Record) {
	m.t.Helper()
	if got.Notice == nil || got.Notice.ID == "" {
		m.t.Fatalf("settled task %s has no completion notice", got.ID)
	}
	if want.noticeID == "" {
		want.noticeID, want.due = got.Notice.ID, m.now
	}
}

func (m *brokerMachine) checkTasks() {
	m.t.Helper()
	want := make(map[string]int)
	for i, task := range m.tasks {
		if task.state != "" {
			want[machineID('c', i)] = i
		}
	}
	records, bad, err := m.broker.Ledger.Ledger(m.ctx)
	m.must(err)
	if len(bad) != 0 || len(records) != len(want)+m.checkoutCount() {
		m.t.Fatalf("durable task count = %d (unreadable %d), want %d", len(records), len(bad), len(want)+m.checkoutCount())
	}
	var live uint8
	for _, r := range records {
		i, ok := want[r.ID]
		if !ok {
			continue // The checkout fixtures have their own assertions.
		}
		delete(want, r.ID)
		s := &m.tasks[i]
		if r.State != s.state || !r.AcceptedAt.Equal(s.accepted) || !slices.Equal(r.Claims, []string{machineClaims[i]}) {
			m.t.Fatalf("task %d: state=%s accepted=%v claims=%v, model=%+v", i, r.State, r.AcceptedAt, r.Claims, s)
		}
		if !r.State.Terminal() {
			if r.Isolation != brokerstate.IsolationNone || live&machineOverlaps[i] != 0 {
				m.t.Fatalf("task %d overlaps another active shared-tree claim", i)
			}
			live |= 1 << i
		}
		m.checkNotice(r, s)
	}
	if len(want) != 0 {
		m.t.Fatalf("durable task IDs missing: %v", want)
	}
	m.checkTaskEvents()
}

func (m *brokerMachine) checkTaskEvents() {
	m.t.Helper()
	rows, err := m.db.DB().Reader().QueryContext(m.ctx, `SELECT subject, kind, count(*) FROM events
		WHERE kind IN ('task.queued', 'task.accepted', 'task.success', 'task.failure', 'task.cancelled',
			'task.spawn_failed', 'task.completion.delivered', 'task.completion.acknowledged')
		GROUP BY subject, kind`)
	m.must(err)
	defer rows.Close()
	counts := map[[2]string]int{}
	for rows.Next() {
		var id, kind string
		var count int
		m.must(rows.Scan(&id, &kind, &count))
		counts[[2]string{id, kind}] = count
	}
	m.must(rows.Err())
	for i, task := range m.tasks {
		id := machineID('c', i)
		queued, acked := 0, 0
		if task.state != "" {
			queued = 1
		}
		if !task.acked.IsZero() {
			acked = 1
		}
		if q, d, a := counts[[2]string{id, "task.queued"}], counts[[2]string{id, "task.completion.delivered"}],
			counts[[2]string{id, "task.completion.acknowledged"}]; q != queued || d != task.deliveries || a != acked {
			m.t.Fatalf("task %s event counts queued/delivered/acknowledged = %d/%d/%d, want %d/%d/%d", id, q, d, a, queued, task.deliveries, acked)
		}
		if n := counts[[2]string{id, "task.accepted"}]; n != machineCount(!task.accepted.IsZero()) {
			m.t.Fatalf("task %s recorded %d acceptances, receipt at %v", id, n, task.accepted)
		}
		for _, terminal := range []model.State{model.StateSuccess, model.StateFailure, model.StateCancelled, model.StateSpawnFailed} {
			if n := counts[[2]string{id, "task." + string(terminal)}]; n != machineCount(task.state == terminal) {
				m.t.Fatalf("task %s recorded %d %s settlements, model state %s", id, n, terminal, task.state)
			}
		}
	}
}

func machineCount(occurred bool) int {
	if occurred {
		return 1
	}
	return 0
}

type machineAdmissionBarrier struct {
	brokerstate.BrokerTaskRepository
	brokerstate.BrokerOutboxRepository
	firstID   string
	atWrite   chan struct{}
	resume    chan struct{}
	planned   chan struct{}
	planOnce  sync.Once
	committed atomic.Bool
}

func (s *machineAdmissionBarrier) CreateBrokerTaskTx(ctx context.Context, row ledger.BrokerRow, events []ledger.Event, effects []ledger.Effect, also func(ports.BrokerTaskTx) error) ([]int64, error) {
	if row.ID != s.firstID {
		return s.BrokerTaskRepository.CreateBrokerTaskTx(ctx, row, events, effects, also)
	}
	close(s.atWrite)
	select {
	case <-s.resume:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ids, err := s.BrokerTaskRepository.CreateBrokerTaskTx(ctx, row, events, effects, also)
	s.committed.Store(err == nil)
	return ids, err
}

func (s *machineAdmissionBarrier) Owner() string {
	select {
	case <-s.atWrite:
		s.planOnce.Do(func() { close(s.planned) })
	default:
	}
	return s.BrokerOutboxRepository.Owner()
}

func (s *machineAdmissionBarrier) BrokerTasksInState(ctx context.Context, states []string) ([]ledger.BrokerRow, error) {
	if _, contender := ctx.(*machineAdmissionContext); contender && !s.committed.Load() {
		return nil, errors.New("contender read live tasks before the first admission committed")
	}
	return s.BrokerTaskRepository.BrokerTasksInState(ctx, states)
}

// Observe the contender's cancellation channel after it completes planning.
// After Owner, the ordinary dispatch's next cancellation wait is admission.
type machineAdmissionContext struct {
	context.Context
	planned <-chan struct{}
	waiting chan struct{}
	once    sync.Once
}

func (c *machineAdmissionContext) Done() <-chan struct{} {
	select {
	case <-c.planned:
		c.once.Do(func() { close(c.waiting) })
	default:
	}
	return c.Context.Done()
}

func concurrentAdmissions[R any](m *brokerMachine, firstID string, first, second R, admit func(context.Context, R) (dispatchsvc.Dispatched, error), deadline time.Duration, whileWaiting func()) error {
	t := m.t
	t.Helper()
	barrier := &machineAdmissionBarrier{
		BrokerTaskRepository:   m.broker.Ledger.Store.Tasks,
		BrokerOutboxRepository: m.broker.Ledger.Store.Outbox,
		firstID:                firstID,
		atWrite:                make(chan struct{}), resume: make(chan struct{}), planned: make(chan struct{}),
	}
	m.broker.Ledger.Store.Tasks = barrier
	m.broker.Ledger.Store.Outbox = barrier
	defer func() {
		m.broker.Ledger.Store.Tasks = barrier.BrokerTaskRepository
		m.broker.Ledger.Store.Outbox = barrier.BrokerOutboxRepository
	}()

	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	var running sync.WaitGroup
	resume := sync.OnceFunc(func() { close(barrier.resume) })
	defer func() {
		cancel()
		resume()
		running.Wait()
	}()
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	dispatch := func(ctx context.Context, req R, done chan<- error) {
		running.Go(func() {
			_, err := admit(ctx, req)
			done <- err
		})
	}
	dispatch(ctx, first, firstDone)
	select {
	case <-barrier.atWrite:
	case err := <-firstDone:
		t.Fatalf("first admission ended before the write barrier: %v", err)
	case <-ctx.Done():
		t.Fatal("first admission never reached its write")
	}

	secondCtx := ctx
	if deadline > 0 {
		var cancelSecond context.CancelFunc
		secondCtx, cancelSecond = context.WithTimeout(ctx, deadline)
		defer cancelSecond()
	}
	contender := &machineAdmissionContext{Context: secondCtx, planned: barrier.planned, waiting: make(chan struct{})}
	dispatch(contender, second, secondDone)
	select {
	case <-contender.waiting:
	case err := <-secondDone:
		t.Fatalf("contender finished before reaching admission: %v", err)
	case <-ctx.Done():
		t.Fatal("contender never reached admission while the first write was paused")
	}
	if whileWaiting != nil {
		whileWaiting()
	}

	var err error
	if deadline > 0 {
		select {
		case err = <-secondDone:
			if barrier.committed.Load() {
				t.Fatal("the first admission committed before the contender returned")
			}
		case <-ctx.Done():
			t.Fatal("contender did not return on its own deadline")
		}
	}
	resume()
	m.must(<-firstDone)
	if deadline == 0 {
		err = <-secondDone
	}
	return err
}

func TestConcurrentSharedClaimsHaveOneAdmission(t *testing.T) {
	m := newBrokerMachine(t)
	first, second := m.freshDispatchRequest(0), m.freshDispatchRequest(1)
	m.code(concurrentAdmissions(m, first.TaskID, first, second, m.broker.Dispatch.Dispatch, 0, nil), "workspace_busy")
	m.tasks[0].state = model.StateSpawning
	m.check()
	m.moveTask(opCancel, 0)
	m.dispatch(1, false)
	m.check()
}

func TestDispatchDeadlineWhileAdmissionIsHeld(t *testing.T) {
	m := newBrokerMachine(t)
	first, second := m.freshDispatchRequest(0), m.freshDispatchRequest(1)
	if err := concurrentAdmissions(m, first.TaskID, first, second, m.broker.Dispatch.Dispatch, 100*time.Millisecond, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting dispatch returned %v, want its own deadline", err)
	}
	m.tasks[0].state = model.StateSpawning
	m.check()
}

func TestConcurrentIsolatedCapacityHasOneAdmission(t *testing.T) {
	m := newBrokerMachine(t)
	m.broker.Dispatch.MaxChildren = 1
	first := m.prepareDispatchRequest(0, 0, brokerstate.IsolationWorktree)
	second := m.prepareDispatchRequest(1, 0, brokerstate.IsolationWorktree)
	m.code(concurrentAdmissions(m, first.TaskID, first, second, m.broker.Dispatch.Dispatch, 0, nil), "over_capacity")
	rows, err := m.broker.Ledger.LiveTasks(m.ctx)
	m.must(err)
	if len(rows) != 1 || rows[0].ID != first.TaskID || rows[0].State != model.StateSpawning || rows[0].Isolation != brokerstate.IsolationWorktree {
		t.Fatalf("want one launched isolated task, got %+v", rows)
	}
	if opens := m.host.Host.Launcher.(*machineLauncher).opens.Load(); opens != 1 {
		t.Fatalf("opened %d tabs for one isolated slot", opens)
	}
}

func TestConcurrentDispatchWaitLeavesTerminalLaneAvailable(t *testing.T) {
	m := newBrokerMachine(t)
	m.broker.Dispatch.Lanes = lane.New(2)
	first, second := m.freshDispatchRequest(0), m.freshDispatchRequest(1)
	m.code(concurrentAdmissions(m, first.TaskID, first, second, m.broker.Dispatch.Dispatch, 0, func() {
		release, err := m.broker.Dispatch.Lanes.Acquire(m.ctx, w2Target)
		m.must(err)
		release()
	}), "workspace_busy")

	// With every terminal slot occupied, a task that cannot use the
	// workspace must still receive the workspace refusal.
	for _, terminal := range []string{w2Source, w2Target} {
		release, err := m.broker.Dispatch.Lanes.Acquire(m.ctx, terminal)
		m.must(err)
		defer release()
	}
	// Refresh the receipt after the first dispatch changed the inventory.
	second = m.freshDispatchRequest(1)
	_, err := m.broker.Dispatch.Dispatch(m.ctx, second)
	m.code(err, "workspace_busy")
}

func TestConcurrentGraphWorktreesAdmitOneTaskPerNode(t *testing.T) {
	m := newBrokerMachine(t)
	first := m.prepareDispatchRequest(0, 0, brokerstate.IsolationWorktree, w6Graph("a"))
	second := m.prepareDispatchRequest(1, 1, brokerstate.IsolationWorktree, w6Graph("a"))
	m.code(concurrentAdmissions(m, first.TaskID, first, second, m.broker.Dispatch.Dispatch, 0, nil), "graph_node_active")
	rows, err := m.broker.Ledger.LiveTasks(m.ctx)
	m.must(err)
	if len(rows) != 1 || rows[0].ID != first.TaskID || rows[0].Worktree == nil {
		t.Fatalf("want one admitted worktree task for this graph node, got %+v", rows)
	}
}

func TestConcurrentCallbackCapacityAdmitsOnlyOneContender(t *testing.T) {
	if !brokerstate.CallbackSupported {
		t.Skip("callback process groups are unavailable")
	}
	m := newBrokerMachine(t)
	// Leave the recorded start unattended so the winner keeps the last slot.
	m.ctx = context.WithValue(m.ctx, machineRelayFault{}, opBeforeStart)
	root := model.RootRef{SessionID: rootConversation, Assistant: "claude"}
	for i := 0; i < brokerstate.MaxCallbacksPerRoot-1; i++ {
		m.must(m.broker.Ledger.Save(m.ctx, brokerstate.Record{
			Protocol: brokerstate.Protocol, ID: machineID('d', i), Assistant: "claude",
			Kind: dispatchsvc.TaskKindCallback, Title: "A running callback", State: model.StateBriefed, CreatedAt: m.now,
			Root: &root, Callback: &model.Callback{Dir: m.project},
		}, "", "task.queued"))
	}
	first := dispatchsvc.CallbackRequest{TaskID: machineID('d', brokerstate.MaxCallbacksPerRoot-1), Title: "Run the first callback", Argv: []string{"true"}, Dir: m.project, Root: root}
	second := first
	second.TaskID = machineID('d', brokerstate.MaxCallbacksPerRoot)
	m.code(concurrentAdmissions(m, first.TaskID, first, second, m.broker.Dispatch.StartCallback, 0, nil), "callback_capacity")
	rows, err := m.broker.Ledger.LiveTasks(m.ctx)
	m.must(err)
	if len(rows) != brokerstate.MaxCallbacksPerRoot {
		t.Fatalf("want %d active callbacks, got %d", brokerstate.MaxCallbacksPerRoot, len(rows))
	}
}
