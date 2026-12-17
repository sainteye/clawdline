package projectassistant_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	store "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// routineFaultStore fails the first write that puts a never-started routine
// turn back in the queue. The run then ends failed, never replayed, and does
// not stay running with no agent.
type routineFaultStore struct {
	*store.Store
	hits atomic.Int32
}

func (s *routineFaultStore) Commit(ctx context.Context, m app.Mutation) (pa.Receipt, error) {
	if m.RoutineNotStarted && m.Turn != nil && m.Turn.State == pa.TurnQueued && s.hits.Add(1) == 1 {
		return pa.Receipt{}, errors.New("injected storage write failure")
	}
	return s.Store.Commit(ctx, m)
}

func TestAFailedRoutineRetryWriteNeverReplaysTheRoutine(t *testing.T) {
	f := newRoutineIsolationFixture(t)
	f.main(t)
	if err := f.r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	p := &routineRetryProvider{base: f.p, mode: "qualified"}
	faulty := &routineFaultStore{Store: f.s}
	var err error
	f.r, err = app.NewRuntime(app.RuntimeOptions{Repository: faulty, Memory: f.s, WorkBridge: routineIsolationBridge{}, ProjectResolver: routineIsolationResolver{f.b.Project}, Provider: p, Clock: func() time.Time { return f.now }, ID: func() string { return fmt.Sprintf("retry-fault-%d", f.seq.Add(1)) }, Authorize: func(context.Context, pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
		return pa.FeatureState{Enabled: true}, f.source(), nil
	}, Limits: app.RuntimeLimits{MaxBots: 1, PromptTimeout: time.Second, CleanupTimeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	f.schedule(t, "retry-fault", pa.RoutineTrigger{Type: "once", At: f.now.UnixMilli()})
	f.tick(t)
	f.idle(t)
	x := f.export(t)
	if faulty.hits.Load() < 1 || len(x.RoutineRuns) != 1 {
		t.Fatalf("hits %d, runs %+v", faulty.hits.Load(), x.RoutineRuns)
	}
	run := x.RoutineRuns[0]
	turnKey := f.b.Key
	if run.WorkerBotID != "" {
		turnKey = pa.BotKey{MachineID: f.b.Key.MachineID, BotID: run.WorkerBotID}
	}
	turn, err := f.s.Turn(context.Background(), turnKey, run.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.State == pa.TurnRunning || run.State == pa.TurnRunning {
		t.Fatalf("after the failed retry write the routine is still running with no agent: run %s, turn %s", run.State, turn.State)
	}
	for range 3 {
		f.now = f.now.Add(20 * time.Minute)
		f.tick(t)
		f.idle(t)
	}
	if p.opens.Load() != 1 {
		t.Fatalf("the routine was opened %d times; a run whose retry was not recorded must not be replayed", p.opens.Load())
	}
}
