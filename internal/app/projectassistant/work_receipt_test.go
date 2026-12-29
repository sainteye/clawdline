package projectassistant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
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
	want := botsvc.AssistantTaskID(q.Command)
	if got.State != WorkReceiptAccepted || got.TaskID != want || got.Link == nil || got.Link.TaskID != want || got.SafeToResend {
		t.Fatalf("receipt %+v, want accepted %s", got, want)
	}
	if link, err := bridge.Dispatch(ctx, q); err != nil || link.TaskID != want {
		t.Fatalf("same-key resend %+v %v", link, err)
	}
	waitBridgeSpawn(t, broker, want)
	rows, _, err := broker.Ledger.Records(ctx)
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
	if err != nil || link.TaskID != botsvc.AssistantTaskID(q.Command) {
		t.Fatalf("safe resend %+v %v", link, err)
	}
	if got, err = bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey); err != nil || got.State != WorkReceiptAccepted || got.TaskID != link.TaskID {
		t.Fatalf("after resend %+v %v", got, err)
	}
	waitBridgeSpawn(t, broker, link.TaskID)
	rows, _, _ := broker.Ledger.Records(ctx)
	if len(rows) != 1 || launcher.calls.Load() != 1 {
		t.Fatalf("rows=%d launches=%d", len(rows), launcher.calls.Load())
	}
}

func TestWorkReceiptStaysUndeterminedWhenBrokerAdmissionIsUnknown(t *testing.T) {
	bridge, _, repo, _, q, _ := newBridgeFixture(t)
	ctx := context.Background()
	id := botsvc.AssistantTaskID(q.Command)
	bot, _ := repo.Bot(ctx, q.Command.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	bot, _ = repo.Bot(ctx, q.Command.Key)
	prepare := bridgeCommand(q.Command.Key, "bridge-prepare-"+id, botsvc.AssistantRequestHash(q))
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
	other, err := bridge.o.Broker.Bots.CurrentAssistantAuthority().Issue(ctx, moved, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := bridge.Receipt(ctx, other, q.Command.IdempotencyKey); err != nil || got.State != WorkReceiptAccepted {
		t.Fatalf("another conversation of the Bot: %+v %v", got, err)
	}
	*current = base
	elsewhere := q.Actor.Fence
	elsewhere.Key.BotID = "another-bot"
	elsewhere.Project.ProjectID = "another-project"
	current.Fence, current.Project.Scope = elsewhere, elsewhere.Project
	foreignActor, err := bridge.o.Broker.Bots.CurrentAssistantAuthority().Issue(ctx, elsewhere, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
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
	want := botsvc.AssistantTaskID(q.Command)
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
		row, _, err := broker.Ledger.Record(settle, want)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != model.StateQueued {
			if row.ChildTerminalID == "" || row.State == model.StateSpawnFailed {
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
	prepare := "bridge-prepare-" + botsvc.AssistantTaskID(q.Command)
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

func observeBridgeRootOpening(t *testing.T, broker *orchestrator.Broker) func() {
	t.Helper()
	opened := make(chan struct{})
	funcs, ok := broker.Bots.AssistantBridge.(*botsvc.AssistantBridgeFuncs)
	if !ok || funcs == nil {
		funcs = &botsvc.AssistantBridgeFuncs{}
		broker.Bots.AssistantBridge = funcs
	}
	funcs.OnRootChanged = func(context.Context, string) error {
		close(opened)
		return nil
	}
	return func() {
		t.Helper()
		select {
		case <-opened:
		case <-time.After(5 * time.Second):
			t.Fatal("detached Root launch did not finish")
		}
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
	awaitOpening := observeBridgeRootOpening(t, broker)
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
	awaitOpening()
	root, err := broker.Coordination.RootAssignmentByID(ctx, link.TaskID)
	if err != nil || root.State != model.AssignmentFailed {
		t.Fatalf("Root launch failure was not recorded: %+v %v", root, err)
	}
	got, err = bridge.Receipt(ctx, q.Actor, q.Command.IdempotencyKey)
	if err != nil || got.State != WorkReceiptAccepted || got.TaskID != link.TaskID || got.Link == nil || got.Link.State != pa.WorkFailed || launcher.calls.Load() != 1 {
		t.Fatalf("Root receipt after launch failure: %+v %v, launches=%d", got, err, launcher.calls.Load())
	}
}

type mirroredRootRepo struct {
	*bridgeRepository
	mirrorKey     pa.BotKey
	mirror        Export
	mirrorGone    bool
	ownerGone     bool
	failMirrorRun bool
	mirrorCommits int
}

func (r *mirroredRootRepo) WorkLinkHolders(_ context.Context, machine, workID, after string) ([]pa.BotKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []pa.BotKey
	for _, link := range r.mirror.WorkLinks {
		if link.ID == workID && r.mirrorKey.MachineID == machine && r.mirrorKey.BotID > after {
			out = append(out, r.mirrorKey)
		}
	}
	for _, link := range r.data.WorkLinks {
		if link.ID == workID && r.data.Bot.Key.MachineID == machine && r.data.Bot.Key.BotID > after {
			out = append(out, r.data.Bot.Key)
		}
	}
	return out, nil
}

func (r *mirroredRootRepo) Export(ctx context.Context, key pa.BotKey) (Export, error) {
	if key == r.mirrorKey {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.mirrorGone {
			return Export{}, &pa.Failure{Code: pa.NotFound, Field: "bot"}
		}
		return r.mirror, nil
	}
	r.mu.Lock()
	gone := r.ownerGone
	r.mu.Unlock()
	if gone {
		return Export{}, &pa.Failure{Code: pa.NotFound, Field: "bot"}
	}
	return r.bridgeRepository.Export(ctx, key)
}

func (r *mirroredRootRepo) Commit(ctx context.Context, m Mutation) (pa.Receipt, error) {
	if m.Command.Key == r.mirrorKey {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.mirrorCommits++
		if r.failMirrorRun {
			r.failMirrorRun = false
			return pa.Receipt{}, errors.New("injected transient mirror settlement error")
		}
		if m.Bot != nil {
			r.mirror.Bot = *m.Bot
		}
		for _, link := range m.WorkLinks {
			updated := false
			for i := range r.mirror.WorkLinks {
				if r.mirror.WorkLinks[i].ID == link.ID {
					r.mirror.WorkLinks[i] = link
					updated = true
					break
				}
			}
			if !updated {
				r.mirror.WorkLinks = append(r.mirror.WorkLinks, link)
			}
		}
		return m.Receipt, nil
	}
	return r.bridgeRepository.Commit(ctx, m)
}

func TestSyncRootDeliveryRetriesNonOwnerSettlementWithoutDuplicatingOwnerResult(t *testing.T) {
	bridge, broker, repo, _, q, _ := newBridgeFixture(t)
	ctx := t.Context()
	awaitOpening := observeBridgeRootOpening(t, broker)
	q.Choice.Mode = pa.DispatchModeRoot
	link, err := bridge.Dispatch(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	awaitOpening()
	a, err := broker.Coordination.RootAssignmentByID(ctx, link.TaskID)
	if err != nil || a.BotOwner == nil {
		t.Fatalf("root assignment: %+v %v", a, err)
	}
	mirrorKey := pa.BotKey{MachineID: q.Actor.Fence.Key.MachineID, BotID: "team-atlas"}
	mirrorFence := pa.Fence{Key: mirrorKey, Project: q.Actor.Fence.Project, ConversationID: "atlas-chat", Generation: 1}
	mirrorTurnID := PeerDispatchNoticePrefix + a.RequestID
	wrapped := &mirroredRootRepo{
		bridgeRepository: repo,
		mirrorKey:        mirrorKey,
		failMirrorRun:    true,
		mirror: Export{
			Bot:          pa.Bot{Key: mirrorKey, Project: mirrorFence.Project, ConversationID: mirrorFence.ConversationID, Version: 1},
			Conversation: pa.Conversation{Key: mirrorKey, ID: mirrorFence.ConversationID, Generation: 1, LastMessageSeq: 1},
			Turns:        []pa.Turn{{ID: mirrorTurnID, Fence: mirrorFence, MessageID: mirrorTurnID, State: pa.TurnSucceeded, Origin: pa.HostNoticeOrigin}},
			Messages:     []pa.Message{{ID: mirrorTurnID, Fence: mirrorFence, TurnID: mirrorTurnID, Seq: 1, Kind: pa.NoticeMessage, Text: "Peer dispatch"}},
			WorkLinks:    []pa.WorkLink{{ID: a.ID, TaskID: a.ID, Fence: mirrorFence, TurnID: mirrorTurnID, State: pa.WorkExecuting}},
		},
	}
	bridge.o.Repository = wrapped
	delivery := botsvc.AssistantRootDelivery{
		AssignmentID: a.ID,
		Title:        a.Label,
		Summary:      "Fixed on main.",
		ID:           "report-1",
		At:           time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		Owner:        *a.BotOwner,
	}

	// Attempt 1: owner link + result message succeed, mirror Commit fails transiently.
	if _, err := bridge.SyncRootDelivery(ctx, delivery); err == nil {
		t.Fatal("expected first SyncRootDelivery attempt to return injected mirror failure")
	}
	ownerAfterFirst, err := repo.Export(ctx, q.Actor.Fence.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(ownerAfterFirst.Messages) != 1 {
		t.Fatalf("owner result messages after attempt 1 = %d, want 1", len(ownerAfterFirst.Messages))
	}
	if wrapped.mirror.WorkLinks[0].State != pa.WorkExecuting {
		t.Fatalf("mirror state after failed attempt 1 = %s, want executing", wrapped.mirror.WorkLinks[0].State)
	}

	// Attempt 2: retry settles mirror without duplicating owner result message.
	if _, err := bridge.SyncRootDelivery(ctx, delivery); err != nil {
		t.Fatalf("retry SyncRootDelivery failed: %v", err)
	}
	ownerAfterSecond, err := repo.Export(ctx, q.Actor.Fence.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(ownerAfterSecond.Messages) != 1 {
		t.Fatalf("owner result messages duplicated on retry: %d, want 1", len(ownerAfterSecond.Messages))
	}
	got := wrapped.mirror.WorkLinks[0]
	if got.State != pa.WorkCompleted || got.Landing != "nothing_to_land" || got.ResultMessageID != "" || got.Unsettled() {
		t.Fatalf("settled mirror link = %+v, want completed with nothing_to_land and no result message", got)
	}
	if wrapped.mirrorCommits != 2 {
		t.Fatalf("mirror commits = %d, want 2", wrapped.mirrorCommits)
	}
}

func TestRootSettlementToleratesDeletedMirrorOrOwner(t *testing.T) {
	t.Run("deleted mirror does not block owner delivery", func(t *testing.T) {
		bridge, broker, repo, _, q, _ := newBridgeFixture(t)
		ctx := t.Context()
		awaitOpening := observeBridgeRootOpening(t, broker)
		q.Choice.Mode = pa.DispatchModeRoot
		link, err := bridge.Dispatch(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		awaitOpening()
		a, err := broker.Coordination.RootAssignmentByID(ctx, link.TaskID)
		if err != nil || a.BotOwner == nil {
			t.Fatalf("root assignment: %+v %v", a, err)
		}
		mirrorKey := pa.BotKey{MachineID: q.Actor.Fence.Key.MachineID, BotID: "deleted-team"}
		bridge.o.Repository = &mirroredRootRepo{
			bridgeRepository: repo,
			mirrorKey:        mirrorKey,
			mirrorGone:       true,
			mirror: Export{
				WorkLinks: []pa.WorkLink{{ID: a.ID, TaskID: a.ID, State: pa.WorkExecuting}},
			},
		}
		delivery := botsvc.AssistantRootDelivery{
			AssignmentID: a.ID,
			Title:        a.Label,
			Summary:      "Fixed on main.",
			ID:           "report-deleted-mirror",
			At:           time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			Owner:        *a.BotOwner,
		}
		if _, err := bridge.SyncRootDelivery(ctx, delivery); err != nil {
			t.Fatalf("SyncRootDelivery failed when non-owner Bot was deleted: %v", err)
		}
	})

	t.Run("deleted owner still settles remaining mirrored holder during ReconcileRoot", func(t *testing.T) {
		bridge, broker, repo, _, q, _ := newBridgeFixture(t)
		ctx := t.Context()
		awaitOpening := observeBridgeRootOpening(t, broker)
		q.Choice.Mode = pa.DispatchModeRoot
		link, err := bridge.Dispatch(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		awaitOpening()
		a, err := broker.Coordination.RootAssignmentByID(ctx, link.TaskID)
		if err != nil || a.BotOwner == nil {
			t.Fatalf("root assignment: %+v %v", a, err)
		}
		// Mark Root closed on broker.
		if _, err := proposalstore.NewHandover(broker.Ledger.Store.Events.(*store.Store).DB()).UpdateOpened(ctx, ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			var cur model.RootAssignment
			if err := json.Unmarshal(o.Record, &cur); err != nil {
				return nil, nil, err
			}
			cur.Closure = &model.RootAssignmentClosure{TerminalID: "%1", Method: "close", Safe: true, ClosedAt: time.Now().UTC().Unix()}
			raw, err := json.Marshal(cur)
			if err != nil {
				return nil, nil, err
			}
			o.Record = raw
			return &o, nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		mirrorKey := pa.BotKey{MachineID: q.Actor.Fence.Key.MachineID, BotID: "surviving-team"}
		mirrorFence := pa.Fence{Key: mirrorKey, Project: q.Actor.Fence.Project, ConversationID: "team-chat", Generation: 1}
		mirrorTurnID := PeerDispatchNoticePrefix + a.RequestID
		wrapped := &mirroredRootRepo{
			bridgeRepository: repo,
			mirrorKey:        mirrorKey,
			ownerGone:        true,
			mirror: Export{
				Bot:          pa.Bot{Key: mirrorKey, Project: mirrorFence.Project, ConversationID: mirrorFence.ConversationID, Version: 1},
				Conversation: pa.Conversation{Key: mirrorKey, ID: mirrorFence.ConversationID, Generation: 1, LastMessageSeq: 1},
				Turns:        []pa.Turn{{ID: mirrorTurnID, Fence: mirrorFence, MessageID: mirrorTurnID, State: pa.TurnSucceeded, Origin: pa.HostNoticeOrigin}},
				Messages:     []pa.Message{{ID: mirrorTurnID, Fence: mirrorFence, TurnID: mirrorTurnID, Seq: 1, Kind: pa.NoticeMessage, Text: "Peer dispatch"}},
				WorkLinks:    []pa.WorkLink{{ID: a.ID, TaskID: a.ID, Fence: mirrorFence, TurnID: mirrorTurnID, State: pa.WorkExecuting}},
			},
		}
		bridge.o.Repository = wrapped
		if err := bridge.ReconcileRoot(ctx, a.ID); err != nil {
			t.Fatalf("ReconcileRoot failed when owner Bot was deleted: %v", err)
		}
		if got := wrapped.mirror.WorkLinks[0].State; got != pa.WorkUnknown {
			t.Fatalf("surviving mirror state = %s, want unknown", got)
		}
	})
}
