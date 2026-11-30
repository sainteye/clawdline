package projectassistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// The incident: the broker accepted the task, the reply never reached the
// Bot, and the Bot only has its idempotency key. The key must find the same
// task_id, and a resend with that key must not create a second task.
func TestWorkReceiptFindsAcceptedTaskWhoseReplyWasLost(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx := context.Background()
	bot, _ := repo.Bot(ctx, q.Command.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	repo.setFailProjection(true)
	if _, err := bridge.Dispatch(ctx, q); err == nil {
		t.Fatal("the lost reply was not modelled")
	}
	repo.setFailProjection(false)
	got, err := bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil {
		t.Fatal(err)
	}
	want := orchestrator.AssistantTaskID(q.Command)
	if got.State != WorkReceiptAccepted || got.TaskID != want || got.Link == nil || got.Link.TaskID != want || got.SafeToResend {
		t.Fatalf("receipt %+v, want accepted %s", got, want)
	}
	if link, err := bridge.Dispatch(ctx, q); err != nil || link.TaskID != want {
		t.Fatalf("same-key resend %+v %v", link, err)
	}
	waitBridgeSpawn(t, broker, want)
	rows, _, err := broker.Records(ctx)
	if err != nil || len(rows) != 1 || launcher.calls.Load() != 1 {
		t.Fatalf("task created more than once: rows=%d launches=%d %v", len(rows), launcher.calls.Load(), err)
	}
}

func TestWorkReceiptSaysSafeToResendWhenBrokerWasNeverAsked(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx := context.Background()
	bot, _ := repo.Bot(ctx, q.Command.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	got, err := bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptNotAccepted || !got.SafeToResend || got.TaskID != "" {
		t.Fatalf("receipt %+v %v", got, err)
	}
	link, err := bridge.Dispatch(ctx, q)
	if err != nil || link.TaskID != orchestrator.AssistantTaskID(q.Command) {
		t.Fatalf("safe resend %+v %v", link, err)
	}
	if got, err = bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey); err != nil || got.State != WorkReceiptAccepted || got.TaskID != link.TaskID {
		t.Fatalf("after resend %+v %v", got, err)
	}
	waitBridgeSpawn(t, broker, link.TaskID)
	rows, _, _ := broker.Records(ctx)
	if len(rows) != 1 || launcher.calls.Load() != 1 {
		t.Fatalf("rows=%d launches=%d", len(rows), launcher.calls.Load())
	}
}

func TestWorkReceiptStaysUndeterminedWhenBrokerAdmissionIsUnknown(t *testing.T) {
	bridge, _, repo, _, q, _ := newBridgeFixture(t)
	ctx := context.Background()
	id := orchestrator.AssistantTaskID(q.Command)
	bot, _ := repo.Bot(ctx, q.Command.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	bot, _ = repo.Bot(ctx, q.Command.Key)
	prepare := bridgeCommand(q.Command.Key, "bridge-prepare-"+id, orchestrator.AssistantRequestHash(q))
	if _, err := bridge.commit(ctx, bot, Mutation{Command: prepare, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: id}}); err != nil {
		t.Fatal(err)
	}
	got, err := bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptUndetermined || got.SafeToResend || got.Reason != "broker_admission_unknown" {
		t.Fatalf("receipt %+v %v", got, err)
	}

}

// Another Bot's key lives in another namespace. Another conversation of this
// Bot reads its receipt; a task of this Bot recorded under another Project
// answers exactly like a key never used.
func TestWorkReceiptRefusesKeysThisDispatcherDoesNotOwn(t *testing.T) {
	bridge, broker, _, current, q, _ := newBridgeFixture(t)
	ctx := context.Background()
	link, err := bridge.Dispatch(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	waitBridgeSpawn(t, broker, link.TaskID)
	_, unused := bridge.Receipt(ctx, q.Actor, "never-used")
	if pa.Code(unused) != pa.NotFound {
		t.Fatalf("unused key: %v", unused)
	}
	base := *current
	moved := q.Actor.Fence
	moved.ConversationID = "another-chat"
	current.Fence = moved
	other, err := bridge.o.Broker.AssistantAuthority.Issue(ctx, moved, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := bridge.Receipt(ctx, other, q.Command.IdempotencyKey); err != nil || got.State != WorkReceiptAccepted {
		t.Fatalf("another conversation of the Bot: %+v %v", got, err)
	}
	*current = base
	elsewhere := q.Actor.Fence
	elsewhere.Project.ProjectID = "another-project"
	current.Fence, current.Project.Scope = elsewhere, elsewhere.Project
	foreignActor, err := bridge.o.Broker.AssistantAuthority.Issue(ctx, elsewhere, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	_, foreign := bridge.Receipt(ctx, foreignActor, q.Command.IdempotencyKey)
	if pa.Code(foreign) != pa.NotFound || foreign.Error() != unused.Error() {
		t.Fatalf("foreign owner %v differs from unused %v", foreign, unused)
	}
}

func TestWorkReceiptWhileLaunchOutlivesCaller(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	launcher.open = func(ctx context.Context) error {
		close(entered)
		<-release
		return ctx.Err()
	}
	other := q.Command
	other.IdempotencyKey = "other"
	bot, _ := repo.Bot(ctx, other.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: other, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	type reply struct {
		link pa.WorkLink
		err  error
	}
	dispatched := make(chan reply, 1)
	go func() {
		link, err := bridge.Dispatch(ctx, q)
		dispatched <- reply{link, err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("launcher was never entered")
	}
	want := orchestrator.AssistantTaskID(q.Command)
	checkCtx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	got, err := bridge.Receipt(checkCtx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptAccepted || got.TaskID != want || got.Link == nil || got.Link.State != pa.WorkAccepted {
		t.Errorf("receipt while launch is blocked: %+v %v", got, err)
	}
	idle, err := bridge.Receipt(checkCtx, q.Actor, other.IdempotencyKey)
	if err != nil || idle.State != WorkReceiptNotAccepted || !idle.SafeToResend {
		t.Errorf("unrelated key while launch is blocked: %+v %v", idle, err)
	}
	select {
	case out := <-dispatched:
		if out.err != nil || out.link.TaskID != want {
			t.Fatalf("dispatch before its deadline: %+v", out)
		}
	case <-ctx.Done():
		t.Fatal("dispatch waited for launch past the caller deadline")
	}
	resend, err := bridge.Dispatch(checkCtx, q)
	if err != nil || resend.TaskID != want || launcher.calls.Load() != 1 {
		t.Fatalf("same-key resend while launch is blocked: %+v %v, launches=%d", resend, err, launcher.calls.Load())
	}
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal(ctx.Err())
	}
	release <- struct{}{}
	settle, cancelSettle := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelSettle()
	for {
		row, _, err := broker.Record(settle, want)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != orchestrator.StateQueued {
			if row.ChildTerminalID == "" || row.State == orchestrator.StateSpawnFailed {
				t.Fatalf("launch failed after the original caller expired: state=%s error=%s", row.State, row.SpawnError)
			}
			break
		}
		select {
		case <-time.After(time.Millisecond):
		case <-settle.Done():
			t.Fatal("launch did not settle")
		}
	}
}

func TestWorkReceiptOnlyItsOwnKeyIsPreparing(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	prepare := "bridge-prepare-" + orchestrator.AssistantTaskID(q.Command)
	repo.beforeCommit = func(m Mutation) {
		if m.Command.IdempotencyKey == prepare {
			close(entered)
			<-release
		}
	}
	other := q.Command
	other.IdempotencyKey = "unrelated"
	bot, _ := repo.Bot(ctx, other.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: other, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	dispatched := make(chan error, 1)
	go func() {
		_, err := bridge.Dispatch(ctx, q)
		dispatched <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("admission was never entered")
	}
	got, err := bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptPreparing || got.TaskID != "" || got.SafeToResend {
		t.Fatalf("active receipt: %+v %v", got, err)
	}
	idle, err := bridge.Receipt(ctx, q.Actor, other.IdempotencyKey)
	if err != nil || idle.State != WorkReceiptNotAccepted || !idle.SafeToResend {
		t.Fatalf("unrelated receipt: %+v %v", idle, err)
	}
	var failure *pa.Failure
	if _, err := bridge.Dispatch(ctx, q); !errors.As(err, &failure) || failure.Field != "work_preparing" {
		t.Fatalf("same-key resend: %v", err)
	}
	changed := q
	changed.Brief += " With a different brief."
	if _, err := bridge.Dispatch(ctx, changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("conflicting resend: %v", err)
	}
	release <- struct{}{}
	if err := <-dispatched; err != nil {
		t.Fatal(err)
	}
	got, err = bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptAccepted {
		t.Fatalf("receipt after admission: %+v %v", got, err)
	}
	waitBridgeSpawn(t, broker, got.TaskID)
	if launcher.calls.Load() != 1 {
		t.Fatalf("launches=%d", launcher.calls.Load())
	}
}

func TestRootWorkReceiptKeepsTheAcceptedAssignmentAfterLaunchFailure(t *testing.T) {
	bridge, broker, _, _, q, launcher := newBridgeFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	launcher.open = func(context.Context) error {
		close(entered)
		<-release
		return errors.New("injected terminal launch failure")
	}
	q.Choice.Mode = pa.DispatchModeRoot
	link, err := bridge.Dispatch(ctx, q)
	if err != nil || link.State != pa.WorkAccepted {
		t.Fatalf("accepted Root: %+v %v", link, err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("Root launcher was never entered")
	}
	got, err := bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptAccepted || got.TaskID != link.TaskID || got.Link == nil || got.Link.State != pa.WorkAccepted {
		t.Fatalf("Root receipt while launch is blocked: %+v %v", got, err)
	}
	replay, err := bridge.Dispatch(ctx, q)
	if err != nil || replay.TaskID != link.TaskID {
		t.Fatalf("Root replay: %+v %v", replay, err)
	}
	release <- struct{}{}
	for {
		root, err := broker.RootAssignmentByID(ctx, link.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		if root.State == orchestrator.AssignmentFailed {
			break
		}
		select {
		case <-time.After(time.Millisecond):
		case <-ctx.Done():
			t.Fatal("Root launch failure was not recorded")
		}
	}
	got, err = bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptAccepted || got.TaskID != link.TaskID || got.Link == nil || got.Link.State != pa.WorkFailed || launcher.calls.Load() != 1 {
		t.Fatalf("Root receipt after launch failure: %+v %v, launches=%d", got, err, launcher.calls.Load())
	}
}
