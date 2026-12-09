//go:build darwin || linux

package orchestrator

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

func TestStoragePreparationOutlivesTheShortLeaseRequest(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	defer func() { close(release); waitPreparationIdle(t, b) }()
	b.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return taskresource.Usage{Known: true}, nil
		case <-c.Done():
			return taskresource.Usage{}, c.Err()
		}
	}
	attempt, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic delayed disk preparation"}
	answer, err := b.Coordination.Acquire(attempt, req)
	if err != nil || answer.State != "queued" || answer.HoldReason != "storage_preparing" {
		t.Fatalf("disk preparation consumed the short request: answer=%+v err=%v", answer, err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("background preparation did not start")
	}
	leases, err := b.Coordination.Leases(ctx)
	if err != nil || len(leases) != 1 || leases[0].Holder != nil || len(leases[0].Queue) != 1 {
		t.Fatal("preparation must persist a waiter without holding compilation", leases, err)
	}
}

func TestNewCompileWaiterSurvivesStorageMaintenance(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	now := time.Unix(1700000000, 123000000)
	b.Ledger.Clock = func() time.Time { return now }

	entered := make(chan struct{})
	release := make(chan struct{})
	releaseMaintenance := sync.OnceFunc(func() { close(release) })
	maintenanceDone := make(chan error, 1)
	go func() {
		maintenanceDone <- b.Ledger.Resources.Managed.Maintenance(ctx, func() error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	defer func() {
		releaseMaintenance()
		if err := <-maintenanceDone; err != nil {
			t.Error(err)
		}
		waitPreparationIdle(t, b)
	}()

	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "compile during storage maintenance"}
	if answer, err := b.Coordination.Acquire(ctx, req); err != nil || answer.HoldReason != "storage_preparing" {
		t.Fatal(answer, err)
	}
	finished := resourcesvc.PreparationProgress(&b.Ledger.Resources).Done
	select {
	case <-finished:
		t.Fatal("the first liveness check cancelled a fresh persisted waiter")
	case <-time.After(time.Duration(leaseRetry)*time.Second + 250*time.Millisecond):
	}

	releaseMaintenance()
	waitPreparationIdle(t, b)
	events, err := b.Ledger.Store.Events.LatestEvents(ctx, "resource.preparation.finished", []string{req.RequestID})
	if err != nil || len(events) != 1 {
		t.Fatal("the original worker did not prepare the lease", events, err)
	}
	if answer, err := b.Coordination.Acquire(ctx, req); err != nil || answer.State != "granted" {
		t.Fatal(answer, err)
	}
}

func waitPreparationIdle(t *testing.T, b *Broker) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for {
		busy := resourcesvc.PreparationProgress(&b.Ledger.Resources).Running
		if !busy {
			return
		}
		if time.Now().After(end) {
			t.Fatal("preparation did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}
func preparedLease(t *testing.T, b *Broker, ctx context.Context, req brokerstate.LeaseRequest) dispatchsvc.LeaseAnswer {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for {
		a, err := b.Coordination.Acquire(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if a.State == "granted" {
			return a
		}
		if time.Now().After(end) {
			t.Fatal("prepared request never acquired its lease", a)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestPreparationCoalescesPollsAndOnlyGrantsAfterReadiness(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	var calls atomic.Int32
	release := make(chan struct{})
	closed := false
	b.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
		calls.Add(1)
		select {
		case <-release:
			return taskresource.Usage{Known: true}, nil
		case <-c.Done():
			return taskresource.Usage{}, c.Err()
		}
	}
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic coalesced preparation"}
	t.Cleanup(func() {
		if !closed {
			close(release)
		}
		b.Ledger.Resources.CancelPreparation(req.RequestID)
		waitPreparationIdle(t, b)
	})
	for i := 0; i < 10; i++ {
		a, err := b.Coordination.Acquire(ctx, req)
		if err != nil || a.State != "queued" {
			t.Fatal(a, err)
		}
	}
	close(release)
	closed = true
	waitPreparationIdle(t, b)
	a := preparedLease(t, b, ctx, req)
	if a.LeaseID == "" || calls.Load() != 1 {
		t.Fatal("duplicate poll repeated the preparation", a, calls.Load())
	}
	if _, err := b.Coordination.Release(ctx, dispatchsvc.LeaseOwner{Resource: brokerstate.ResourceCompile, RequestID: req.RequestID}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Coordination.Acquire(ctx, req); refusalCode(err) != "lease_completed" {
		t.Fatal("released identity started another compilation", err)
	}
}

func TestCancelledInFlightPreparationStopsWithoutALateResult(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	entered := make(chan struct{})
	b.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
		close(entered)
		<-c.Done()
		return taskresource.Usage{}, c.Err()
	}
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic cancelled preparation"}
	if _, err := b.Coordination.Acquire(ctx, req); err != nil {
		t.Fatal(err)
	}
	<-entered
	if _, err := b.Coordination.Cancel(ctx, dispatchsvc.LeaseOwner{Resource: brokerstate.ResourceCompile, RequestID: req.RequestID}); err != nil {
		t.Fatal(err)
	}
	waitPreparationIdle(t, b)
	results, err := b.Ledger.Store.Events.LatestEvents(ctx, "resource.preparation.finished", []string{req.RequestID})
	if err != nil || len(results) != 0 {
		t.Fatal("cancelled work published a late result", results, err)
	}
	if _, err := b.Coordination.Acquire(ctx, req); refusalCode(err) != "lease_cancelled" {
		t.Fatal(err)
	}
}

func TestStoppingResourceWorkersPreservesTheWaiterWithoutGranting(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	entered := make(chan struct{})
	b.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
		close(entered)
		<-c.Done()
		return taskresource.Usage{}, c.Err()
	}
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic daemon stop"}
	if _, err := b.Coordination.Acquire(ctx, req); err != nil {
		t.Fatal(err)
	}
	<-entered
	stop, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := b.Ledger.Resources.StopWorkers(stop); err != nil {
		t.Fatal(err)
	}
	st, err := testSQLite(b.Ledger.Store).Tasks.Coord.Lease(ctx, brokerstate.ResourceCompile, compileKey)
	if err != nil || st.Holder != nil || len(st.Waiters) != 1 {
		t.Fatal(st, err)
	}
}
func TestCancelledPreparationCannotLaterGrantOrReuseItsReadyResult(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic cancellation"}
	if a, err := b.Coordination.Acquire(ctx, req); err != nil || a.State != "queued" {
		t.Fatal(a, err)
	}
	waitPreparationIdle(t, b)
	if _, err := b.Coordination.Cancel(ctx, dispatchsvc.LeaseOwner{Resource: brokerstate.ResourceCompile, RequestID: req.RequestID}); err != nil {
		t.Fatal(err)
	}
	if a, err := b.Coordination.Acquire(ctx, req); refusalCode(err) != "lease_cancelled" || a.State == "granted" {
		t.Fatal("cancelled request reused a ready proof", a, err)
	}
	st, err := testSQLite(b.Ledger.Store).Tasks.Coord.Lease(ctx, brokerstate.ResourceCompile, compileKey)
	if err != nil || st.Holder != nil || len(st.Waiters) != 0 {
		t.Fatal(st, err)
	}
}
func TestPreparationRestartRequiresAFreshServiceProof(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic restart"}
	if _, err := b.Coordination.Acquire(ctx, req); err != nil {
		t.Fatal(err)
	}
	waitPreparationIdle(t, b)
	old := b.Ledger.Resources.Managed
	next := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     b.Ledger.Store,
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, AsyncAdmission: true, Managed: &taskresources.Service{Store: old.Store, FS: old.FS, Owner: old.Owner, FreeSpace: old.FreeSpace, OtherUsage: old.OtherUsage}},
		},
	})
	var calls atomic.Int32
	next.Ledger.Resources.Managed.OtherUsage = func(context.Context) (taskresource.Usage, error) {
		calls.Add(1)
		return taskresource.Usage{Known: true}, nil
	}
	if a, err := next.Coordination.Acquire(ctx, req); err != nil || a.State != "queued" {
		t.Fatal("old incarnation authorized a new broker", a, err)
	}
	preparedLease(t, next, ctx, req)
	waitPreparationIdle(t, next)
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestExpiredPreparationRequiresAnotherMeasurement(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	var calls atomic.Int32
	b.Ledger.Resources.Managed.OtherUsage = func(context.Context) (taskresource.Usage, error) {
		calls.Add(1)
		return taskresource.Usage{Known: true}, nil
	}
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic expired proof"}
	if _, err := b.Coordination.Acquire(ctx, req); err != nil {
		t.Fatal(err)
	}
	waitPreparationIdle(t, b)
	events, err := b.Ledger.Store.Events.LatestEvents(ctx, "resource.preparation.finished", []string{req.RequestID})
	if err != nil {
		t.Fatal(err)
	}
	var result resourcesvc.PreparationReceipt
	if err := json.Unmarshal(events[req.RequestID].Payload, &result); err != nil {
		t.Fatal(err)
	}
	result.At -= taskresource.PreparationReadySecondsLimit + 1
	raw, _ := json.Marshal(result)
	if err := b.Ledger.Store.Events.Append(ctx, ledger.Event{Kind: "resource.preparation.finished", Subject: req.RequestID, Payload: raw}); err != nil {
		t.Fatal(err)
	}
	if a, err := b.Coordination.Acquire(ctx, req); err != nil || a.State != "queued" {
		t.Fatal("expired readiness granted a lease", a, err)
	}
	preparedLease(t, b, ctx, req)
	waitPreparationIdle(t, b)
	if calls.Load() != 2 {
		t.Fatal("expiry did not require fresh accounting", calls.Load())
	}
}
func TestPreparationReturnsDurableHardCapacityRefusalWithoutHoldingLease(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	b.Ledger.Resources.Managed.FreeSpace = func() (int64, error) { return 1, nil }
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic reserve pressure"}
	if a, err := b.Coordination.Acquire(ctx, req); err != nil || a.State != "queued" {
		t.Fatal(a, err)
	}
	waitPreparationIdle(t, b)
	for attempt := 0; attempt < 2; attempt++ {
		_, err := b.Coordination.Acquire(ctx, req)
		ref, ok := err.(model.Refusal)
		if !ok || ref.Status != 507 || ref.Code != "disk_reserve_unavailable" {
			t.Fatalf("attempt %d: expected the durable 507 refusal, got %v", attempt, err)
		}
	}
	events, err := b.Ledger.Store.Events.LatestEvents(ctx, "resource.preparation.finished", []string{req.RequestID})
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	st, err := testSQLite(b.Ledger.Store).Tasks.Coord.Lease(ctx, brokerstate.ResourceCompile, compileKey)
	if err != nil || st.Holder != nil || len(st.Waiters) != 0 {
		t.Fatal(st, err)
	}
}

func TestPreparationIgnoresAnOlderMeasurementChangedReceipt(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	b.Ledger.Resources.AsyncAdmission = true
	req := brokerstate.LeaseRequest{Resource: brokerstate.ResourceCompile, RequestID: uuid.NewString(), Holder: "synthetic old measurement refusal"}
	old := resourcesvc.PreparationReceipt{
		Identity: resourcesvc.PreparationIdentity(ledger.LeaseRow{}),
		Refusal:  &model.Refusal{Status: 503, Code: "resource_measurement_changed"},
	}
	payload, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Ledger.Store.Events.Append(ctx, ledger.Event{Kind: "resource.preparation.finished", Subject: req.RequestID, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if a, err := b.Coordination.Acquire(ctx, req); err != nil || a.State != "queued" {
		t.Fatal("an old transient receipt prevented fresh preparation", a, err)
	}
	waitPreparationIdle(t, b)
	preparedLease(t, b, ctx, req)
}
